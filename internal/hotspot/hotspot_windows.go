//go:build windows

package hotspot

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	roInitMultithreaded = 1
	rpcEChangedMode     = 0x80010106
	asyncPollInterval   = 25 * time.Millisecond
	asyncTimeout        = 45 * time.Second
)

const (
	asyncStarted   = 0
	asyncCompleted = 1
	asyncCanceled  = 2
	asyncError     = 3

	tetheringStateOn  = 1
	tetheringStateOff = 2
	stateSettleLimit  = 5 * time.Second
	statePollInterval = 100 * time.Millisecond
)

var (
	modCombase                  = windows.NewLazySystemDLL("combase.dll")
	procRoInitialize            = modCombase.NewProc("RoInitialize")
	procRoUninitialize          = modCombase.NewProc("RoUninitialize")
	procRoGetActivationFactory  = modCombase.NewProc("RoGetActivationFactory")
	procWindowsCreateString     = modCombase.NewProc("WindowsCreateString")
	procWindowsDeleteString     = modCombase.NewProc("WindowsDeleteString")
	procWindowsGetStringRawBuff = modCombase.NewProc("WindowsGetStringRawBuffer")

	modIphlpapi       = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetIpNetTable = modIphlpapi.NewProc("GetIpNetTable")
	procGetIfEntry2   = modIphlpapi.NewProc("GetIfEntry2")

	modShell32        = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteW = modShell32.NewProc("ShellExecuteW")
)

var (
	iidNetworkInformationStatics = windows.GUID{
		Data1: 0x5074f851, Data2: 0x950d, Data3: 0x4165,
		Data4: [8]byte{0x9c, 0x15, 0x36, 0x56, 0x19, 0x48, 0x1e, 0xea},
	}
	iidTetheringManagerStatics2 = windows.GUID{
		Data1: 0x5b235412, Data2: 0x35f0, Data3: 0x49e7,
		Data4: [8]byte{0x9b, 0x08, 0x16, 0xd2, 0x78, 0xfb, 0xaa, 0x42},
	}
	iidTetheringClientManager = windows.GUID{
		Data1: 0x91b14016, Data2: 0x8dca, Data3: 0x4225,
		Data4: [8]byte{0xbb, 0xed, 0xee, 0xf8, 0xb8, 0xd7, 0x18, 0xd7},
	}
	iidAPConfig2 = windows.GUID{
		Data1: 0xb1809142, Data2: 0x7238, Data3: 0x59a0,
		Data4: [8]byte{0x92, 0x8b, 0x74, 0xab, 0x46, 0xfd, 0x64, 0xb6},
	}
	iidAsyncInfo = windows.GUID{
		Data1: 0x00000036, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidRadioStatics = windows.GUID{
		Data1: 0x5fb6a12e, Data2: 0x67cb, Data3: 0x46ae,
		Data4: [8]byte{0xaa, 0xe9, 0x65, 0x91, 0x9f, 0x86, 0xef, 0xf4},
	}
)

type comObj struct {
	vtbl *[64]uintptr
}

func (o *comObj) release() {
	if o == nil {
		return
	}
	_, _, _ = syscallN(o.vtbl[2], uintptr(unsafe.Pointer(o)))
}

func (o *comObj) queryInterface(iid *windows.GUID) (*comObj, error) {
	var out *comObj
	hr, _, _ := syscallN(o.vtbl[0], uintptr(unsafe.Pointer(o)), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	if err := hresultErr("QueryInterface", hr); err != nil {
		return nil, err
	}
	return out, nil
}

func syscallN(trap uintptr, args ...uintptr) (uintptr, uintptr, syscall.Errno) {
	return syscall.SyscallN(trap, args...)
}

func hresultErr(op string, hr uintptr) error {
	if int32(hr) >= 0 {
		return nil
	}
	return fmt.Errorf("%s 失败 (HRESULT=0x%08X)", op, uint32(hr))
}

type hstring uintptr

func newHString(s string) (hstring, error) {
	u16, err := windows.UTF16FromString(s)
	if err != nil {
		return 0, err
	}
	var hs hstring
	hr, _, _ := procWindowsCreateString.Call(
		uintptr(unsafe.Pointer(&u16[0])),
		uintptr(len(u16)-1),
		uintptr(unsafe.Pointer(&hs)),
	)
	if err := hresultErr("WindowsCreateString", hr); err != nil {
		return 0, err
	}
	return hs, nil
}

func (h hstring) delete() {
	if h != 0 {
		_, _, _ = procWindowsDeleteString.Call(uintptr(h))
	}
}

func (h hstring) goString() string {
	if h == 0 {
		return ""
	}
	var length uint32
	ptr, _, _ := procWindowsGetStringRawBuff.Call(uintptr(h), uintptr(unsafe.Pointer(&length)))
	if ptr == 0 || length == 0 {
		return ""
	}
	raw := *(*unsafe.Pointer)(unsafe.Pointer(&ptr))
	return windows.UTF16ToString(unsafe.Slice((*uint16)(raw), length))
}

func roActivate(className string, iid *windows.GUID) (*comObj, error) {
	hs, err := newHString(className)
	if err != nil {
		return nil, err
	}
	defer hs.delete()
	var factory *comObj
	hr, _, _ := procRoGetActivationFactory.Call(
		uintptr(hs),
		uintptr(unsafe.Pointer(iid)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if err := hresultErr("RoGetActivationFactory("+className+")", hr); err != nil {
		return nil, err
	}
	return factory, nil
}

// 轮询 IAsyncInfo 状态而非注册 COM 回调，避免在 Go 中维护跨线程回调对象与全局回调槽位。
// 返回的 closeFn 必须在 GetResults 之后调用：提前 Close 会导致 GetResults 返回 E_ILLEGAL_METHOD_CALL。
func waitAsync(op *comObj) (func(), error) {
	info, err := op.queryInterface(&iidAsyncInfo)
	if err != nil {
		return nil, err
	}
	closeFn := func() {
		_, _, _ = syscallN(info.vtbl[10], uintptr(unsafe.Pointer(info)))
		info.release()
	}

	deadline := time.Now().Add(asyncTimeout)
	for {
		var status uint32
		hr, _, _ := syscallN(info.vtbl[7], uintptr(unsafe.Pointer(info)), uintptr(unsafe.Pointer(&status)))
		if err := hresultErr("IAsyncInfo.Status", hr); err != nil {
			closeFn()
			return nil, err
		}
		switch status {
		case asyncStarted:
			if time.Now().After(deadline) {
				_, _, _ = syscallN(info.vtbl[9], uintptr(unsafe.Pointer(info)))
				closeFn()
				return nil, fmt.Errorf("等待系统热点操作超时")
			}
			time.Sleep(asyncPollInterval)
		case asyncCompleted:
			return closeFn, nil
		case asyncCanceled:
			closeFn()
			return nil, fmt.Errorf("系统热点操作已取消")
		case asyncError:
			var errCode int32
			_, _, _ = syscallN(info.vtbl[8], uintptr(unsafe.Pointer(info)), uintptr(unsafe.Pointer(&errCode)))
			closeFn()
			return nil, fmt.Errorf("系统热点异步操作失败 (HRESULT=0x%08X)", uint32(errCode))
		default:
			closeFn()
			return nil, fmt.Errorf("未知异步状态: %d", status)
		}
	}
}

func withWinRT(fn func() (Status, error)) (Status, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procRoInitialize.Call(roInitMultithreaded)
	if uint32(hr) != rpcEChangedMode {
		if err := hresultErr("RoInitialize", hr); err != nil {
			return Status{}, err
		}
		defer procRoUninitialize.Call()
	}
	return fn()
}

// IsAdmin 返回当前进程是否具有 Windows 管理员权限（UAC 已提权）。
func IsAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// ElevateSelf 通过 ShellExecuteW("runas") 触发 UAC，以管理员身份启动新实例。
// 调用方在返回 nil 后应释放单实例锁并退出当前进程。
func ElevateSelf() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("定位当前程序路径失败: %w", err)
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(exe))

	// 过滤掉 -guard / -autostart / -hidden，确保提权后立即打开界面窗口，并附加 -elevated 等待旧实例交接退出。
	var args []string
	hasElevated := false
	for _, a := range os.Args[1:] {
		switch a {
		case "-guard", "--guard", "-autostart", "--autostart", "-hidden", "--hidden":
			continue
		case "-elevated", "--elevated":
			hasElevated = true
		}
		if strings.ContainsAny(a, " \t\"") {
			args = append(args, `"`+strings.ReplaceAll(a, `"`, `\"`)+`"`)
		} else {
			args = append(args, a)
		}
	}
	if !hasElevated {
		args = append(args, "-elevated")
	}
	params, _ := windows.UTF16PtrFromString(strings.Join(args, " "))
	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)),
		uintptr(unsafe.Pointer(dir)),
		1, // SW_SHOWNORMAL
	)
	if ret <= 32 {
		if ret == 5 || callErr == windows.ERROR_CANCELLED {
			return fmt.Errorf("已取消管理员授权")
		}
		return fmt.Errorf("请求管理员权限失败 (code=%d)", ret)
	}
	return nil
}

