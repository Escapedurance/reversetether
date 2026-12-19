//go:build windows

package hotspot

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	dnsInterfaceSettingsVersion1 = 0x0001
	dnsSettingNameServer         = 0x0002
)

var (
	procGetInterfaceDnsSettings  = modIphlpapi.NewProc("GetInterfaceDnsSettings")
	procSetInterfaceDnsSettings  = modIphlpapi.NewProc("SetInterfaceDnsSettings")
	procFreeInterfaceDnsSettings = modIphlpapi.NewProc("FreeInterfaceDnsSettings")
)

// dnsInterfaceSettings 对应 Windows SDK netioapi.h 中的 DNS_INTERFACE_SETTINGS。
type dnsInterfaceSettings struct {
	Version             uint32
	_                   uint32
	Flags               uint64
	Domain              *uint16
	NameServer          *uint16
	SearchList          *uint16
	RegistrationEnabled uint32
	RegisterAdapterName uint32
	EnableLLMNR         uint32
	QueryAdapterName    uint32
	ProfileNameServer   *uint16
}

type dnsController struct {
	mu           sync.Mutex
	enabled      bool
	preset       string
	customDNS    string
	upstream     string
	adBlock      bool
	routerBound  bool
	routerListen string
	ifaceGUID    windows.GUID
	hasSaved     bool
	savedNS      string
	server       *adBlockServer
	lastErr      string
}

var globalDNS = &dnsController{preset: DNSPresetSystem}

// desiredRouterDNSConfig 返回自研热点内置 DNS 服务器应当使用的上游列表与去广告开关。
func desiredRouterDNSConfig(fallbackHostDNS []net.IP) (upstreams []string, adBlock bool) {
	globalDNS.mu.Lock()
	enabled := globalDNS.enabled
	preset := globalDNS.preset
	custom := globalDNS.customDNS
	ab := globalDNS.adBlock
	globalDNS.mu.Unlock()

	if enabled {
		if servers, err := ResolveDNSPreset(preset, custom); err == nil && len(servers) > 0 {
			return servers, ab
		}
		adBlock = ab
	}
	for _, ip := range fallbackHostDNS {
		if ip4 := ip.To4(); ip4 != nil {
			upstreams = append(upstreams, ip4.String())
		}
	}
	return upstreams, adBlock
}

func callInterfaceDnsAPI(proc *windows.LazyProc, guid *windows.GUID, settings *dnsInterfaceSettings) uintptr {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		// Windows x64 ABI：超过 8 字节的值传递结构体由调用方传递指针。
		ret, _, _ := proc.Call(uintptr(unsafe.Pointer(guid)), uintptr(unsafe.Pointer(settings)))
		return ret
	}
	// Windows x86 ABI：16 字节 GUID 按 4 个 uint32 压栈。
	words := (*[4]uint32)(unsafe.Pointer(guid))
	ret, _, _ := proc.Call(
		uintptr(words[0]), uintptr(words[1]), uintptr(words[2]), uintptr(words[3]),
		uintptr(unsafe.Pointer(settings)),
	)
	return ret
}

func getInterfaceDNS(guid windows.GUID) (string, error) {
	if err := procGetInterfaceDnsSettings.Find(); err != nil {
		return "", fmt.Errorf("当前 Windows 版本不支持原生 DNS 配置接口")
	}
	var st dnsInterfaceSettings
	st.Version = dnsInterfaceSettingsVersion1
	ret := callInterfaceDnsAPI(procGetInterfaceDnsSettings, &guid, &st)
	if ret != 0 {
		return "", fmt.Errorf("读取网卡 DNS 设置失败 (err=%d)", ret)
	}
	defer procFreeInterfaceDnsSettings.Call(uintptr(unsafe.Pointer(&st)))
	if st.NameServer == nil {
		return "", nil
	}
	return windows.UTF16PtrToString(st.NameServer), nil
}

func setInterfaceDNS(guid windows.GUID, nameServers string) error {
	if err := procSetInterfaceDnsSettings.Find(); err != nil {
		return fmt.Errorf("当前 Windows 版本不支持原生 DNS 配置接口")
	}
	nsPtr, err := windows.UTF16PtrFromString(nameServers)
	if err != nil {
		return err
	}
	st := dnsInterfaceSettings{
		Version:    dnsInterfaceSettingsVersion1,
		Flags:      dnsSettingNameServer,
		NameServer: nsPtr,
	}
	ret := callInterfaceDnsAPI(procSetInterfaceDnsSettings, &guid, &st)
	if ret != 0 {
		return fmt.Errorf("写入网卡 DNS 设置失败 (err=%d)", ret)
	}
	return nil
}

