//go:build windows

package hotspot

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type runtimeReconciler struct {
	mu          sync.Mutex
	lastRunning int // 0=未初始化, 1=已停止, 2=运行中
}

// shouldRun 判断只读轮询中是否需要触发一次状态同步（仅在首次或运行态跳变时返回 true）。
func (r *runtimeReconciler) shouldRun(running bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	want := 1
	if running {
		want = 2
	}
	if r.lastRunning == want {
		return false
	}
	prev := r.lastRunning
	r.lastRunning = want
	// 首次轮询即处于未运行状态时无需执行停止清理。
	if prev == 0 && !running {
		return false
	}
	return true
}

var hotspotReconciler runtimeReconciler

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
	if hotspotReconciler.shouldRun(running) {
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