// 记住用户本次选择共享的网络源 GUID，以便在 Query / Stop / DNS 配置时保持一致。
var (
	selectedSourceMu sync.RWMutex
	selectedSourceID string
)

func getSelectedSourceID() string {
	selectedSourceMu.RLock()
	id := selectedSourceID
	selectedSourceMu.RUnlock()
	return id
}

func setSelectedSourceID(id string) {
	selectedSourceMu.Lock()
	selectedSourceID = normalizeGUIDString(id)
	selectedSourceMu.Unlock()
}

func normalizeGUIDString(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "{")
	s = strings.TrimSuffix(s, "}")
	return strings.ToUpper(s)
}

func formatGUID(g windows.GUID) string {
	return fmt.Sprintf("%08X-%04X-%04X-%02X%02X-%02X%02X%02X%02X%02X%02X",
		g.Data1, g.Data2, g.Data3,
		g.Data4[0], g.Data4[1],
		g.Data4[2], g.Data4[3], g.Data4[4], g.Data4[5], g.Data4[6], g.Data4[7])
}

type adapterMeta struct {
	guid         string
	friendlyName string
	description  string
	ifIndex      uint32
	ipv4s        []string
	ipv4Pref     map[string]bool
	operUp       bool
}

// listWindowsAdapters 通过 GetAdaptersAddresses 采集网卡友好名称、索引与 IPv4 地址。
func listWindowsAdapters() map[string]adapterMeta {
	out := make(map[string]adapterMeta)
	flags := uint32(windows.GAA_FLAG_INCLUDE_PREFIX | windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST)
	size := uint32(32 * 1024)
	buf := make([]byte, size)
	for attempt := 0; attempt < 3; attempt++ {
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			buf = make([]byte, size)
			continue
		}
		if err != nil {
			return out
		}
		break
	}
	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		guid := normalizeGUIDString(windows.BytePtrToString(aa.AdapterName))
		if guid == "" {
			continue
		}
		meta := adapterMeta{
			guid:         guid,
			friendlyName: windows.UTF16PtrToString(aa.FriendlyName),
			description:  windows.UTF16PtrToString(aa.Description),
			ifIndex:      aa.IfIndex,
			operUp:       aa.OperStatus == windows.IfOperStatusUp,
		}
		for ua := aa.FirstUnicastAddress; ua != nil; ua = ua.Next {
			if ua.Address.Sockaddr == nil {
				continue
			}
			if ua.Address.Sockaddr.Addr.Family == windows.AF_INET {
				sa := (*windows.RawSockaddrInet4)(unsafe.Pointer(ua.Address.Sockaddr))
				ip := net.IPv4(sa.Addr[0], sa.Addr[1], sa.Addr[2], sa.Addr[3]).String()
				meta.ipv4s = append(meta.ipv4s, ip)
				if ua.DadState == windows.IpDadStatePreferred {
					if meta.ipv4Pref == nil {
						meta.ipv4Pref = make(map[string]bool)
					}
					meta.ipv4Pref[ip] = true
				}
			}
		}
		out[guid] = meta
	}
	return out
}

func ianaTypeName(iana uint32, friendly, desc string) string {
	lower := strings.ToLower(friendly + " " + desc)
	if strings.Contains(lower, "wintun") || strings.Contains(lower, "clash") ||
		strings.Contains(lower, "wireguard") || strings.Contains(lower, "openvpn") ||
		strings.Contains(lower, "tap-windows") || strings.Contains(lower, "vpn") ||
		strings.Contains(lower, "sing-box") || strings.Contains(lower, "tailscale") ||
		strings.Contains(lower, "mihomo") {
		return "vpn"
	}
	switch iana {
	case 71:
		return "wifi"
	case 6:
		return "ethernet"
	case 243, 244:
		return "cellular"
	case 53, 131:
		return "vpn"
	default:
		return "other"
	}
}

// collectShareProfiles 枚举系统内所有可供共享的连接配置文件，并定位目标 profile。
func collectShareProfiles(wantID string) (profiles []ShareProfile, target *comObj, targetInfo ShareProfile, err error) {
	netInfo, err := roActivate("Windows.Networking.Connectivity.NetworkInformation", &iidNetworkInformationStatics)
	if err != nil {
		return nil, nil, ShareProfile{}, err
	}
	defer netInfo.release()

	statics, err := roActivate("Windows.Networking.NetworkOperators.NetworkOperatorTetheringManager", &iidTetheringManagerStatics2)
	if err != nil {
		return nil, nil, ShareProfile{}, err
	}
	defer statics.release()

	adapters := listWindowsAdapters()
	wantID = normalizeGUIDString(wantID)

	// 先读取默认上网配置，确定默认网卡 GUID，并保留兜底引用。
	var defProfile *comObj
	var defGUID string
	hr, _, _ := syscallN(netInfo.vtbl[7], uintptr(unsafe.Pointer(netInfo)), uintptr(unsafe.Pointer(&defProfile)))
	if int32(hr) >= 0 && defProfile != nil {
		defGUID = profileAdapterGUID(defProfile)
	}

	var vec *comObj
	hr, _, _ = syscallN(netInfo.vtbl[6], uintptr(unsafe.Pointer(netInfo)), uintptr(unsafe.Pointer(&vec)))
	if int32(hr) >= 0 && vec != nil {
		defer vec.release()
		var count uint32
		if hrCnt, _, _ := syscallN(vec.vtbl[7], uintptr(unsafe.Pointer(vec)), uintptr(unsafe.Pointer(&count))); int32(hrCnt) >= 0 {
			seen := make(map[string]bool)
			for i := uint32(0); i < count; i++ {
				var p *comObj
				if hrAt, _, _ := syscallN(vec.vtbl[6], uintptr(unsafe.Pointer(vec)), uintptr(i), uintptr(unsafe.Pointer(&p))); int32(hrAt) < 0 || p == nil {
					continue
				}
				info := inspectProfile(p, statics, adapters, defGUID)
				if info.ID == "" || seen[info.ID] {
					p.release()
					continue
				}
				// 跳过明显无连接且非默认的历史 Wi-Fi 配置，保持下拉列表干净。
				if !info.Connected && !info.Default {
					p.release()
					continue
				}
				seen[info.ID] = true
				profiles = append(profiles, info)

				if wantID != "" && info.ID == wantID && target == nil {
					target = p
					targetInfo = info
					continue
				}
				p.release()
			}
		}
	}

	// 若未找到显式指定的源（或未指定），回退到默认上网连接。
	if target == nil && defProfile != nil {
		target = defProfile
		targetInfo = inspectProfile(defProfile, statics, adapters, defGUID)
		defProfile = nil
		found := false
		for _, p := range profiles {
			if p.ID == targetInfo.ID {
				found = true
				break
			}
		}
		if !found && targetInfo.ID != "" {
			profiles = append([]ShareProfile{targetInfo}, profiles...)
		}
	} else if defProfile != nil {
		defProfile.release()
	}

	return profiles, target, targetInfo, nil
}

