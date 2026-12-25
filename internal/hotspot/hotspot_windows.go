//go:build windows

package hotspot

import (
	"fmt"
	"net"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	tetheringStateOn  = 1
	tetheringStateOff = 2
	stateSettleLimit  = 5 * time.Second
	statePollInterval = 100 * time.Millisecond
)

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