func parseWindowsGUID(s string) (windows.GUID, error) {
	norm := normalizeGUIDString(s)
	if norm == "" {
		return windows.GUID{}, fmt.Errorf("网卡 GUID 为空")
	}
	return windows.GUIDFromString("{" + norm + "}")
}

func findTargetUpstreamGUID() (windows.GUID, error) {
	if id := getSelectedSourceID(); id != "" {
		if g, err := parseWindowsGUID(id); err == nil {
			return g, nil
		}
	}
	// 通过 WinRT 读取当前默认上网连接网卡 GUID。
	var guidStr string
	_, _ = withWinRT(func() (Status, error) {
		_, profile, info, err := collectShareProfiles("")
		if err == nil && profile != nil {
			profile.release()
			guidStr = info.ID
		}
		return Status{}, nil
	})
	if guidStr == "" {
		return windows.GUID{}, fmt.Errorf("未找到当前活跃的联网网卡")
	}
	return parseWindowsGUID(guidStr)
}

// ConfigureDNSProtection 配置自定义 DNS 预设与全网广告拦截（对标 Connectify 23 DNS + Ad Blocker）。
// 若自研路由热点内置 DNS 正在运行，直接热更新热点网关 :53 转发器（不篡改电脑主网卡 DNS、不与 Clash 127.0.0.1:53 冲突）；
// 否则回落到管理员模式修改上游网卡 DNS。
func ConfigureDNSProtection(cfg DNSProtectionConfig) (DNSProtectionStatus, error) {
	if !cfg.Enabled || (!cfg.AdBlock && (cfg.Preset == "" || cfg.Preset == DNSPresetSystem)) {
		CleanupDNS()
		return DNSProtectionState(), nil
	}

	servers, err := ResolveDNSPreset(cfg.Preset, cfg.CustomDNS)
	if err != nil {
		return DNSProtectionState(), err
	}

	// 优先直接热更新自研热点路由器的内置 DNS/去广告服务器（无需改动主机上行网卡 DNS）。
	if listenAddr, ok := applyRouterDNSConfig(servers, cfg.AdBlock); ok {
		resolvedUp := strings.Join(servers, ", ")
		if resolvedUp == "" {
			resolvedUp = "跟随系统 + 公共容灾"
		}
		globalDNS.mu.Lock()
		oldSrv := globalDNS.server
		globalDNS.server = nil
		needRestore := globalDNS.hasSaved
		oldGUID := globalDNS.ifaceGUID
		oldSavedNS := globalDNS.savedNS
		globalDNS.hasSaved = false
		globalDNS.savedNS = ""
		globalDNS.enabled = true
		globalDNS.preset = cfg.Preset
		if globalDNS.preset == "" {
			globalDNS.preset = DNSPresetSystem
		}
		globalDNS.customDNS = cfg.CustomDNS
		globalDNS.upstream = resolvedUp
		globalDNS.adBlock = cfg.AdBlock
		globalDNS.routerBound = true
		globalDNS.routerListen = listenAddr
		globalDNS.lastErr = ""
		globalDNS.mu.Unlock()

		if oldSrv != nil {
			oldSrv.close()
		}
		if needRestore && IsAdmin() {
			_ = setInterfaceDNS(oldGUID, oldSavedNS)
		}
		return DNSProtectionState(), nil
	}

	if !IsAdmin() {
		return DNSProtectionState(), ErrAdminRequired
	}
	guid, err := findTargetUpstreamGUID()
	if err != nil {
		return DNSProtectionState(), err
	}

	// 先停止旧实例并恢复原 DNS（若之前修改的是同一块网卡，则沿用最初保存的原始 DNS）。
	globalDNS.mu.Lock()
	oldSrv := globalDNS.server
	globalDNS.server = nil
	needRestore := globalDNS.hasSaved && globalDNS.ifaceGUID != guid
	oldGUID := globalDNS.ifaceGUID
	oldSavedNS := globalDNS.savedNS
	if needRestore {
		globalDNS.hasSaved = false
		globalDNS.savedNS = ""
	}
	globalDNS.mu.Unlock()

	if oldSrv != nil {
		oldSrv.close()
	}
	if needRestore {
		_ = setInterfaceDNS(oldGUID, oldSavedNS)
	}

	globalDNS.mu.Lock()
	if !globalDNS.hasSaved {
		if curNS, gErr := getInterfaceDNS(guid); gErr == nil {
			globalDNS.savedNS = curNS
			globalDNS.ifaceGUID = guid
			globalDNS.hasSaved = true
		}
	}
	savedNS := globalDNS.savedNS
	globalDNS.mu.Unlock()

	var srv *adBlockServer
	var targetNS string
	var resolvedUpstream string

	if cfg.AdBlock {
		up := "223.5.5.5"
		if len(servers) > 0 {
			up = servers[0]
		} else if savedNS != "" {
			fields := strings.FieldsFunc(savedNS, func(r rune) bool { return r == ',' || r == ' ' })
			if len(fields) > 0 && fields[0] != "127.0.0.1" {
				up = fields[0]
			}
		}
		resolvedUpstream = up
		s, sErr := newAdBlockServer("127.0.0.1:53", up+":53", true)
		if sErr != nil {
			globalDNS.mu.Lock()
			globalDNS.lastErr = sErr.Error()
			globalDNS.mu.Unlock()
			return DNSProtectionState(), sErr
		}
		srv = s
		targetNS = "127.0.0.1"
	} else {
		resolvedUpstream = strings.Join(servers, ", ")
		targetNS = strings.Join(servers, ",")
	}

	if err := setInterfaceDNS(guid, targetNS); err != nil {
		if srv != nil {
			srv.close()
		}
		globalDNS.mu.Lock()
		globalDNS.lastErr = err.Error()
		globalDNS.mu.Unlock()
		return DNSProtectionState(), err
	}

	globalDNS.mu.Lock()
	globalDNS.enabled = true
	globalDNS.preset = cfg.Preset
	if globalDNS.preset == "" {
		globalDNS.preset = DNSPresetSystem
	}
	globalDNS.customDNS = cfg.CustomDNS
	globalDNS.upstream = resolvedUpstream
	globalDNS.adBlock = cfg.AdBlock
	globalDNS.routerBound = false
	globalDNS.routerListen = ""
	globalDNS.server = srv
	globalDNS.lastErr = ""
	globalDNS.mu.Unlock()

	return DNSProtectionState(), nil
}