func profileAdapterGUID(p *comObj) string {
	var adapter *comObj
	// IConnectionProfile::get_NetworkAdapter = slot 11
	hr, _, _ := syscallN(p.vtbl[11], uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&adapter)))
	if int32(hr) < 0 || adapter == nil {
		return ""
	}
	defer adapter.release()
	var g windows.GUID
	// INetworkAdapter::get_NetworkAdapterId = slot 10
	hr, _, _ = syscallN(adapter.vtbl[10], uintptr(unsafe.Pointer(adapter)), uintptr(unsafe.Pointer(&g)))
	if int32(hr) < 0 {
		return ""
	}
	return formatGUID(g)
}

func inspectProfile(p, tetheringStatics *comObj, adapters map[string]adapterMeta, defGUID string) ShareProfile {
	var nameHS hstring
	_, _, _ = syscallN(p.vtbl[6], uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&nameHS)))
	name := nameHS.goString()
	nameHS.delete()

	var connLevel uint32
	_, _, _ = syscallN(p.vtbl[7], uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&connLevel)))

	var guid string
	var iana uint32
	var adapter *comObj
	if hr, _, _ := syscallN(p.vtbl[11], uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&adapter))); int32(hr) >= 0 && adapter != nil {
		var g windows.GUID
		if hrG, _, _ := syscallN(adapter.vtbl[10], uintptr(unsafe.Pointer(adapter)), uintptr(unsafe.Pointer(&g))); int32(hrG) >= 0 {
			guid = formatGUID(g)
		}
		_, _, _ = syscallN(adapter.vtbl[8], uintptr(unsafe.Pointer(adapter)), uintptr(unsafe.Pointer(&iana)))
		adapter.release()
	}

	var capVal uint32 = 6
	if tetheringStatics != nil {
		_, _, _ = syscallN(tetheringStatics.vtbl[6], uintptr(unsafe.Pointer(tetheringStatics)), uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&capVal)))
	}

	meta := adapters[guid]
	adapterName := meta.friendlyName
	if adapterName == "" {
		adapterName = meta.description
	}
	if name == "" {
		name = adapterName
	}

	return ShareProfile{
		ID:          guid,
		Name:        name,
		AdapterName: adapterName,
		Type:        ianaTypeName(iana, meta.friendlyName, meta.description),
		Connected:   connLevel > 0, // LocalAccess / ConstrainedInternetAccess / InternetAccess
		Default:     guid != "" && guid == defGUID,
		Sharable:    capVal == 0,
	}
}

func openTetheringManager(sourceID string) (mgr *comObj, profiles []ShareProfile, active ShareProfile, unsupported string, err error) {
	profiles, profile, info, err := collectShareProfiles(sourceID)
	if err != nil {
		return nil, nil, ShareProfile{}, "", err
	}
	if profile == nil {
		return nil, profiles, ShareProfile{}, "当前没有可共享的联网连接", nil
	}
	defer profile.release()

	statics, err := roActivate("Windows.Networking.NetworkOperators.NetworkOperatorTetheringManager", &iidTetheringManagerStatics2)
	if err != nil {
		return nil, profiles, info, "", err
	}
	defer statics.release()

	var capVal uint32
	hr, _, _ := syscallN(statics.vtbl[6], uintptr(unsafe.Pointer(statics)), uintptr(unsafe.Pointer(profile)), uintptr(unsafe.Pointer(&capVal)))
	if err := hresultErr("GetTetheringCapabilityFromConnectionProfile", hr); err != nil {
		return nil, profiles, info, "", err
	}
	if capVal != 0 {
		return nil, profiles, info, "系统不允许共享：" + capabilityName(capVal), nil
	}

	hr, _, _ = syscallN(statics.vtbl[7], uintptr(unsafe.Pointer(statics)), uintptr(unsafe.Pointer(profile)), uintptr(unsafe.Pointer(&mgr)))
	if err := hresultErr("CreateFromConnectionProfile", hr); err != nil {
		switch uint32(hr) {
		case 0x8007007F, 0x80070032, 0x80070490, 0x80070002:
			return nil, profiles, info, "当前系统不支持移动热点功能（缺少无线网卡或系统热点组件）", nil
		}
		return nil, profiles, info, "", err
	}
	return mgr, profiles, info, "", nil
}

func bandToString(v uint32) string {
	switch v {
	case 1:
		return Band24
	case 2:
		return Band5
	case 3:
		return Band6
	default:
		return BandAuto
	}
}

func stringToBand(s string) (uint32, bool) {
	switch s {
	case BandAuto:
		return 0, true
	case Band24:
		return 1, true
	case Band5:
		return 2, true
	case Band6:
		return 3, true
	default:
		return 0, false
	}
}

func readBandInfo(apCfg *comObj) (band string, supported []string) {
	band = BandAuto
	supported = []string{BandAuto}
	cfg2, err := apCfg.queryInterface(&iidAPConfig2)
	if err != nil || cfg2 == nil {
		return band, supported
	}
	defer cfg2.release()

	var cur uint32
	// INetworkOperatorTetheringAccessPointConfiguration2::get_Band = slot 8
	if hr, _, _ := syscallN(cfg2.vtbl[8], uintptr(unsafe.Pointer(cfg2)), uintptr(unsafe.Pointer(&cur))); int32(hr) >= 0 {
		band = bandToString(cur)
	}
	// IsBandSupported = slot 6
	for _, b := range []struct {
		code uint32
		name string
	}{
		{1, Band24},
		{2, Band5},
		{3, Band6},
	} {
		var ok uint8
		if hr, _, _ := syscallN(cfg2.vtbl[6], uintptr(unsafe.Pointer(cfg2)), uintptr(b.code), uintptr(unsafe.Pointer(&ok))); int32(hr) >= 0 && ok != 0 {
			supported = append(supported, b.name)
		}
	}
	return band, supported
}

