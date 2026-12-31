//go:build windows

package hotspot

import (
	"fmt"
	"net"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	clsctxInprocServer = 0x1
	variantTrue        = 0xFFFF
	variantFalse       = 0x0000

	netFwRuleDirIn      = 1
	netFwRuleDirOut     = 2
	netFwActionBlock    = 0
	netFwActionAllow    = 1
	netFwProfile2All    = 0x7fffffff
	netFwProtocolICMPv4 = 1
	netFwProtocolTCP    = 6
	netFwProtocolUDP    = 17
	netFwProtocolAny    = 256
	fwRuleGroupName     = "ReverseTether Hotspot"
	fwBlockRulePrefixIn = "RvtHotspotBlock_In_"
	fwBlockRulePrefixOu = "RvtHotspotBlock_Out_"
	fwAllowRulePrefix   = "RvtHotspotAllow_"
)

var (
	modOle32             = windows.NewLazySystemDLL("ole32.dll")
	procCoCreateInstance = modOle32.NewProc("CoCreateInstance")
	procCoInitializeEx   = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize   = modOle32.NewProc("CoUninitialize")

	modOleAut32        = windows.NewLazySystemDLL("oleaut32.dll")
	procSysAllocString = modOleAut32.NewProc("SysAllocString")
	procSysFreeString  = modOleAut32.NewProc("SysFreeString")
	procVariantClear   = modOleAut32.NewProc("VariantClear")
)

var (
	clsidNetFwPolicy2 = windows.GUID{
		Data1: 0xE2B3C97F, Data2: 0x6AE1, Data3: 0x41AC,
		Data4: [8]byte{0x81, 0x7A, 0xF6, 0xF9, 0x21, 0x66, 0xD7, 0xDD},
	}
	iidNetFwPolicy2 = windows.GUID{
		Data1: 0x98325047, Data2: 0xC671, Data3: 0x4174,
		Data4: [8]byte{0x8D, 0x81, 0xDE, 0xFC, 0xD3, 0xF0, 0x31, 0x86},
	}
	clsidNetFwRule = windows.GUID{
		Data1: 0x2C5BC43E, Data2: 0x3369, Data3: 0x4C33,
		Data4: [8]byte{0xAB, 0x0C, 0xBE, 0x94, 0x69, 0x67, 0x7A, 0xF4},
	}
	iidNetFwRule = windows.GUID{
		Data1: 0xAF230D27, Data2: 0xBABA, Data3: 0x4E42,
		Data4: [8]byte{0xAC, 0xED, 0xF5, 0x24, 0xF2, 0x2C, 0xFC, 0xE2},
	}
)

type bstr uintptr

func newBSTR(s string) (bstr, error) {
	u16, err := windows.UTF16PtrFromString(s)
	if err != nil {
		return 0, err
	}
	ptr, _, _ := procSysAllocString.Call(uintptr(unsafe.Pointer(u16)))
	if ptr == 0 {
		return 0, fmt.Errorf("SysAllocString 失败")
	}
	return bstr(ptr), nil
}

func (b bstr) free() {
	if b != 0 {
		_, _, _ = procSysFreeString.Call(uintptr(b))
	}
}

func (b bstr) goString() string {
	if b == 0 {
		return ""
	}
	ptr := uintptr(b)
	raw := *(*unsafe.Pointer)(unsafe.Pointer(&ptr))
	return windows.UTF16PtrToString((*uint16)(raw))
}

func withCOM(fn func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procCoInitializeEx.Call(0, 0) // COINIT_MULTITHREADED = 0
	if uint32(hr) != rpcEChangedMode {
		if int32(hr) < 0 {
			return hresultErr("CoInitializeEx", hr)
		}
		defer procCoUninitialize.Call()
	}
	return fn()
}

func coCreate(clsid, iid *windows.GUID) (*comObj, error) {
	var out *comObj
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(clsid)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(iid)),
		uintptr(unsafe.Pointer(&out)),
	)
	if err := hresultErr("CoCreateInstance", hr); err != nil {
		return nil, err
	}
	return out, nil
}

type blockedRecord struct {
	mac string
	ip  string
}

var (
	fwMu           sync.Mutex
	blockedClients = map[string]blockedRecord{} // key = normalized MAC or IP
	ownedFWRules   = map[string]bool{}
)

func isClientBlocked(mac, ip string) bool {
	fwMu.Lock()
	defer fwMu.Unlock()
	if mac != "" {
		if _, ok := blockedClients[NormalizeMAC(mac)]; ok {
			return true
		}
	}
	if ip != "" {
		for _, r := range blockedClients {
			if r.ip == ip {
				return true
			}
		}
	}
	return false
}