// DNSProtectionState 返回当前自定义 DNS 与广告拦截的实时状态和拦截计数。
func DNSProtectionState() DNSProtectionStatus {
	globalDNS.mu.Lock()
	st := DNSProtectionStatus{
		Enabled:   globalDNS.enabled,
		Active:    globalDNS.enabled && (globalDNS.server != nil || globalDNS.routerBound || globalDNS.upstream != ""),
		Preset:    globalDNS.preset,
		CustomDNS: globalDNS.customDNS,
		Upstream:  globalDNS.upstream,
		AdBlock:   globalDNS.adBlock,
		Error:     globalDNS.lastErr,
	}
	srv := globalDNS.server
	routerBound := globalDNS.routerBound
	routerListen := globalDNS.routerListen
	globalDNS.mu.Unlock()

	if srv != nil {
		st.ListenAddr = srv.listen
		st.TotalQueries, st.BlockedQueries = srv.stats()
	} else if routerBound {
		total, blocked, listen := routerDNSStats()
		if listen != "" {
			st.ListenAddr = listen
		} else {
			st.ListenAddr = routerListen
		}
		st.TotalQueries = total
		st.BlockedQueries = blocked
	}
	return st
}

// CleanupDNS 停掉本地广告过滤 DNS 并无损还原网卡原有 DNS 配置。
func CleanupDNS() {
	globalDNS.mu.Lock()
	srv := globalDNS.server
	hasSaved := globalDNS.hasSaved
	guid := globalDNS.ifaceGUID
	savedNS := globalDNS.savedNS
	wasRouter := globalDNS.routerBound
	globalDNS.enabled = false
	globalDNS.adBlock = false
	globalDNS.preset = DNSPresetSystem
	globalDNS.customDNS = ""
	globalDNS.upstream = ""
	globalDNS.routerBound = false
	globalDNS.routerListen = ""
	globalDNS.server = nil
	globalDNS.hasSaved = false
	globalDNS.savedNS = ""
	globalDNS.lastErr = ""
	globalDNS.mu.Unlock()

	if wasRouter {
		_, _ = applyRouterDNSConfig(nil, false)
	}
	if srv != nil {
		srv.close()
	}
	if hasSaved && IsAdmin() {
		_ = setInterfaceDNS(guid, savedNS)
	}
}
