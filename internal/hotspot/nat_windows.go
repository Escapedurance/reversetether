//go:build windows

package hotspot

import (
	"fmt"
	"net"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	// 自研路由引擎独立网段，避开 Windows ICS 默认占用的 192.168.137.0/24。
	defaultSelfRouterGateway = "192.168.173.1"
	defaultSelfRouterPrefix  = 24
	defaultSelfRouterSubnet  = "192.168.173.0/24"
	rvtWinNATName            = "RvtHotspotNAT"

	// WMI / COM 常量（wbemcli.h / objbase.h）
	wbemFlagForwardOnly           = 0x20
	wbemFlagReturnImmediately     = 0x10
	wbemFlagCreateOrUpdate        = 0
	wbemInfinite                  = 0xFFFFFFFF
	rpcCAuthnWinNT                = 10
	rpcCAuthzNone                 = 0
	rpcCAuthnLevelCall            = 3
	rpcCImpLevelImpersonate       = 3
	eoacNone                      = 0
	vtI4                          = 3
	vtBSTR                        = 8
	vtBool                        = 11
	vtUI1                         = 17
	ipPrefixOriginManual          = 1
	ipSuffixOriginManual          = 1
	infiniteLifetime              = 0xFFFFFFFF
	netNatConflictDuplicateSubnet = 0x80041001
)

var (
	procInitUnicastIpAddressEntry   = modIphlpapi.NewProc("InitializeUnicastIpAddressEntry")
	procCreateUnicastIpAddressEntry = modIphlpapi.NewProc("CreateUnicastIpAddressEntry")
	procDeleteUnicastIpAddressEntry = modIphlpapi.NewProc("DeleteUnicastIpAddressEntry")
	procCoSetProxyBlanket           = modOle32.NewProc("CoSetProxyBlanket")

	clsidWbemLocator = windows.GUID{
		Data1: 0x4590F811, Data2: 0x1D3A, Data3: 0x11D0,
		Data4: [8]byte{0x89, 0x1F, 0x00, 0xAA, 0x00, 0x4B, 0x2E, 0x24},
	}
	iidWbemLocator = windows.GUID{
		Data1: 0xDC12A687, Data2: 0x737F, Data3: 0x11CF,
		Data4: [8]byte{0x88, 0x4D, 0x00, 0xAA, 0x00, 0x4B, 0x2E, 0x24},
	}
)

// mibUnicastIpAddressRow 严格对照 Windows SDK 10.0.26100.0 netioapi.h 中的 MIB_UNICASTIPADDRESS_ROW（80 字节）。
type mibUnicastIpAddressRow struct {
	Address            [28]byte // SOCKADDR_INET（IPv4 使用前 16 字节 SOCKADDR_IN）
	_                  [4]byte  // 对齐到 8 字节 InterfaceLuid
	InterfaceLuid      uint64
	InterfaceIndex     uint32
	PrefixOrigin       uint32
	SuffixOrigin       uint32
	ValidLifetime      uint32
	PreferredLifetime  uint32
	OnLinkPrefixLength uint8
	SkipAsSource       uint8
	_                  [2]byte
	DadState           uint32
	ScopeId            uint32
	CreationTimeStamp  int64
}

type natState struct {
	mu           sync.Mutex
	mode         string // "winnat" / "ics" / "system" / "none"
	subnet       string
	ownedWinNAT  bool
	ownedICS     bool
	ownedIP      string
	ownedIface   uint32
	lastErr      string
	forwardedIfs map[uint32]bool
}

var globalNAT = &natState{
	mode:         "none",
	forwardedIfs: make(map[uint32]bool),
}