// readARPTable 读取 Windows IPv4 ARP 缓存表，返回 归一化 MAC -> IPv4 映射。
func readARPTable() map[string]string {
	res := make(map[string]string)
	var size uint32
	_, _, _ = procGetIpNetTable.Call(0, uintptr(unsafe.Pointer(&size)), 0)
	if size < 4 || size > 4*1024*1024 {
		return res
	}
	buf := make([]byte, size)
	ret, _, _ := procGetIpNetTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0)
	if ret != 0 {
		return res
	}
	num := binary.LittleEndian.Uint32(buf[0:4])
	const rowSize = 24
	for i := uint32(0); i < num; i++ {
		off := 4 + int(i)*rowSize
		if off+rowSize > len(buf) {
			break
		}
		physLen := binary.LittleEndian.Uint32(buf[off+4 : off+8])
		dwType := binary.LittleEndian.Uint32(buf[off+20 : off+24])
		// 仅采信动态(3)与静态(4) ARP 记录，跳过无效(2)。
		if physLen != 6 || (dwType != 3 && dwType != 4) {
			continue
		}
		mac := fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X",
			buf[off+8], buf[off+9], buf[off+10], buf[off+11], buf[off+12], buf[off+13])
		ip := net.IPv4(buf[off+16], buf[off+17], buf[off+18], buf[off+19]).String()
		// 优先保留热点默认网段 192.168.137.x。
		if prev, exists := res[mac]; !exists || (!strings.HasPrefix(prev, "192.168.137.") && strings.HasPrefix(ip, "192.168.137.")) {
			res[mac] = ip
		}
	}
	return res
}

func readTetheringClients(mgr *comObj) []Client {
	cm, err := mgr.queryInterface(&iidTetheringClientManager)
	if err != nil || cm == nil {
		return []Client{}
	}
	defer cm.release()

	var vec *comObj
	// INetworkOperatorTetheringClientManager::GetTetheringClients = slot 6
	hr, _, _ := syscallN(cm.vtbl[6], uintptr(unsafe.Pointer(cm)), uintptr(unsafe.Pointer(&vec)))
	if int32(hr) < 0 || vec == nil {
		return []Client{}
	}
	defer vec.release()

	var count uint32
	if hr, _, _ := syscallN(vec.vtbl[7], uintptr(unsafe.Pointer(vec)), uintptr(unsafe.Pointer(&count))); int32(hr) < 0 {
		count = 0
	}

	arp := readARPTable()
	leases := fallbackDHCPLeases()
	seenMAC := make(map[string]bool, count)
	clients := make([]Client, 0, count)
	for i := uint32(0); i < count; i++ {
		var c *comObj
		if hr, _, _ := syscallN(vec.vtbl[6], uintptr(unsafe.Pointer(vec)), uintptr(i), uintptr(unsafe.Pointer(&c))); int32(hr) < 0 || c == nil {
			continue
		}
		var macHS hstring
		_, _, _ = syscallN(c.vtbl[6], uintptr(unsafe.Pointer(c)), uintptr(unsafe.Pointer(&macHS)))
		mac := NormalizeMAC(macHS.goString())
		macHS.delete()

		var hostName string
		var ipAddr string
		var hostsVec *comObj
		if hrH, _, _ := syscallN(c.vtbl[7], uintptr(unsafe.Pointer(c)), uintptr(unsafe.Pointer(&hostsVec))); int32(hrH) >= 0 && hostsVec != nil {
			var hCount uint32
			if hrHC, _, _ := syscallN(hostsVec.vtbl[7], uintptr(unsafe.Pointer(hostsVec)), uintptr(unsafe.Pointer(&hCount))); int32(hrHC) >= 0 {
				for j := uint32(0); j < hCount; j++ {
					var hn *comObj
					if hrHI, _, _ := syscallN(hostsVec.vtbl[6], uintptr(unsafe.Pointer(hostsVec)), uintptr(j), uintptr(unsafe.Pointer(&hn))); int32(hrHI) < 0 || hn == nil {
						continue
					}
					var dispHS hstring
					// IHostName::get_DisplayName = slot 8
					_, _, _ = syscallN(hn.vtbl[8], uintptr(unsafe.Pointer(hn)), uintptr(unsafe.Pointer(&dispHS)))
					val := strings.TrimSpace(dispHS.goString())
					dispHS.delete()
					hn.release()
					if val == "" {
						continue
					}
					if parsed := net.ParseIP(val); parsed != nil {
						if parsed.To4() != nil && ipAddr == "" {
							ipAddr = parsed.To4().String()
						}
					} else if hostName == "" {
						hostName = val
					}
				}
			}
			hostsVec.release()
		}
		c.release()

		if l, ok := leases[mac]; ok {
			if ipAddr == "" && l.IP != nil {
				ipAddr = l.IP.String()
			}
			if hostName == "" && l.HostName != "" {
				hostName = l.HostName
			}
		}
		if ipAddr == "" {
			ipAddr = arp[mac]
		}
		seenMAC[mac] = true
		clients = append(clients, Client{
			MAC:      mac,
			IP:       ipAddr,
			HostName: hostName,
			Vendor:   LookupVendor(mac),
			Blocked:  isClientBlocked(mac, ipAddr),
		})
	}
	// 当系统 SharedAccess 未接管 DHCP 时，WinRT 的 GetTetheringClients 可能滞后，补充应急 DHCP 已活跃租约。
	for mac, l := range leases {
		if seenMAC[mac] || l.IP == nil {
			continue
		}
		ipStr := l.IP.String()
		if arp[mac] == "" {
			continue
		}
		clients = append(clients, Client{
			MAC:      mac,
			IP:       ipStr,
			HostName: l.HostName,
			Vendor:   LookupVendor(mac),
			Blocked:  isClientBlocked(mac, ipStr),
		})
	}
	return clients
}

// mibIfRow2 对应 Windows SDK netioapi.h 中的 MIB_IF_ROW2（1352 字节），用于读取 64 位网卡流量计数。
type mibIfRow2 struct {
	InterfaceLuid               uint64
	InterfaceIndex              uint32
	InterfaceGuid               windows.GUID
	Alias                       [257]uint16
	Description                 [257]uint16
	PhysicalAddressLength       uint32
	PhysicalAddress             [32]byte
	PermanentPhysicalAddress    [32]byte
	Mtu                         uint32
	Type                        uint32
	TunnelType                  uint32
	MediaType                   uint32
	PhysicalMediumType          uint32
	AccessType                  uint32
	DirectionType               uint32
	InterfaceAndOperStatusFlags byte
	_                           [3]byte
	OperStatus                  uint32
	AdminStatus                 uint32
	MediaConnectState           uint32
	NetworkGuid                 windows.GUID
	ConnectionType              uint32
	_                           uint32
	TransmitLinkSpeed           uint64
	ReceiveLinkSpeed            uint64
	InOctets                    uint64
	InUcastPkts                 uint64
	InNUcastPkts                uint64
	InDiscards                  uint64
	InErrors                    uint64
	InUnknownProtos             uint64
	InUcastOctets               uint64
	InMulticastOctets           uint64
	InBroadcastOctets           uint64
	OutOctets                   uint64
	OutUcastPkts                uint64
	OutNUcastPkts               uint64
	OutDiscards                 uint64
	OutErrors                   uint64
	OutUcastOctets              uint64
	OutMulticastOctets          uint64
	OutBroadcastOctets          uint64
	OutQLen                     uint64
}

type trafficSample struct {
	mu      sync.Mutex
	ifIndex uint32
	sent    uint64
	recv    uint64
	at      time.Time
}

var hotspotTraffic trafficSample

// findHotspotAdapter 查找 Windows 移动热点对应的虚拟网卡（192.168.137.1 或 Wi-Fi Direct Virtual Adapter）。
func findHotspotAdapter() (ifIndex uint32, gatewayIP string) {
	idx, gw, _ := findHotspotAdapterDetail()
	return idx, gw
}