// SetClientBlocked 对标 Connectify 23 单设备访问控制：
// 通过原生 Windows Firewall COM 接口阻断或放行指定热点客户端 IP 的入站与出站流量。
func SetClientBlocked(mac, ip string, blocked bool) error {
	if !IsAdmin() {
		return ErrAdminRequired
	}
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil || parsed.To4() == nil {
		return fmt.Errorf("未获取到设备有效的 IPv4 地址（%q），请等待设备完成 DHCP 分配后再试", ip)
	}
	cleanIP := parsed.To4().String()
	normMAC := NormalizeMAC(mac)
	inName := fwBlockRulePrefixIn + cleanIP
	outName := fwBlockRulePrefixOu + cleanIP

	err := withCOM(func() error {
		policy, err := coCreate(&clsidNetFwPolicy2, &iidNetFwPolicy2)
		if err != nil {
			return err
		}
		defer policy.release()

		var rules *comObj
		// INetFwPolicy2::get_Rules = slot 18
		hr, _, _ := syscallN(policy.vtbl[18], uintptr(unsafe.Pointer(policy)), uintptr(unsafe.Pointer(&rules)))
		if err := hresultErr("INetFwPolicy2.get_Rules", hr); err != nil {
			return err
		}
		defer rules.release()

		// 先删除同名旧规则，保证幂等。
		_ = removeFWRule(rules, inName)
		_ = removeFWRule(rules, outName)

		if !blocked {
			return nil
		}
		if err := addFWRule(rules, fwRuleSpec{
			name:        inName,
			description: "阻止热点客户端入站访问（由反向网络共享创建）",
			direction:   netFwRuleDirIn,
			action:      netFwActionBlock,
			protocol:    netFwProtocolAny,
			remoteAddrs: cleanIP,
		}); err != nil {
			return err
		}
		if err := addFWRule(rules, fwRuleSpec{
			name:        outName,
			description: "阻止热点客户端出站访问（由反向网络共享创建）",
			direction:   netFwRuleDirOut,
			action:      netFwActionBlock,
			protocol:    netFwProtocolAny,
			remoteAddrs: cleanIP,
		}); err != nil {
			_ = removeFWRule(rules, inName)
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}

	fwMu.Lock()
	key := normMAC
	if key == "" {
		key = cleanIP
	}
	if blocked {
		blockedClients[key] = blockedRecord{mac: normMAC, ip: cleanIP}
		ownedFWRules[inName] = true
		ownedFWRules[outName] = true
	} else {
		delete(blockedClients, key)
		for k, r := range blockedClients {
			if r.ip == cleanIP {
				delete(blockedClients, k)
			}
		}
		delete(ownedFWRules, inName)
		delete(ownedFWRules, outName)
	}
	_ = saveFWLedger(defaultFWLedgerPath(), ownedFWRules)
	fwMu.Unlock()
	return nil
}

func ensureInboundPortAllow(tag, proto string, port int) error {
	scope := "LocalSubnet,192.168.173.0/24,192.168.137.0/24"
	if _, subnet, _ := currentNATInfo(); subnet != "" && !strings.Contains(scope, subnet) {
		scope += "," + subnet
	}
	return ensureInboundPortAllowScope(tag, proto, port, scope)
}

func ensureInboundICMPAllow(tag, remoteAddrs string) error {
	if !IsAdmin() {
		return ErrAdminRequired
	}
	ruleName := fmt.Sprintf("%s%s_ICMPv4", fwAllowRulePrefix, tag)
	err := withCOM(func() error {
		policy, err := coCreate(&clsidNetFwPolicy2, &iidNetFwPolicy2)
		if err != nil {
			return err
		}
		defer policy.release()
		var rules *comObj
		hr, _, _ := syscallN(policy.vtbl[18], uintptr(unsafe.Pointer(policy)), uintptr(unsafe.Pointer(&rules)))
		if err := hresultErr("INetFwPolicy2.get_Rules", hr); err != nil {
			return err
		}
		defer rules.release()
		_ = removeFWRule(rules, ruleName)
		return addFWRule(rules, fwRuleSpec{
			name:        ruleName,
			description: "允许热点局域网设备 ICMP 连通性探测（由反向网络共享创建）",
			direction:   netFwRuleDirIn,
			action:      netFwActionAllow,
			protocol:    netFwProtocolICMPv4,
			remoteAddrs: remoteAddrs,
		})
	})
	if err == nil {
		fwMu.Lock()
		ownedFWRules[ruleName] = true
		_ = saveFWLedger(defaultFWLedgerPath(), ownedFWRules)
		fwMu.Unlock()
	}
	return err
}

func removeInboundICMPAllow(tag string) error {
	if !IsAdmin() {
		return nil
	}
	ruleName := fmt.Sprintf("%s%s_ICMPv4", fwAllowRulePrefix, tag)
	err := withCOM(func() error {
		policy, err := coCreate(&clsidNetFwPolicy2, &iidNetFwPolicy2)
		if err != nil {
			return err
		}
		defer policy.release()
		var rules *comObj
		hr, _, _ := syscallN(policy.vtbl[18], uintptr(unsafe.Pointer(policy)), uintptr(unsafe.Pointer(&rules)))
		if err := hresultErr("INetFwPolicy2.get_Rules", hr); err != nil {
			return err
		}
		defer rules.release()
		return removeFWRule(rules, ruleName)
	})
	fwMu.Lock()
	delete(ownedFWRules, ruleName)
	_ = saveFWLedger(defaultFWLedgerPath(), ownedFWRules)
	fwMu.Unlock()
	return err
}

func ensureInboundPortAllowScope(tag, proto string, port int, remoteAddrs string) error {
	if !IsAdmin() {
		return ErrAdminRequired
	}
	protoNum := int32(netFwProtocolTCP)
	if strings.EqualFold(proto, "UDP") {
		protoNum = netFwProtocolUDP
	}
	ruleName := fmt.Sprintf("%s%s_%s_%d", fwAllowRulePrefix, tag, strings.ToUpper(proto), port)

	err := withCOM(func() error {
		policy, err := coCreate(&clsidNetFwPolicy2, &iidNetFwPolicy2)
		if err != nil {
			return err
		}
		defer policy.release()
		var rules *comObj
		hr, _, _ := syscallN(policy.vtbl[18], uintptr(unsafe.Pointer(policy)), uintptr(unsafe.Pointer(&rules)))
		if err := hresultErr("INetFwPolicy2.get_Rules", hr); err != nil {
			return err
		}
		defer rules.release()

		_ = removeFWRule(rules, ruleName)
		return addFWRule(rules, fwRuleSpec{
			name:        ruleName,
			description: "允许热点局域网设备访问本机共享服务（由反向网络共享创建）",
			direction:   netFwRuleDirIn,
			action:      netFwActionAllow,
			protocol:    protoNum,
			localPorts:  fmt.Sprintf("%d", port),
			remoteAddrs: remoteAddrs,
		})
	})
	if err == nil {
		fwMu.Lock()
		ownedFWRules[ruleName] = true
		_ = saveFWLedger(defaultFWLedgerPath(), ownedFWRules)
		fwMu.Unlock()
	}
	return err
}

func removeInboundPortAllow(tag, proto string, port int) error {
	if !IsAdmin() {
		return nil
	}
	ruleName := fmt.Sprintf("%s%s_%s_%d", fwAllowRulePrefix, tag, strings.ToUpper(proto), port)
	err := withCOM(func() error {
		policy, err := coCreate(&clsidNetFwPolicy2, &iidNetFwPolicy2)
		if err != nil {
			return err
		}
		defer policy.release()
		var rules *comObj
		hr, _, _ := syscallN(policy.vtbl[18], uintptr(unsafe.Pointer(policy)), uintptr(unsafe.Pointer(&rules)))
		if err := hresultErr("INetFwPolicy2.get_Rules", hr); err != nil {
			return err
		}
		defer rules.release()
		return removeFWRule(rules, ruleName)
	})
	fwMu.Lock()
	delete(ownedFWRules, ruleName)
	_ = saveFWLedger(defaultFWLedgerPath(), ownedFWRules)
	fwMu.Unlock()
	return err
}

// ReconcileStaleFirewallRules 在管理员启动时幂等清理上次进程异常崩溃遗留的防火墙规则。
func ReconcileStaleFirewallRules() {
	if !IsAdmin() {
		return
	}
	ledgerPath := defaultFWLedgerPath()
	stale := loadFWLedger(ledgerPath)
	if len(stale) == 0 {
		return
	}
	_ = withCOM(func() error {
		policy, err := coCreate(&clsidNetFwPolicy2, &iidNetFwPolicy2)
		if err != nil {
			return err
		}
		defer policy.release()
		var rules *comObj
		hr, _, _ := syscallN(policy.vtbl[18], uintptr(unsafe.Pointer(policy)), uintptr(unsafe.Pointer(&rules)))
		if int32(hr) < 0 || rules == nil {
			return nil
		}
		defer rules.release()
		for _, n := range stale {
			_ = removeFWRule(rules, n)
		}
		return nil
	})
	fwMu.Lock()
	_ = saveFWLedger(ledgerPath, ownedFWRules)
	fwMu.Unlock()
}

// CleanupFirewallRules 在程序退出时撤销所有由本进程创建的防火墙规则，不残留系统策略。
func CleanupFirewallRules() {
	ledgerPath := defaultFWLedgerPath()
	fwMu.Lock()
	namesSet := make(map[string]bool, len(ownedFWRules))
	for n := range ownedFWRules {
		namesSet[n] = true
	}
	for _, n := range loadFWLedger(ledgerPath) {
		namesSet[n] = true
	}
	names := make([]string, 0, len(namesSet))
	for n := range namesSet {
		names = append(names, n)
	}
	blockedClients = map[string]blockedRecord{}
	ownedFWRules = map[string]bool{}
	_ = saveFWLedger(ledgerPath, ownedFWRules)
	fwMu.Unlock()

	if len(names) == 0 || !IsAdmin() {
		return
	}
	_ = withCOM(func() error {
		policy, err := coCreate(&clsidNetFwPolicy2, &iidNetFwPolicy2)
		if err != nil {
			return err
		}
		defer policy.release()
		var rules *comObj
		hr, _, _ := syscallN(policy.vtbl[18], uintptr(unsafe.Pointer(policy)), uintptr(unsafe.Pointer(&rules)))
		if int32(hr) < 0 || rules == nil {
			return nil
		}
		defer rules.release()
		for _, n := range names {
			_ = removeFWRule(rules, n)
		}
		return nil
	})
}

type fwRuleSpec struct {
	name        string
	description string
	direction   int32
	action      int32
	protocol    int32
	localPorts  string
	remoteAddrs string
}

func putRuleBSTR(rule *comObj, slot int, val string) error {
	bs, err := newBSTR(val)
	if err != nil {
		return err
	}
	defer bs.free()
	hr, _, _ := syscallN(rule.vtbl[slot], uintptr(unsafe.Pointer(rule)), uintptr(bs))
	return hresultErr(fmt.Sprintf("INetFwRule.slot[%d]", slot), hr)
}

func addFWRule(rules *comObj, spec fwRuleSpec) error {
	rule, err := coCreate(&clsidNetFwRule, &iidNetFwRule)
	if err != nil {
		return err
	}
	defer rule.release()

	// 槽位均对照 Windows SDK 10.0.26100.0 netfw.h INetFwRuleVtbl 核验：
	// 8=put_Name, 10=put_Description, 16=put_Protocol, 18=put_LocalPorts,
	// 24=put_RemoteAddresses, 28=put_Direction, 34=put_Enabled, 36=put_Grouping,
	// 38=put_Profiles, 42=put_Action
	if err := putRuleBSTR(rule, 8, spec.name); err != nil {
		return err
	}
	if err := putRuleBSTR(rule, 10, spec.description); err != nil {
		return err
	}
	if err := putRuleBSTR(rule, 36, fwRuleGroupName); err != nil {
		return err
	}
	if hr, _, _ := syscallN(rule.vtbl[16], uintptr(unsafe.Pointer(rule)), uintptr(spec.protocol)); int32(hr) < 0 {
		return hresultErr("INetFwRule.put_Protocol", hr)
	}
	if spec.localPorts != "" {
		if err := putRuleBSTR(rule, 18, spec.localPorts); err != nil {
			return err
		}
	}
	if spec.remoteAddrs != "" {
		if err := putRuleBSTR(rule, 24, spec.remoteAddrs); err != nil {
			return err
		}
	}
	if hr, _, _ := syscallN(rule.vtbl[28], uintptr(unsafe.Pointer(rule)), uintptr(spec.direction)); int32(hr) < 0 {
		return hresultErr("INetFwRule.put_Direction", hr)
	}
	if hr, _, _ := syscallN(rule.vtbl[38], uintptr(unsafe.Pointer(rule)), uintptr(netFwProfile2All)); int32(hr) < 0 {
		return hresultErr("INetFwRule.put_Profiles", hr)
	}
	if hr, _, _ := syscallN(rule.vtbl[42], uintptr(unsafe.Pointer(rule)), uintptr(spec.action)); int32(hr) < 0 {
		return hresultErr("INetFwRule.put_Action", hr)
	}
	if hr, _, _ := syscallN(rule.vtbl[34], uintptr(unsafe.Pointer(rule)), uintptr(variantTrue)); int32(hr) < 0 {
		return hresultErr("INetFwRule.put_Enabled", hr)
	}

	// INetFwRules::Add = slot 8
	hr, _, _ := syscallN(rules.vtbl[8], uintptr(unsafe.Pointer(rules)), uintptr(unsafe.Pointer(rule)))
	return hresultErr("INetFwRules.Add", hr)
}

func removeFWRule(rules *comObj, name string) error {
	bs, err := newBSTR(name)
	if err != nil {
		return err
	}
	defer bs.free()
	// INetFwRules::Remove = slot 9
	hr, _, _ := syscallN(rules.vtbl[9], uintptr(unsafe.Pointer(rules)), uintptr(bs))
	return hresultErr("INetFwRules.Remove", hr)
}