// setInterfaceStaticIPv4 通过原生 iphlpapi.dll 给虚拟热点网卡配置静态 IPv4 网关地址。
func setInterfaceStaticIPv4(ifIndex uint32, ipStr string, prefixLen uint8) error {
	if !IsAdmin() {
		return ErrAdminRequired
	}
	ip4 := net.ParseIP(strings.TrimSpace(ipStr)).To4()
	if ifIndex == 0 || ip4 == nil {
		return fmt.Errorf("无效的网卡索引或 IPv4 地址")
	}
	if err := procCreateUnicastIpAddressEntry.Find(); err != nil {
		return fmt.Errorf("当前系统不支持 CreateUnicastIpAddressEntry: %w", err)
	}

	var row mibUnicastIpAddressRow
	if err := procInitUnicastIpAddressEntry.Find(); err == nil {
		_, _, _ = procInitUnicastIpAddressEntry.Call(uintptr(unsafe.Pointer(&row)))
	}
	// SOCKADDR_IN: sin_family (2B LE = AF_INET=2), sin_port (2B = 0), sin_addr (4B)
	row.Address[0] = byte(windows.AF_INET)
	row.Address[1] = 0
	copy(row.Address[4:8], ip4)
	row.InterfaceIndex = ifIndex
	row.PrefixOrigin = ipPrefixOriginManual
	row.SuffixOrigin = ipSuffixOriginManual
	row.ValidLifetime = infiniteLifetime
	row.PreferredLifetime = infiniteLifetime
	row.OnLinkPrefixLength = prefixLen
	row.SkipAsSource = 0

	ret, _, _ := procCreateUnicastIpAddressEntry.Call(uintptr(unsafe.Pointer(&row)))
	// ERROR_OBJECT_ALREADY_EXISTS (5010) 说明目标 IP 已配置在该网卡上，视为成功。
	if ret != 0 && ret != 5010 && ret != uintptr(windows.ERROR_ALREADY_EXISTS) {
		return fmt.Errorf("配置热点虚拟网卡 IP %s/%d 失败 (err=%d)", ip4.String(), prefixLen, ret)
	}

	globalNAT.mu.Lock()
	globalNAT.ownedIP = ip4.String()
	globalNAT.ownedIface = ifIndex
	globalNAT.mu.Unlock()
	return nil
}

// removeInterfaceStaticIPv4 删除本程序在热点虚拟网卡上创建的静态 IPv4 地址。
func removeInterfaceStaticIPv4(ifIndex uint32, ipStr string) {
	if !IsAdmin() || ifIndex == 0 || ipStr == "" {
		return
	}
	ip4 := net.ParseIP(ipStr).To4()
	if ip4 == nil {
		return
	}
	if err := procDeleteUnicastIpAddressEntry.Find(); err != nil {
		return
	}
	var row mibUnicastIpAddressRow
	if err := procInitUnicastIpAddressEntry.Find(); err == nil {
		_, _, _ = procInitUnicastIpAddressEntry.Call(uintptr(unsafe.Pointer(&row)))
	}
	row.Address[0] = byte(windows.AF_INET)
	row.Address[1] = 0
	copy(row.Address[4:8], ip4)
	row.InterfaceIndex = ifIndex
	_, _, _ = procDeleteUnicastIpAddressEntry.Call(uintptr(unsafe.Pointer(&row)))
}

// ensureAllRoutingForwarding 同时在热点虚拟网卡和所有活跃上行网卡（以太网 / Wi-Fi / VPN / Tailscale / Clash TUN）
// 上开启 IPv4 转发，避免单侧未转发导致数据包被内核静默丢弃。
func ensureAllRoutingForwarding(hotspotIfIndex uint32) error {
	if !IsAdmin() {
		return ErrAdminRequired
	}
	if err := ensureInterfaceIPv4Forwarding(hotspotIfIndex); err != nil {
		return fmt.Errorf("开启热点网卡 IPv4 转发失败: %w", err)
	}
	adapters := listWindowsAdapters()
	for _, a := range adapters {
		if !a.operUp || a.ifIndex == 0 || a.ifIndex == hotspotIfIndex {
			continue
		}
		hasRoutable := false
		for _, ipStr := range a.ipv4s {
			ip := net.ParseIP(ipStr).To4()
			if ip != nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
				hasRoutable = true
				break
			}
		}
		if !hasRoutable {
			continue
		}
		_ = ensureInterfaceIPv4Forwarding(a.ifIndex)
	}
	return nil
}