func findHotspotAdapterDetail() (ifIndex uint32, gatewayIP string, preferred bool) {
	if selfRunning, _, _, selfIfIdx, selfGW, _, _, _ := globalSelfAP.snapshot(); selfRunning && selfIfIdx != 0 && selfGW != "" {
		adapters := listWindowsAdapters()
		for _, a := range adapters {
			if a.ifIndex == selfIfIdx {
				return selfIfIdx, selfGW, a.ipv4Pref[selfGW]
			}
		}
		return selfIfIdx, selfGW, true
	}

	adapters := listWindowsAdapters()
	var fallbackIdx uint32
	var fallbackPref bool
	for _, a := range adapters {
		for _, ip := range a.ipv4s {
			if strings.HasPrefix(ip, "192.168.173.") || strings.HasPrefix(ip, "192.168.137.") {
				return a.ifIndex, ip, a.ipv4Pref[ip]
			}
		}
		if a.operUp && strings.Contains(strings.ToLower(a.description), "wi-fi direct virtual adapter") {
			fallbackIdx = a.ifIndex
			if len(a.ipv4s) > 0 {
				gatewayIP = a.ipv4s[0]
				fallbackPref = a.ipv4Pref[gatewayIP]
			}
		}
	}
	return fallbackIdx, gatewayIP, fallbackPref
}

func hasWiFiHardwareAdapter() bool {
	for _, a := range listWindowsAdapters() {
		low := strings.ToLower(a.friendlyName + " " + a.description)
		if strings.Contains(low, "wi-fi") || strings.Contains(low, "wlan") ||
			strings.Contains(low, "wireless") || strings.Contains(low, "802.11") {
			return true
		}
	}
	return false
}

func detectHotspotGatewayIP() string {
	_, gw := findHotspotAdapter()
	return gw
}

func sampleHotspotTraffic(running bool) (TrafficStats, string) {
	if !running {
		hotspotTraffic.mu.Lock()
		hotspotTraffic.ifIndex = 0
		hotspotTraffic.at = time.Time{}
		hotspotTraffic.mu.Unlock()
		return TrafficStats{}, ""
	}
	idx, gw := findHotspotAdapter()
	if idx == 0 {
		return TrafficStats{}, gw
	}
	var row mibIfRow2
	row.InterfaceIndex = idx
	ret, _, _ := procGetIfEntry2.Call(uintptr(unsafe.Pointer(&row)))
	if ret != 0 {
		return TrafficStats{}, gw
	}
	// 从热点设备视角看：网卡发出(OutOctets)=客户端下载，网卡收到(InOctets)=客户端上传。
	downBytes := row.OutOctets
	upBytes := row.InOctets
	now := time.Now()

	hotspotTraffic.mu.Lock()
	var upSpeed, downSpeed uint64
	if hotspotTraffic.ifIndex == idx && !hotspotTraffic.at.IsZero() {
		dt := now.Sub(hotspotTraffic.at).Seconds()
		if dt >= 0.2 {
			if upBytes >= hotspotTraffic.sent {
				upSpeed = uint64(float64(upBytes-hotspotTraffic.sent) / dt)
			}
			if downBytes >= hotspotTraffic.recv {
				downSpeed = uint64(float64(downBytes-hotspotTraffic.recv) / dt)
			}
		}
	}
	hotspotTraffic.ifIndex = idx
	hotspotTraffic.sent = upBytes
	hotspotTraffic.recv = downBytes
	hotspotTraffic.at = now
	hotspotTraffic.mu.Unlock()

	return TrafficStats{
		BytesSent: upBytes,
		BytesRecv: downBytes,
		UpSpeed:   upSpeed,
		DownSpeed: downSpeed,
	}, gw
}

func readStatus(mgr *comObj, profiles []ShareProfile, active ShareProfile, errMsg string) (Status, error) {
	var maxClients, clients, opState uint32
	hr, _, _ := syscallN(mgr.vtbl[6], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&maxClients)))
	if err := hresultErr("get_MaxClientCount", hr); err != nil {
		return Status{}, err
	}
	hr, _, _ = syscallN(mgr.vtbl[7], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&clients)))
	if err := hresultErr("get_ClientCount", hr); err != nil {
		return Status{}, err
	}
	hr, _, _ = syscallN(mgr.vtbl[8], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&opState)))
	if err := hresultErr("get_TetheringOperationalState", hr); err != nil {
		return Status{}, err
	}

	var apCfg *comObj
	hr, _, _ = syscallN(mgr.vtbl[9], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&apCfg)))
	if err := hresultErr("GetCurrentAccessPointConfiguration", hr); err != nil {
		return Status{}, err
	}
	defer apCfg.release()

	var ssidHS hstring
	hr, _, _ = syscallN(apCfg.vtbl[6], uintptr(unsafe.Pointer(apCfg)), uintptr(unsafe.Pointer(&ssidHS)))
	if err := hresultErr("get_Ssid", hr); err != nil {
		return Status{}, err
	}
	ssid := ssidHS.goString()
	ssidHS.delete()

	// get_Passphrase = slot 8，用于在前端生成 Wi-Fi 扫码二维码与密码一键复制。
	var passHS hstring
	var passphrase string
	if hrP, _, _ := syscallN(apCfg.vtbl[8], uintptr(unsafe.Pointer(apCfg)), uintptr(unsafe.Pointer(&passHS))); int32(hrP) >= 0 {
		passphrase = passHS.goString()
		passHS.delete()
	}

	band, supportedBands := readBandInfo(apCfg)
	running := opState == tetheringStateOn

	// 未运行时优先展示本程序持久化保存的随机/自定义账号密码，避免被系统旧配置覆盖。
	if !running {
		persisted := loadPersistedConfig()
		if persisted.SSID != "" {
			ssid = persisted.SSID
		}
		if persisted.Password != "" {
			passphrase = persisted.Password
		}
		if persisted.Band != "" {
			band = persisted.Band
		}
	}

	traffic, gw := sampleHotspotTraffic(running)
	if running {
		if idx, gwIP := findHotspotAdapter(); idx != 0 && gwIP != "" {
			if IsAdmin() {
				_ = ensureAllRoutingForwarding(idx)
			}
			optimizeWLANForHotspot()
			ensureFallbackDHCP(idx, gwIP)
		}
	} else {
		restoreWLANAfterHotspot()
		CleanupFallbackDHCP()
		CleanupSelfRouterNAT()
	}

	var clientList []Client
	if running {
		clientList = readTetheringClients(mgr)
	} else {
		clientList = []Client{}
	}
	clientCount := int(clients)
	if len(clientList) > clientCount {
		clientCount = len(clientList)
	}

	natMode := "system"
	subnet := ""
	if gw != "" {
		subnet = subnetFromGateway(gw)
	}
	if running {
		fbActive, fwOK := fallbackDHCPStatus()
		curNAT, curSubnet, natErr := currentNATInfo()
		if curSubnet != "" {
			subnet = curSubnet
		}
		if fbActive {
			if curNAT != "" && curNAT != "none" {
				natMode = curNAT
			} else {
				natMode = "none"
			}
			if errMsg == "" {
				if !IsAdmin() || !fwOK {
					errMsg = "检测到系统共享服务未建立 DHCP/NAT（手机会显示「已连接但无网络」）；请点击「解锁高阶」以管理员身份启用自研虚拟路由引擎（Wi-Fi Direct + WinNAT）"
				} else if natMode == "none" && natErr != "" {
					errMsg = "内置 NAT 转发未就绪：" + natErr
				}
			}
		}
	} else {
		natMode = "none"
	}

	profiles = collectUnrestrictedShareProfiles(profiles)
	if profiles == nil {
		profiles = []ShareProfile{}
	}

	wiredStatus, wiredAdapters := queryWiredState()
	engine := "system"
	if !running && IsAdmin() {
		engine = "self"
	}

	return Status{
		Supported:      true,
		Running:        running,
		SSID:           ssid,
		Passphrase:     passphrase,
		Band:           band,
		SupportedBands: supportedBands,
		Clients:        clientCount,
		MaxClients:     int(maxClients),
		ClientList:     clientList,
		SourceID:       active.ID,
		SourceName:     active.Name,
		Profiles:       profiles,
		Traffic:        traffic,
		GatewayIP:      gw,
		Subnet:         subnet,
		Engine:         engine,
		NATMode:        natMode,
		IsAdmin:        IsAdmin(),
		Wired:          wiredStatus,
		WiredAdapters:  wiredAdapters,
		ProxyBridge:    ProxyBridgeState(),
		DNS:            DNSProtectionState(),
		Router:         RouterTelemetryState(),
		Error:          errMsg,
	}, nil
}

