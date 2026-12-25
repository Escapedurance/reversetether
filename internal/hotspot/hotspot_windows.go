//go:build windows

package hotspot

import (
	"fmt"
	"net"
	"strings"
	"time"
	"unsafe"
)

const (
	tetheringStateOn  = 1
	tetheringStateOff = 2
	stateSettleLimit  = 5 * time.Second
	statePollInterval = 100 * time.Millisecond
)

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