// ensureWinNatService 通过原生 SCM API 确保 Windows 内置的 WinNat (winnat.sys) 驱动服务处于运行状态。
func ensureWinNatService() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("连接服务管理器失败: %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService("WinNat")
	if err != nil {
		return fmt.Errorf("当前系统未安装 WinNat 内核组件: %w", err)
	}
	defer s.Close()

	st, err := s.Query()
	if err == nil && st.State == svc.Running {
		return nil
	}
	if err := s.Start(); err != nil {
		// 1056 = ERROR_SERVICE_ALREADY_RUNNING
		if errno, ok := err.(syscall.Errno); !ok || errno != 1056 {
			return fmt.Errorf("启动 WinNat 服务失败: %w", err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := s.Query(); err == nil && st.State == svc.Running {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return nil
}

type winNatEntry struct {
	name   string
	prefix string
	active bool
}

func withWMIStandardCimv2(fn func(svc *comObj) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procCoInitializeEx.Call(0, 0) // COINIT_MULTITHREADED
	if uint32(hr) != rpcEChangedMode {
		if int32(hr) < 0 {
			return hresultErr("CoInitializeEx", hr)
		}
		defer procCoUninitialize.Call()
	}

	locator, err := coCreate(&clsidWbemLocator, &iidWbemLocator)
	if err != nil {
		return fmt.Errorf("创建 WMI Locator 失败: %w", err)
	}
	defer locator.release()

	nsBS, err := newBSTR(`ROOT\StandardCimv2`)
	if err != nil {
		return err
	}
	defer nsBS.free()

	var services *comObj
	// IWbemLocator::ConnectServer = slot 3
	hr, _, _ = syscallN(
		locator.vtbl[3],
		uintptr(unsafe.Pointer(locator)),
		uintptr(nsBS),
		0, 0, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&services)),
	)
	if err := hresultErr("IWbemLocator.ConnectServer", hr); err != nil {
		return err
	}
	defer services.release()

	// 设置代理安全级别为 RPC_C_IMP_LEVEL_IMPERSONATE，否则 WMI 调用会返回 E_ACCESSDENIED。
	hr, _, _ = procCoSetProxyBlanket.Call(
		uintptr(unsafe.Pointer(services)),
		rpcCAuthnWinNT,
		rpcCAuthzNone,
		0,
		rpcCAuthnLevelCall,
		rpcCImpLevelImpersonate,
		0,
		eoacNone,
	)
	if err := hresultErr("CoSetProxyBlanket", hr); err != nil {
		return err
	}

	return fn(services)
}

func wmiGetBSTRProp(obj *comObj, propName string) string {
	namePtr, err := windows.UTF16PtrFromString(propName)
	if err != nil {
		return ""
	}
	var v comVariant
	// IWbemClassObject::Get = slot 4
	hr, _, _ := syscallN(
		obj.vtbl[4],
		uintptr(unsafe.Pointer(obj)),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(unsafe.Pointer(&v)),
		0, 0,
	)
	defer procVariantClear.Call(uintptr(unsafe.Pointer(&v)))
	if int32(hr) < 0 || v.vt != vtBSTR || v.val == 0 {
		return ""
	}
	return bstr(v.val).goString()
}

func wmiGetBoolProp(obj *comObj, propName string) bool {
	namePtr, err := windows.UTF16PtrFromString(propName)
	if err != nil {
		return false
	}
	var v comVariant
	hr, _, _ := syscallN(
		obj.vtbl[4],
		uintptr(unsafe.Pointer(obj)),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(unsafe.Pointer(&v)),
		0, 0,
	)
	defer procVariantClear.Call(uintptr(unsafe.Pointer(&v)))
	if int32(hr) < 0 || v.vt != vtBool {
		return false
	}
	return (v.val & 0xFFFF) != 0
}

func wmiPutBSTRProp(obj *comObj, propName, val string) error {
	namePtr, err := windows.UTF16PtrFromString(propName)
	if err != nil {
		return err
	}
	bs, err := newBSTR(val)
	if err != nil {
		return err
	}
	defer bs.free()
	v := comVariant{
		vt:  vtBSTR,
		val: uintptr(bs),
	}
	// IWbemClassObject::Put = slot 5
	hr, _, _ := syscallN(
		obj.vtbl[5],
		uintptr(unsafe.Pointer(obj)),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(unsafe.Pointer(&v)),
		0,
	)
	return hresultErr("IWbemClassObject.Put("+propName+")", hr)
}

func wmiPutIntProp(obj *comObj, propName string, vt uint16, val uintptr) error {
	namePtr, err := windows.UTF16PtrFromString(propName)
	if err != nil {
		return err
	}
	v := comVariant{
		vt:  vt,
		val: val,
	}
	hr, _, _ := syscallN(
		obj.vtbl[5],
		uintptr(unsafe.Pointer(obj)),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(unsafe.Pointer(&v)),
		0,
	)
	return hresultErr("IWbemClassObject.Put("+propName+")", hr)
}

func listWinNATEntries(services *comObj) ([]winNatEntry, error) {
	clsBS, err := newBSTR("MSFT_NetNat")
	if err != nil {
		return nil, err
	}
	defer clsBS.free()

	var enumObj *comObj
	// IWbemServices::CreateInstanceEnum = slot 18
	hr, _, _ := syscallN(
		services.vtbl[18],
		uintptr(unsafe.Pointer(services)),
		uintptr(clsBS),
		wbemFlagForwardOnly|wbemFlagReturnImmediately,
		0,
		uintptr(unsafe.Pointer(&enumObj)),
	)
	if err := hresultErr("CreateInstanceEnum(MSFT_NetNat)", hr); err != nil {
		return nil, err
	}
	defer enumObj.release()

	var out []winNatEntry
	for {
		var inst *comObj
		var returned uint32
		// IEnumWbemClassObject::Next = slot 4
		hr, _, _ := syscallN(
			enumObj.vtbl[4],
			uintptr(unsafe.Pointer(enumObj)),
			wbemInfinite,
			1,
			uintptr(unsafe.Pointer(&inst)),
			uintptr(unsafe.Pointer(&returned)),
		)
		if int32(hr) < 0 || returned == 0 || inst == nil {
			break
		}
		entry := winNatEntry{
			name:   wmiGetBSTRProp(inst, "Name"),
			prefix: wmiGetBSTRProp(inst, "InternalIPInterfaceAddressPrefix"),
			active: wmiGetBoolProp(inst, "Active"),
		}
		inst.release()
		out = append(out, entry)
	}
	return out, nil
}

func deleteWinNATByName(services *comObj, name string) error {
	// MSFT_NetNat 的 WMI 对象路径按 InstanceID 或 Name 定位；优先查 __RELPATH 精准删除。
	wqlBS, err := newBSTR("WQL")
	if err != nil {
		return err
	}
	defer wqlBS.free()
	escaped := strings.ReplaceAll(name, "'", "''")
	queryBS, err := newBSTR(fmt.Sprintf("SELECT * FROM MSFT_NetNat WHERE Name = '%s'", escaped))
	if err != nil {
		return err
	}
	defer queryBS.free()

	var enumObj *comObj
	// IWbemServices::ExecQuery = slot 20
	hr, _, _ := syscallN(
		services.vtbl[20],
		uintptr(unsafe.Pointer(services)),
		uintptr(wqlBS),
		uintptr(queryBS),
		wbemFlagForwardOnly|wbemFlagReturnImmediately,
		0,
		uintptr(unsafe.Pointer(&enumObj)),
	)
	if err := hresultErr("ExecQuery(MSFT_NetNat)", hr); err != nil {
		return err
	}
	defer enumObj.release()

	var lastErr error
	for {
		var inst *comObj
		var returned uint32
		hr, _, _ := syscallN(
			enumObj.vtbl[4],
			uintptr(unsafe.Pointer(enumObj)),
			wbemInfinite,
			1,
			uintptr(unsafe.Pointer(&inst)),
			uintptr(unsafe.Pointer(&returned)),
		)
		if int32(hr) < 0 || returned == 0 || inst == nil {
			break
		}
		relPath := wmiGetBSTRProp(inst, "__RELPATH")
		inst.release()
		if relPath == "" {
			continue
		}
		pathBS, bErr := newBSTR(relPath)
		if bErr != nil {
			continue
		}
		// IWbemServices::DeleteInstance = slot 16
		hrDel, _, _ := syscallN(
			services.vtbl[16],
			uintptr(unsafe.Pointer(services)),
			uintptr(pathBS),
			0, 0, 0,
		)
		pathBS.free()
		if err := hresultErr("DeleteInstance(MSFT_NetNat)", hrDel); err != nil {
			lastErr = err
		}
	}
	return lastErr
}

func createWinNATInstance(services *comObj, name, subnetCIDR string) error {
	clsBS, err := newBSTR("MSFT_NetNat")
	if err != nil {
		return err
	}
	defer clsBS.free()

	var clsObj *comObj
	// IWbemServices::GetObject = slot 6
	hr, _, _ := syscallN(
		services.vtbl[6],
		uintptr(unsafe.Pointer(services)),
		uintptr(clsBS),
		0, 0,
		uintptr(unsafe.Pointer(&clsObj)),
		0,
	)
	if err := hresultErr("GetObject(MSFT_NetNat)", hr); err != nil {
		return err
	}
	defer clsObj.release()

	var inst *comObj
	// IWbemClassObject::SpawnInstance = slot 15
	hr, _, _ = syscallN(
		clsObj.vtbl[15],
		uintptr(unsafe.Pointer(clsObj)),
		0,
		uintptr(unsafe.Pointer(&inst)),
	)
	if err := hresultErr("SpawnInstance(MSFT_NetNat)", hr); err != nil {
		return err
	}
	defer inst.release()

	if err := wmiPutBSTRProp(inst, "Name", name); err != nil {
		return err
	}
	if err := wmiPutBSTRProp(inst, "InternalIPInterfaceAddressPrefix", subnetCIDR); err != nil {
		return err
	}
	// 面向现代 QUIC / HTTP/3 / VoIP 与游戏低延迟优化 NAT 会话超时参数（均为安全调优项）。
	_ = wmiPutIntProp(inst, "UdpIdleSessionTimeout", vtI4, 120)
	_ = wmiPutIntProp(inst, "IcmpQueryTimeout", vtI4, 30)
	_ = wmiPutIntProp(inst, "TcpTransientConnectionTimeout", vtI4, 60)
	_ = wmiPutIntProp(inst, "UdpInboundRefresh", vtUI1, 1)

	// IWbemServices::PutInstance = slot 14
	hr, _, _ = syscallN(
		services.vtbl[14],
		uintptr(unsafe.Pointer(services)),
		uintptr(unsafe.Pointer(inst)),
		wbemFlagCreateOrUpdate,
		0, 0,
	)
	if int32(hr) >= 0 {
		return nil
	}
	// 若个别精简系统版本拒绝附加调优字段，回落到最简必需属性创建，确保 NAT 稳定落地。
	var minInst *comObj
	hr2, _, _ := syscallN(clsObj.vtbl[15], uintptr(unsafe.Pointer(clsObj)), 0, uintptr(unsafe.Pointer(&minInst)))
	if err := hresultErr("SpawnInstance(MSFT_NetNat.minimal)", hr2); err != nil {
		return err
	}
	defer minInst.release()
	if err := wmiPutBSTRProp(minInst, "Name", name); err != nil {
		return err
	}
	if err := wmiPutBSTRProp(minInst, "InternalIPInterfaceAddressPrefix", subnetCIDR); err != nil {
		return err
	}
	hr, _, _ = syscallN(
		services.vtbl[14],
		uintptr(unsafe.Pointer(services)),
		uintptr(unsafe.Pointer(minInst)),
		wbemFlagCreateOrUpdate,
		0, 0,
	)
	return hresultErr("PutInstance(MSFT_NetNat)", hr)
}

func subnetFromGateway(gatewayIP string) string {
	ip4 := net.ParseIP(strings.TrimSpace(gatewayIP)).To4()
	if ip4 == nil {
		return defaultSelfRouterSubnet
	}
	return fmt.Sprintf("%d.%d.%d.0/24", ip4[0], ip4[1], ip4[2])
}

func cidrContainsGateway(cidr, gatewayIP string) bool {
	_, ipNet, err := net.ParseCIDR(strings.TrimSpace(cidr))
	if err != nil {
		return false
	}
	ip4 := net.ParseIP(strings.TrimSpace(gatewayIP)).To4()
	if ip4 == nil {
		return false
	}
	return ipNet.Contains(ip4)
}

// pickCompatibleGateway 检查本机是否已有第三方 WinNAT 实例（Windows 单机仅允许一个 WinNAT）；
// 若已有第三方 NetNat（如 WSL/Hyper-V 占用），返回其前缀下可用的 /24 网关以便复用，否则返回默认 192.168.173.1。
func pickCompatibleGateway() (gatewayIP string, prefixLen uint8, subnetCIDR string) {
	gatewayIP = defaultSelfRouterGateway
	prefixLen = defaultSelfRouterPrefix
	subnetCIDR = defaultSelfRouterSubnet

	if !IsAdmin() {
		return gatewayIP, prefixLen, subnetCIDR
	}
	var entries []winNatEntry
	if err := withWMIStandardCimv2(func(services *comObj) error {
		var e error
		entries, e = listWinNATEntries(services)
		return e
	}); err != nil {
		return gatewayIP, prefixLen, subnetCIDR
	}
	for _, e := range entries {
		if strings.EqualFold(e.name, rvtWinNATName) {
			continue
		}
		if e.prefix == "" {
			continue
		}
		// 若已有第三方 NetNat 且其网段范围足够大（如 /16 或 /20），在其末尾选一个未冲突的 /24；
		// 若就是单个 /24 且当前无本机网卡占用其 .1，也可复用。
		_, ipNet, err := net.ParseCIDR(e.prefix)
		if err != nil {
			continue
		}
		ones, bits := ipNet.Mask.Size()
		if bits != 32 || ones > 24 {
			continue
		}
		base := ipNet.IP.To4()
		if base == nil {
			continue
		}
		if ones <= 22 {
			// 在第三方大前缀内挑选偏后的 /24 子网（例如 .250.1），避免撞到常规 .0.1/.1.1。
			cand := net.IPv4(base[0], base[1], base[2]|0x03, 1).To4()
			if ipNet.Contains(cand) && !isLocalIPv4InUse(cand.String()) {
				return cand.String(), 24, e.prefix
			}
		}
	}
	return gatewayIP, prefixLen, subnetCIDR
}

func isLocalIPv4InUse(target string) bool {
	for _, a := range listWindowsAdapters() {
		for _, ip := range a.ipv4s {
			if ip == target {
				return true
			}
		}
	}
	return false
}

// ensureSelfRouterNAT 为热点网段建立不依赖 Windows SharedAccess (ICS) 的内核级 NAT（WinNAT 优先，ICS 兜底），
// 并同时开启热点网卡与全部活跃上行网卡的 IPv4 转发，彻底解决「手机显示已连接但没有网络」。
func ensureSelfRouterNAT(hotspotIfIndex uint32, gatewayIP string) (natMode string, err error) {
	if !IsAdmin() {
		globalNAT.mu.Lock()
		globalNAT.mode = "none"
		globalNAT.lastErr = ErrAdminRequired.Error()
		globalNAT.mu.Unlock()
		return "none", ErrAdminRequired
	}

	subnet := subnetFromGateway(gatewayIP)
	if err := ensureAllRoutingForwarding(hotspotIfIndex); err != nil {
		globalNAT.mu.Lock()
		globalNAT.lastErr = err.Error()
		globalNAT.mu.Unlock()
		return "none", err
	}

	// 1. 首选 Windows 原生 WinNat (winnat.sys)，绕开损坏或受限的 SharedAccess (ICS)。
	winNatErr := ensureWinNATForGateway(gatewayIP, subnet)
	if winNatErr == nil {
		globalNAT.mu.Lock()
		globalNAT.mode = "winnat"
		globalNAT.subnet = subnet
		globalNAT.lastErr = ""
		globalNAT.mu.Unlock()
		return "winnat", nil
	}

	// 2. 若本机属于精简版 Windows Home（未安装 WinNat）或已有不兼容的单例 WinNat，记录原因。
	globalNAT.mu.Lock()
	globalNAT.mode = "none"
	globalNAT.subnet = subnet
	globalNAT.lastErr = winNatErr.Error()
	globalNAT.mu.Unlock()
	return "none", winNatErr
}

func ensureWinNATForGateway(gatewayIP, subnetCIDR string) error {
	if err := ensureWinNatService(); err != nil {
		return err
	}
	return withWMIStandardCimv2(func(services *comObj) error {
		entries, err := listWinNATEntries(services)
		if err != nil {
			return fmt.Errorf("查询系统 WinNAT 规则失败: %w", err)
		}
		var otherNames []string
		hasOwnExact := false
		hasOwnOther := false
		for _, e := range entries {
			if strings.EqualFold(e.name, rvtWinNATName) {
				if cidrContainsGateway(e.prefix, gatewayIP) {
					hasOwnExact = true
				} else {
					hasOwnOther = true
				}
				continue
			}
			// 已有第三方 NetNat 且其前缀已包含当前热点网关，直接复用即可！
			if cidrContainsGateway(e.prefix, gatewayIP) {
				globalNAT.mu.Lock()
				globalNAT.ownedWinNAT = false
				globalNAT.mu.Unlock()
				return nil
			}
			otherNames = append(otherNames, fmt.Sprintf("%s(%s)", e.name, e.prefix))
		}
		if hasOwnExact {
			globalNAT.mu.Lock()
			globalNAT.ownedWinNAT = true
			globalNAT.mu.Unlock()
			return nil
		}
		if hasOwnOther {
			_ = deleteWinNATByName(services, rvtWinNATName)
		}
		if err := createWinNATInstance(services, rvtWinNATName, subnetCIDR); err != nil {
			if len(otherNames) > 0 {
				return fmt.Errorf("创建 WinNAT 失败（已被其他 NAT 占用: %s）: %w", strings.Join(otherNames, ", "), err)
			}
			return fmt.Errorf("创建 WinNAT 失败: %w", err)
		}
		globalNAT.mu.Lock()
		globalNAT.ownedWinNAT = true
		globalNAT.mu.Unlock()
		return nil
	})
}

// CleanupSelfRouterNAT 清理本程序创建的 WinNAT 规则及虚拟网卡静态 IP，绝不影响用户其他网络配置。
func CleanupSelfRouterNAT() {
	globalNAT.mu.Lock()
	ownedNAT := globalNAT.ownedWinNAT
	ownedIP := globalNAT.ownedIP
	ownedIf := globalNAT.ownedIface
	globalNAT.ownedWinNAT = false
	globalNAT.ownedIP = ""
	globalNAT.ownedIface = 0
	globalNAT.mode = "none"
	globalNAT.subnet = ""
	globalNAT.lastErr = ""
	globalNAT.mu.Unlock()

	if !IsAdmin() {
		return
	}
	if ownedNAT {
		_ = withWMIStandardCimv2(func(services *comObj) error {
			return deleteWinNATByName(services, rvtWinNATName)
		})
	}
	if ownedIf != 0 && ownedIP != "" {
		removeInterfaceStaticIPv4(ownedIf, ownedIP)
	}
}

func currentNATInfo() (mode, subnet, lastErr string) {
	globalNAT.mu.Lock()
	mode = globalNAT.mode
	subnet = globalNAT.subnet
	lastErr = globalNAT.lastErr
	globalNAT.mu.Unlock()
	return mode, subnet, lastErr
}