func configureAP(mgr *comObj, cfg Config) error {
	needCreds := cfg.SSID != "" && cfg.Password != ""
	bandCode, needBand := stringToBand(cfg.Band)
	if !needCreds && !needBand {
		return nil
	}

	var apCfg *comObj
	hr, _, _ := syscallN(mgr.vtbl[9], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&apCfg)))
	if err := hresultErr("GetCurrentAccessPointConfiguration", hr); err != nil {
		return err
	}
	defer apCfg.release()

	if needCreds {
		ssidHS, err := newHString(cfg.SSID)
		if err != nil {
			return err
		}
		defer ssidHS.delete()
		hr, _, _ = syscallN(apCfg.vtbl[7], uintptr(unsafe.Pointer(apCfg)), uintptr(ssidHS))
		if err := hresultErr("put_Ssid", hr); err != nil {
			return err
		}

		passHS, err := newHString(cfg.Password)
		if err != nil {
			return err
		}
		defer passHS.delete()
		hr, _, _ = syscallN(apCfg.vtbl[9], uintptr(unsafe.Pointer(apCfg)), uintptr(passHS))
		if err := hresultErr("put_Passphrase", hr); err != nil {
			return err
		}
	}

	if needBand {
		if cfg2, err := apCfg.queryInterface(&iidAPConfig2); err == nil && cfg2 != nil {
			defer cfg2.release()
			// INetworkOperatorTetheringAccessPointConfiguration2::put_Band = slot 9
			hrBand, _, _ := syscallN(cfg2.vtbl[9], uintptr(unsafe.Pointer(cfg2)), uintptr(bandCode))
			if err := hresultErr("put_Band", hrBand); err != nil {
				return err
			}
		}
	}

	var action *comObj
	hr, _, _ = syscallN(mgr.vtbl[10], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(apCfg)), uintptr(unsafe.Pointer(&action)))
	if err := hresultErr("ConfigureAccessPointAsync", hr); err != nil {
		return err
	}
	defer action.release()

	closeAsync, err := waitAsync(action)
	if err != nil {
		return err
	}
	defer closeAsync()
	hr, _, _ = syscallN(action.vtbl[8], uintptr(unsafe.Pointer(action)))
	return hresultErr("ConfigureAccessPointAsync.GetResults", hr)
}

func runTetheringOp(mgr *comObj, slot int, label string) (string, error) {
	var asyncOp *comObj
	hr, _, _ := syscallN(mgr.vtbl[slot], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&asyncOp)))
	if err := hresultErr(label, hr); err != nil {
		return "", err
	}
	defer asyncOp.release()

	closeAsync, err := waitAsync(asyncOp)
	if err != nil {
		return "", err
	}
	defer closeAsync()

	var result *comObj
	hr, _, _ = syscallN(asyncOp.vtbl[8], uintptr(unsafe.Pointer(asyncOp)), uintptr(unsafe.Pointer(&result)))
	if err := hresultErr(label+".GetResults", hr); err != nil {
		return "", err
	}
	defer result.release()

	var opStatus uint32
	hr, _, _ = syscallN(result.vtbl[6], uintptr(unsafe.Pointer(result)), uintptr(unsafe.Pointer(&opStatus)))
	if err := hresultErr("OperationResult.Status", hr); err != nil {
		return "", err
	}
	if opStatus == 0 {
		return "", nil
	}

	var extraHS hstring
	_, _, _ = syscallN(result.vtbl[7], uintptr(unsafe.Pointer(result)), uintptr(unsafe.Pointer(&extraHS)))
	defer extraHS.delete()
	extra := extraHS.goString()
	if extra != "" {
		return fmt.Sprintf("%s失败：%s %s", label, operationStatusName(opStatus), extra), nil
	}
	return fmt.Sprintf("%s失败：%s", label, operationStatusName(opStatus)), nil
}

// ensureWiFiRadioOn 检查本机 Wi-Fi 无线电开关：若处于软件关闭状态则通过原生 WinRT Radio 接口自动打开，
// 返回 true 表示本次确实执行了打开操作，供调用方按需等待驱动就绪。
func ensureWiFiRadioOn() bool {
	statics, err := roActivate("Windows.Devices.Radios.Radio", &iidRadioStatics)
	if err != nil {
		return false
	}
	defer statics.release()

	var asyncOp *comObj
	hr, _, _ := syscallN(statics.vtbl[6], uintptr(unsafe.Pointer(statics)), uintptr(unsafe.Pointer(&asyncOp)))
	if int32(hr) < 0 || asyncOp == nil {
		return false
	}
	defer asyncOp.release()

	closeAsync, err := waitAsync(asyncOp)
	if err != nil {
		return false
	}
	defer closeAsync()

	var list *comObj
	hr, _, _ = syscallN(asyncOp.vtbl[8], uintptr(unsafe.Pointer(asyncOp)), uintptr(unsafe.Pointer(&list)))
	if int32(hr) < 0 || list == nil {
		return false
	}
	defer list.release()

	var count uint32
	hr, _, _ = syscallN(list.vtbl[7], uintptr(unsafe.Pointer(list)), uintptr(unsafe.Pointer(&count)))
	if int32(hr) < 0 {
		return false
	}

	turnedOn := false
	for i := uint32(0); i < count; i++ {
		var radio *comObj
		hr, _, _ = syscallN(list.vtbl[6], uintptr(unsafe.Pointer(list)), uintptr(i), uintptr(unsafe.Pointer(&radio)))
		if int32(hr) < 0 || radio == nil {
			continue
		}
		var kind, state uint32
		hrKind, _, _ := syscallN(radio.vtbl[11], uintptr(unsafe.Pointer(radio)), uintptr(unsafe.Pointer(&kind)))
		hrState, _, _ := syscallN(radio.vtbl[9], uintptr(unsafe.Pointer(radio)), uintptr(unsafe.Pointer(&state)))
		// RadioKind.WiFi = 1, RadioState.Off = 2, RadioState.On = 1
		if int32(hrKind) >= 0 && int32(hrState) >= 0 && kind == 1 && state == 2 {
			var setOp *comObj
			hrSet, _, _ := syscallN(radio.vtbl[6], uintptr(unsafe.Pointer(radio)), 1, uintptr(unsafe.Pointer(&setOp)))
			if int32(hrSet) >= 0 && setOp != nil {
				if closeSet, err := waitAsync(setOp); err == nil {
					var access uint32
					_, _, _ = syscallN(setOp.vtbl[8], uintptr(unsafe.Pointer(setOp)), uintptr(unsafe.Pointer(&access)))
					closeSet()
					if access == 1 {
						turnedOn = true
					}
				}
				setOp.release()
			}
		}
		radio.release()
	}
	if turnedOn {
		time.Sleep(1500 * time.Millisecond)
	}
	return turnedOn
}

func capabilityName(v uint32) string {
	switch v {
	case 0:
		return "允许共享"
	case 1:
		return "已被系统组策略禁用"
	case 2:
		return "无线网卡硬件不支持移动热点"
	case 3:
		return "被网络运营商策略限制"
	case 4:
		return "当前 Windows 版本不支持"
	case 5:
		return "缺少系统必需组件"
	case 6:
		return "未知原因被禁用"
	case 7:
		return "系统权限受限"
	default:
		return fmt.Sprintf("错误码(%d)", v)
	}
}

func operationStatusName(v uint32) string {
	switch v {
	case 0:
		return "成功"
	case 1:
		return "未知错误"
	case 2:
		return "移动宽带设备未开启"
	case 3:
		return "电脑的 Wi-Fi 开关未打开，请先打开系统 Wi-Fi 后重试"
	case 4:
		return "系统授权检查超时"
	case 5:
		return "系统授权检查失败"
	case 6:
		return "热点正在切换中，请稍候重试"
	case 7:
		return "蓝牙设备未开启"
	case 8:
		return "当前网络受限，无法共享"
	case 9:
		return "热点已处于开启状态"
	case 10:
		return "无线电受系统策略限制"
	case 11:
		return "无线频段冲突，请先断开当前 Wi-Fi 连接或切换频段"
	default:
		return fmt.Sprintf("错误码(%d)", v)
	}
}

func unsupportedStatus(profiles []ShareProfile, reason string) Status {
	if profiles == nil {
		profiles = []ShareProfile{}
	}
	wiredStatus, wiredAdapters := queryWiredState()
	return Status{
		Supported:     false,
		ClientList:    []Client{},
		Profiles:      profiles,
		IsAdmin:       IsAdmin(),
		Wired:         wiredStatus,
		WiredAdapters: wiredAdapters,
		ProxyBridge:   ProxyBridgeState(),
		DNS:           DNSProtectionState(),
		Router:        RouterTelemetryState(),
		Error:         reason,
	}
}

func buildSelfRouterStatus(profiles []ShareProfile, active ShareProfile, errMsg string) Status {
	running, ssid, pass, ifIdx, gw, subnet, natMode, selfErr := globalSelfAP.snapshot()
	if errMsg == "" {
		errMsg = selfErr
	}
	profiles = collectUnrestrictedShareProfiles(profiles)
	if active.Name == "" {
		wantID := getSelectedSourceID()
		for _, p := range profiles {
			if wantID != "" && p.ID == wantID {
				active = p
				break
			}
			if p.Default {
				active = p
			}
		}
		if active.Name == "" && len(profiles) > 0 {
			active = profiles[0]
		}
	}

	var clients []Client
	var traffic TrafficStats
	if running {
		clients = readSelfRouterClients(ifIdx, gw)
		traffic, _ = sampleHotspotTraffic(true)
	} else {
		clients = []Client{}
		traffic, _ = sampleHotspotTraffic(false)
		persisted := loadPersistedConfig()
		if persisted.SSID != "" {
			ssid = persisted.SSID
		}
		if persisted.Password != "" {
			pass = persisted.Password
		}
		if ssid == "" || pass == "" {
			sSSID, sPass := globalSelfAP.savedCreds()
			if ssid == "" {
				ssid = sSSID
			}
			if pass == "" {
				pass = sPass
			}
		}
		if ssid == "" || pass == "" {
			sysSSID, sysPass := readSystemSavedAPCreds()
			if ssid == "" {
				ssid = sysSSID
			}
			if pass == "" {
				pass = sysPass
			}
		}
	}

	if curNAT, curSubnet, _ := currentNATInfo(); running {
		if curNAT != "" {
			natMode = curNAT
		}
		if curSubnet != "" {
			subnet = curSubnet
		}
	}

	band := BandAuto
	supportedBands := []string{BandAuto, Band24, Band5}
	if !running {
		persisted := loadPersistedConfig()
		if persisted.Band != "" {
			band = persisted.Band
		}
	}

	wiredStatus, wiredAdapters := queryWiredState()
	return Status{
		Supported:      true,
		Running:        running,
		SSID:           ssid,
		Passphrase:     pass,
		Band:           band,
		SupportedBands: supportedBands,
		Clients:        len(clients),
		MaxClients:     selfRouterMaxClients,
		ClientList:     clients,
		SourceID:       active.ID,
		SourceName:     active.Name,
		Profiles:       profiles,
		Traffic:        traffic,
		GatewayIP:      gw,
		Subnet:         subnet,
		Engine:         "self",
		NATMode:        natMode,
		IsAdmin:        IsAdmin(),
		Wired:          wiredStatus,
		WiredAdapters:  wiredAdapters,
		ProxyBridge:    ProxyBridgeState(),
		DNS:            DNSProtectionState(),
		Router:         RouterTelemetryState(),
		Error:          errMsg,
	}
}

func Query() (Status, error) {
	if selfRunning, _, _, _, _, _, _, _ := globalSelfAP.snapshot(); selfRunning {
		var profiles []ShareProfile
		var active ShareProfile
		_, _ = withWinRT(func() (Status, error) {
			p, target, info, err := collectShareProfiles(getSelectedSourceID())
			if err == nil {
				profiles = p
				active = info
				if target != nil {
					target.release()
				}
			}
			return Status{}, nil
		})
		return buildSelfRouterStatus(profiles, active, ""), nil
	}

	return withWinRT(func() (Status, error) {
		mgr, profiles, active, unsupported, err := openTetheringManager(getSelectedSourceID())
		if err != nil {
			if hasWiFiHardwareAdapter() {
				return buildSelfRouterStatus(profiles, active, ""), nil
			}
			return Status{}, err
		}
		if unsupported != "" {
			// 即使 Windows 移动热点被组策略/VPN/无联网状态限制，只要电脑具备无线网卡，仍支持自研虚拟路由引擎！
			if hasWiFiHardwareAdapter() {
				hint := ""
				if !IsAdmin() {
					hint = "Windows 自带热点受限（" + unsupported + "）；请点击「解锁高阶」以管理员身份启用自研虚拟路由引擎，彻底绕过系统限制"
				}
				return buildSelfRouterStatus(profiles, active, hint), nil
			}
			return unsupportedStatus(collectUnrestrictedShareProfiles(profiles), unsupported), nil
		}
		defer mgr.release()
		return readStatus(mgr, profiles, active, "")
	})
}

func waitOperationalState(mgr *comObj, want uint32) {
	deadline := time.Now().Add(stateSettleLimit)
	for time.Now().Before(deadline) {
		var opState uint32
		hr, _, _ := syscallN(mgr.vtbl[8], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&opState)))
		if int32(hr) < 0 || opState == want {
			return
		}
		time.Sleep(statePollInterval)
	}
}

func Start(cfg Config) (Status, error) {
	cfg.SSID = strings.TrimSpace(cfg.SSID)
	setSelectedSourceID(cfg.SourceID)

	// 若未在请求中传 SSID/密码（如首页快捷开关），自动带入用户已保存的持久化配置。
	if cfg.SSID == "" && cfg.Password == "" {
		persisted := loadPersistedConfig()
		if persisted.SSID != "" && persisted.Password != "" {
			cfg.SSID = persisted.SSID
			cfg.Password = persisted.Password
		}
		if cfg.Band == "" && persisted.Band != "" {
			cfg.Band = persisted.Band
		}
		if cfg.SourceID == "" && persisted.SourceID != "" {
			cfg.SourceID = persisted.SourceID
			setSelectedSourceID(cfg.SourceID)
		}
	} else if cfg.SSID != "" && cfg.Password != "" {
		// 启动时同步持久化本次账号密码，确保停机/重启后不丢失。
		_ = savePersistedConfig(cfg)
		globalSelfAP.rememberCreds(cfg.SSID, cfg.Password)
	}

	// 仅当用户显式选择 5 GHz / 6 GHz 频段时，才尝试通过 Windows 原生硬件 AP 启动（Wi-Fi Direct API 不支持指定 5 GHz）；
	// 若系统热点受限或启动失败，立即回落至自研 SoftAP。默认 auto 频段在管理员模式下直接走自研虚拟路由引擎，避免撞上系统 icssvc 故障。
	if cfg.Band == Band5 || cfg.Band == Band6 {
		if IsAdmin() {
			CleanupSelfRouterNAT()
		}
		st, err := startSystemHotspotWithRouterHeal(cfg)
		if err == nil && st.Running {
			return st, nil
		}
		if IsAdmin() {
			if selfErr := startSelfSoftAP(cfg); selfErr == nil {
				return Query()
			}
		}
		if err != nil {
			return Status{}, err
		}
		return st, nil
	}

	// 管理员模式下优先启用参考 Connectify Hotspot 23 架构的自研虚拟路由引擎：
	// Wi-Fi Direct Legacy SoftAP + 192.168.173.1/24 + 自研 DHCP + 多上游 DNS/去广告 + 原生 WinNAT，
	// 彻底绕开 Windows 移动热点与 SharedAccess (ICS) 限制，根治「已连接但无网络」。
	if IsAdmin() {
		selfErr := startSelfSoftAP(cfg)
		if selfErr == nil {
			return Query()
		}
		// 若极少数老旧无线网卡驱动不支持 WiFiDirectAdvertisementPublisher，自动回落到系统热点 + 自研 DHCP/DNS/WinNAT。
		st, err := startSystemHotspotWithRouterHeal(cfg)
		if err != nil {
			return Status{}, fmt.Errorf("自研热点启动失败（%v），系统热点回落亦失败: %w", selfErr, err)
		}
		return st, nil
	}

	// 普通权限下无法配置虚拟网卡静态 IP 与内核 WinNAT；先尝试系统热点并提示用户解锁管理员启用自研路由引擎。
	return startSystemHotspotWithRouterHeal(cfg)
}

func startSystemHotspotWithRouterHeal(cfg Config) (Status, error) {
	return withWinRT(func() (Status, error) {
		mgr, profiles, active, unsupported, err := openTetheringManager(getSelectedSourceID())
		if err != nil {
			return Status{}, err
		}
		if unsupported != "" {
			if hasWiFiHardwareAdapter() && !IsAdmin() {
				return buildSelfRouterStatus(profiles, active, "Windows 自带热点受限（"+unsupported+"）；请点击右上角「解锁高阶」以管理员身份启动自研虚拟路由引擎"), nil
			}
			return unsupportedStatus(collectUnrestrictedShareProfiles(profiles), unsupported), nil
		}
		defer mgr.release()

		if err := configureAP(mgr, cfg); err != nil {
			return Status{}, err
		}

		st, err := readStatus(mgr, profiles, active, "")
		if err != nil {
			return Status{}, err
		}
		if st.Running {
			return st, nil
		}

		wokeRadio := ensureWiFiRadioOn()

		errMsg, err := runTetheringOp(mgr, 11, "启动")
		if err != nil {
			return Status{}, err
		}
		if wokeRadio && errMsg != "" {
			time.Sleep(1500 * time.Millisecond)
			errMsg, err = runTetheringOp(mgr, 11, "启动")
			if err != nil {
				return Status{}, err
			}
		}
		if errMsg == "" {
			waitOperationalState(mgr, tetheringStateOn)
			waitHotspotGatewayReady()
			if idx, _ := findHotspotAdapter(); idx != 0 && IsAdmin() {
				_ = ensureAllRoutingForwarding(idx)
			}
			optimizeWLANForHotspot()
		}
		st, err = readStatus(mgr, profiles, active, errMsg)
		if err != nil {
			return Status{}, err
		}
		if errMsg == "" && !st.Running {
			st.Error = "热点未能开启，请先确认电脑的 Wi-Fi 开关已打开"
		}
		return st, nil
	})
}

func Stop() (Status, error) {
	if selfRunning, _, _, _, _, _, _, _ := globalSelfAP.snapshot(); selfRunning {
		stopSelfSoftAP()
		return Query()
	}
	return withWinRT(func() (Status, error) {
		mgr, profiles, active, unsupported, err := openTetheringManager(getSelectedSourceID())
		if err != nil {
			CleanupFallbackDHCP()
			CleanupSelfRouterNAT()
			return Status{}, err
		}
		if unsupported != "" {
			CleanupFallbackDHCP()
			CleanupSelfRouterNAT()
			return buildSelfRouterStatus(profiles, active, ""), nil
		}
		defer mgr.release()

		st, err := readStatus(mgr, profiles, active, "")
		if err != nil {
			return Status{}, err
		}
		if !st.Running {
			return st, nil
		}

		errMsg, err := runTetheringOp(mgr, 12, "关闭")
		if err != nil {
			return Status{}, err
		}
		if errMsg == "" {
			waitOperationalState(mgr, tetheringStateOff)
			restoreWLANAfterHotspot()
			CleanupFallbackDHCP()
			CleanupSelfRouterNAT()
		}
		return readStatus(mgr, profiles, active, errMsg)
	})
}

// waitHotspotGatewayReady 在热点刚启动后等待虚拟网卡的 192.168.137.1 地址完成 DAD（离开 Tentative），
// 并留出短暂窗口给系统 SharedAccess 绑定 UDP 67，避免抢在健康的原生 ICS 之前启动应急 DHCP。
func waitHotspotGatewayReady() {
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		idx, gwStr, pref := findHotspotAdapterDetail()
		gw := net.ParseIP(gwStr).To4()
		if idx != 0 && gw != nil && !gw.IsLinkLocalUnicast() && pref {
			// 同时验证 Winsock 已可真正绑定该网关地址（离开 Tentative / 重配置过渡态）。
			if c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: gw, Port: 0}); err == nil {
				_ = c.Close()
				// 略等 500ms 给系统 SharedAccess 留出绑定 67 端口的窗口。
				time.Sleep(500 * time.Millisecond)
				// 二次确认地址在过渡后依然可绑定。
				if c2, err2 := net.ListenUDP("udp4", &net.UDPAddr{IP: gw, Port: 0}); err2 == nil {
					_ = c2.Close()
					return
				}
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// Shutdown 在应用退出时统一清理所有由本程序创建的网络/防火墙/代理/DNS/有线共享状态。
func Shutdown(stopHotspot bool) {
	restoreWLANAfterHotspot()
	if stopHotspot {
		stopSelfSoftAP()
	}
	stopRouterWatchdog()
	CleanupFallbackDHCP()
	CleanupSelfRouterNAT()
	CleanupProxyBridge()
	CleanupDNS()
	CleanupFirewallRules()
	CleanupWired()
	if stopHotspot {
		_, _ = Stop()
	}
}
