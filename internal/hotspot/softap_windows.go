//go:build windows

package hotspot

import (
	"fmt"
	"net"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wfdDiscoverabilityNormal = 1

	wfdStatusCreated = 0
	wfdStatusStarted = 1
	wfdStatusStopped = 2
	wfdStatusAborted = 3

	selfRouterMaxClients = 32
)

var (
	procRoActivateInstance = modCombase.NewProc("RoActivateInstance")

	// Windows SDK 10.0.26100.0 winrt/windows.devices.wifidirect.h
	iidWiFiDirectAdvertisementPublisher = windows.GUID{
		Data1: 0xB35A2D1A, Data2: 0x9B1F, Data3: 0x45D9,
		Data4: [8]byte{0x92, 0x5A, 0x69, 0x4D, 0x66, 0xDF, 0x68, 0xEF},
	}
	iidWiFiDirectAdvertisement = windows.GUID{
		Data1: 0xAB511A2D, Data2: 0x2A06, Data3: 0x49A1,
		Data4: [8]byte{0xA5, 0x84, 0x61, 0x43, 0x5C, 0x79, 0x05, 0xA6},
	}
	iidWiFiDirectLegacySettings = windows.GUID{
		Data1: 0xA64FDBBA, Data2: 0xF2FD, Data3: 0x4567,
		Data4: [8]byte{0xA9, 0x1B, 0xF5, 0xC2, 0xF5, 0x32, 0x10, 0x57},
	}
	// Windows SDK 10.0.26100.0 winrt/windows.security.credentials.h
	iidPasswordCredential = windows.GUID{
		Data1: 0x6AB18989, Data2: 0xC720, Data3: 0x41A7,
		Data4: [8]byte{0xA6, 0xC1, 0xFE, 0xAD, 0xB3, 0x63, 0x29, 0xA0},
	}
)

func roActivateInstance(className string, iid *windows.GUID) (*comObj, error) {
	hs, err := newHString(className)
	if err != nil {
		return nil, err
	}
	defer hs.delete()

	var insp *comObj
	hr, _, _ := procRoActivateInstance.Call(
		uintptr(hs),
		uintptr(unsafe.Pointer(&insp)),
	)
	if err := hresultErr("RoActivateInstance("+className+")", hr); err != nil {
		return nil, err
	}
	if insp == nil {
		return nil, fmt.Errorf("RoActivateInstance(%s) 返回空对象", className)
	}
	defer insp.release()
	return insp.queryInterface(iid)
}

type selfSoftAPState struct {
	mu          sync.Mutex
	running     bool
	ssid        string
	passphrase  string
	ifIndex     uint32
	adapterGUID string
	gatewayIP   string
	subnet      string
	natMode     string
	stopCh      chan struct{}
	doneCh      chan struct{}
	lastErr     string

	savedSSID string
	savedPass string
}

var globalSelfAP = &selfSoftAPState{}

func (s *selfSoftAPState) snapshot() (running bool, ssid, pass string, ifIdx uint32, gw, subnet, natMode, lastErr string) {
	s.mu.Lock()
	running = s.running
	ssid = s.ssid
	pass = s.passphrase
	ifIdx = s.ifIndex
	gw = s.gatewayIP
	subnet = s.subnet
	natMode = s.natMode
	lastErr = s.lastErr
	s.mu.Unlock()
	return
}

func (s *selfSoftAPState) savedCreds() (ssid, pass string) {
	s.mu.Lock()
	ssid = s.savedSSID
	pass = s.savedPass
	s.mu.Unlock()
	return
}

func (s *selfSoftAPState) rememberCreds(ssid, pass string) {
	s.mu.Lock()
	if ssid != "" {
		s.savedSSID = ssid
	}
	if pass != "" {
		s.savedPass = pass
	}
	s.mu.Unlock()
}

// resolveSelfAPCredentials 解析自研热点启动使用的 SSID 与密码：
// 优先采用本次用户输入，其次沿用本会话上次配置与 DPAPI 持久化配置，再读取系统热点配置，最后生成随机强凭证。
func resolveSelfAPCredentials(cfg Config) (ssid, pass string) {
	ssid = strings.TrimSpace(cfg.SSID)
	pass = cfg.Password
	if ssid != "" && pass != "" {
		globalSelfAP.rememberCreds(ssid, pass)
		return ssid, pass
	}

	sSSID, sPass := globalSelfAP.savedCreds()
	if ssid == "" {
		ssid = sSSID
	}
	if pass == "" {
		pass = sPass
	}

	if ssid == "" || pass == "" {
		persisted := loadPersistedConfig()
		if ssid == "" {
			ssid = persisted.SSID
		}
		if pass == "" {
			pass = persisted.Password
		}
	}

	if ssid == "" || pass == "" {
		if sysSSID, sysPass := readSystemSavedAPCreds(); sysSSID != "" || sysPass != "" {
			if ssid == "" {
				ssid = sysSSID
			}
			if pass == "" {
				pass = sysPass
			}
		}
	}

	if ssid == "" {
		ssid = GenerateRandomSSID()
	}
	if len(pass) < 8 {
		pass = GenerateStrongPassword(20)
	}
	globalSelfAP.rememberCreds(ssid, pass)
	return ssid, pass
}

func readSystemSavedAPCreds() (ssid, pass string) {
	_, _ = withWinRT(func() (Status, error) {
		mgr, _, _, unsupported, err := openTetheringManager("")
		if err != nil || unsupported != "" || mgr == nil {
			return Status{}, nil
		}
		defer mgr.release()
		var apCfg *comObj
		if hr, _, _ := syscallN(mgr.vtbl[9], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&apCfg))); int32(hr) >= 0 && apCfg != nil {
			defer apCfg.release()
			var ssidHS, passHS hstring
			if hrS, _, _ := syscallN(apCfg.vtbl[6], uintptr(unsafe.Pointer(apCfg)), uintptr(unsafe.Pointer(&ssidHS))); int32(hrS) >= 0 {
				ssid = strings.TrimSpace(ssidHS.goString())
				ssidHS.delete()
			}
			if hrP, _, _ := syscallN(apCfg.vtbl[8], uintptr(unsafe.Pointer(apCfg)), uintptr(unsafe.Pointer(&passHS))); int32(hrP) >= 0 {
				pass = passHS.goString()
				passHS.delete()
			}
		}
		return Status{}, nil
	})
	return ssid, pass
}

// stopSystemTetheringIfRunning 在启动自研 Wi-Fi Direct SoftAP 前关闭可能占用的 Windows 自带移动热点，
// 避免系统移动热点抢占无线网卡导致 WiFiDirectAdvertisementPublisher 被 Aborted。
func stopSystemTetheringIfRunning() {
	_, _ = withWinRT(func() (Status, error) {
		mgr, _, _, unsupported, err := openTetheringManager("")
		if err != nil || unsupported != "" || mgr == nil {
			return Status{}, nil
		}
		defer mgr.release()
		var opState uint32
		if hr, _, _ := syscallN(mgr.vtbl[8], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&opState))); int32(hr) >= 0 && opState == tetheringStateOn {
			_, _ = runTetheringOp(mgr, 12, "关闭系统冲突热点")
			waitOperationalState(mgr, tetheringStateOff)
			time.Sleep(500 * time.Millisecond)
		}
		return Status{}, nil
	})
}

// startSelfSoftAP 启动参考 Connectify Hotspot 23 架构的自研虚拟路由热点：
//  1. 脱离 Windows 移动热点 / icssvc / SharedAccess 限制，直接通过 WinRT WiFiDirectAdvertisementPublisher 创建标准 WPA2-PSK SoftAP；
//  2. 自动给虚拟网卡配置独立私网网关 IP（默认 192.168.173.1/24）；
//  3. 开启双侧 IPv4 转发 + 原生内核 WinNAT (winnat.sys)，彻底根治「手机显示已连接但没有网络」；
//  4. 启动自研 DHCP 服务器与多上游容灾 DNS / 去广告服务器。
func startSelfSoftAP(cfg Config) error {
	if !IsAdmin() {
		return ErrAdminRequired
	}
	if running, _, _, _, _, _, _, _ := globalSelfAP.snapshot(); running {
		return nil
	}

	ssid, pass := resolveSelfAPCredentials(cfg)

	// 先确保本机 Wi-Fi 无线电开启，并释放可能冲突的 Windows 自带移动热点。
	_, _ = withWinRT(func() (Status, error) {
		ensureWiFiRadioOn()
		return Status{}, nil
	})
	stopSystemTetheringIfRunning()

	// 记录启动前已有且处于 Up 状态的 Wi-Fi Direct 虚拟网卡，启动后优先识别新激活的接口。
	beforeUp := snapshotWiFiDirectAdapters()

	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	startedCh := make(chan error, 1)

	go runWiFiDirectPublisherLoop(ssid, pass, stopCh, doneCh, startedCh)

	if err := <-startedCh; err != nil {
		close(stopCh)
		<-doneCh
		return err
	}

	// 等待 Microsoft Wi-Fi Direct Virtual Adapter 上线。
	meta, err := waitWiFiDirectAdapterUp(beforeUp, 10*time.Second)
	if err != nil {
		close(stopCh)
		<-doneCh
		return err
	}

	// 挑选与系统已有 WinNAT 兼容（或默认 192.168.173.1/24）的独立私网网关地址。
	// 绑定前先隔离冲突的 Windows SharedAccess (ICS) 服务与残留 192.168.137.1 地址，
	// 彻底消除双 DHCP 抢答与 ipnat.sys / winnat.sys 双内核 NAT 打架导致的限速与断流。
	gwIP, prefixLen, _ := pickCompatibleGateway()
	isolateConflictingICS(meta.ifIndex, gwIP)
	if err := setInterfaceStaticIPv4(meta.ifIndex, gwIP, prefixLen); err != nil {
		close(stopCh)
		<-doneCh
		return err
	}
	waitStaticGatewayBindable(meta.ifIndex, gwIP, 8*time.Second)
	removeConflictingAdapterIPs(meta.ifIndex, gwIP)

	// 启动双侧转发 + WinNAT 内核级 NAT 引擎（零依赖 SharedAccess ICS）。
	natMode, natErr := ensureSelfRouterNAT(meta.ifIndex, gwIP)
	subnet := subnetFromGateway(gwIP)

	// 启动自研 DHCP + 多上游 DNS/去广告服务（强制接管模式，不等待坏掉的 SharedAccess）。
	if err := startRouterServices(meta.ifIndex, gwIP, true); err != nil {
		CleanupSelfRouterNAT()
		close(stopCh)
		<-doneCh
		return fmt.Errorf("启动自研 DHCP/DNS 路由服务失败: %w", err)
	}

	// 启动无线低延迟/高吞吐运行时调优（抑制驱动省电与后台切信道扫描，零网卡闪断）。
	optimizeWLANForHotspot()

	// 启动自研路由 v2 自愈守护协程与主机安全防护（HostShield / GuestIsolation）。
	startRouterWatchdog(meta.ifIndex, gwIP)

	var warnMsg string
	if natErr != nil {
		warnMsg = "自研热点已广播，但内核 NAT 初始化失败：" + natErr.Error()
	}

	globalSelfAP.mu.Lock()
	globalSelfAP.running = true
	globalSelfAP.ssid = ssid
	globalSelfAP.passphrase = pass
	globalSelfAP.ifIndex = meta.ifIndex
	globalSelfAP.adapterGUID = meta.guid
	globalSelfAP.gatewayIP = gwIP
	globalSelfAP.subnet = subnet
	globalSelfAP.natMode = natMode
	globalSelfAP.stopCh = stopCh
	globalSelfAP.doneCh = doneCh
	globalSelfAP.lastErr = warnMsg
	globalSelfAP.mu.Unlock()

	return nil
}

// stopSelfSoftAP 干净停止自研 SoftAP、DHCP/DNS 路由、WinNAT 规则与虚拟网卡静态 IP。
func stopSelfSoftAP() {
	globalSelfAP.mu.Lock()
	stopCh := globalSelfAP.stopCh
	doneCh := globalSelfAP.doneCh
	globalSelfAP.running = false
	globalSelfAP.ifIndex = 0
	globalSelfAP.adapterGUID = ""
	globalSelfAP.gatewayIP = ""
	globalSelfAP.subnet = ""
	globalSelfAP.natMode = "none"
	globalSelfAP.stopCh = nil
	globalSelfAP.doneCh = nil
	globalSelfAP.lastErr = ""
	globalSelfAP.mu.Unlock()

	restoreWLANAfterHotspot()
	stopRouterWatchdog()
	CleanupFallbackDHCP()
	CleanupSelfRouterNAT()

	if stopCh != nil {
		close(stopCh)
	}
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-time.After(4 * time.Second):
		}
	}
}

func runWiFiDirectPublisherLoop(ssid, pass string, stopCh <-chan struct{}, doneCh chan<- struct{}, startedCh chan<- error) {
	defer close(doneCh)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procRoInitialize.Call(roInitMultithreaded)
	if uint32(hr) != rpcEChangedMode {
		if err := hresultErr("RoInitialize", hr); err != nil {
			startedCh <- err
			return
		}
		defer procRoUninitialize.Call()
	}

	pub, err := roActivateInstance("Windows.Devices.WiFiDirect.WiFiDirectAdvertisementPublisher", &iidWiFiDirectAdvertisementPublisher)
	if err != nil {
		startedCh <- fmt.Errorf("创建 Wi-Fi Direct 广播器失败: %w", err)
		return
	}
	defer pub.release()

	var adv *comObj
	// IWiFiDirectAdvertisementPublisher::get_Advertisement = slot 6
	hr, _, _ = syscallN(pub.vtbl[6], uintptr(unsafe.Pointer(pub)), uintptr(unsafe.Pointer(&adv)))
	if err := hresultErr("get_Advertisement", hr); err != nil || adv == nil {
		startedCh <- fmt.Errorf("获取 Wi-Fi Direct 广播配置失败: %v", err)
		return
	}
	defer adv.release()

	// IWiFiDirectAdvertisement::put_IsAutonomousGroupOwnerEnabled = slot 11
	hr, _, _ = syscallN(adv.vtbl[11], uintptr(unsafe.Pointer(adv)), 1)
	if err := hresultErr("put_IsAutonomousGroupOwnerEnabled", hr); err != nil {
		startedCh <- err
		return
	}
	// IWiFiDirectAdvertisement::put_ListenStateDiscoverability = slot 9
	_, _, _ = syscallN(adv.vtbl[9], uintptr(unsafe.Pointer(adv)), wfdDiscoverabilityNormal)

	var legacy *comObj
	// IWiFiDirectAdvertisement::get_LegacySettings = slot 12
	hr, _, _ = syscallN(adv.vtbl[12], uintptr(unsafe.Pointer(adv)), uintptr(unsafe.Pointer(&legacy)))
	if err := hresultErr("get_LegacySettings", hr); err != nil || legacy == nil {
		startedCh <- fmt.Errorf("获取传统 AP 兼容配置失败: %v", err)
		return
	}
	defer legacy.release()

	// IWiFiDirectLegacySettings::put_IsEnabled = slot 7
	hr, _, _ = syscallN(legacy.vtbl[7], uintptr(unsafe.Pointer(legacy)), 1)
	if err := hresultErr("LegacySettings.put_IsEnabled", hr); err != nil {
		startedCh <- err
		return
	}

	ssidHS, err := newHString(ssid)
	if err != nil {
		startedCh <- err
		return
	}
	// IWiFiDirectLegacySettings::put_Ssid = slot 9
	hr, _, _ = syscallN(legacy.vtbl[9], uintptr(unsafe.Pointer(legacy)), uintptr(ssidHS))
	ssidHS.delete()
	if err := hresultErr("LegacySettings.put_Ssid", hr); err != nil {
		startedCh <- err
		return
	}

	cred, err := roActivateInstance("Windows.Security.Credentials.PasswordCredential", &iidPasswordCredential)
	if err != nil {
		startedCh <- fmt.Errorf("创建无线密码凭证对象失败: %w", err)
		return
	}
	passHS, err := newHString(pass)
	if err != nil {
		cred.release()
		startedCh <- err
		return
	}
	// IPasswordCredential::put_Password = slot 11
	hr, _, _ = syscallN(cred.vtbl[11], uintptr(unsafe.Pointer(cred)), uintptr(passHS))
	passHS.delete()
	if err != nil || int32(hr) < 0 {
		cred.release()
		startedCh <- hresultErr("PasswordCredential.put_Password", hr)
		return
	}
	// IWiFiDirectLegacySettings::put_Passphrase = slot 11
	hr, _, _ = syscallN(legacy.vtbl[11], uintptr(unsafe.Pointer(legacy)), uintptr(unsafe.Pointer(cred)))
	cred.release()
	if err := hresultErr("LegacySettings.put_Passphrase", hr); err != nil {
		startedCh <- err
		return
	}

	// IWiFiDirectAdvertisementPublisher::Start = slot 10
	hr, _, _ = syscallN(pub.vtbl[10], uintptr(unsafe.Pointer(pub)))
	if err := hresultErr("WiFiDirectAdvertisementPublisher.Start", hr); err != nil {
		startedCh <- err
		return
	}

	// 等待广播器进入 Started(1) 状态。
	deadline := time.Now().Add(8 * time.Second)
	var status uint32
	for time.Now().Before(deadline) {
		// IWiFiDirectAdvertisementPublisher::get_Status = slot 7
		if hrS, _, _ := syscallN(pub.vtbl[7], uintptr(unsafe.Pointer(pub)), uintptr(unsafe.Pointer(&status))); int32(hrS) >= 0 {
			if status == wfdStatusStarted {
				break
			}
			if status == wfdStatusAborted {
				_, _, _ = syscallN(pub.vtbl[11], uintptr(unsafe.Pointer(pub)))
				startedCh <- fmt.Errorf("无线网卡拒绝启动 Wi-Fi Direct SoftAP（可能 Wi-Fi 开关未打开或驱动不支持）")
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if status != wfdStatusStarted {
		_, _, _ = syscallN(pub.vtbl[11], uintptr(unsafe.Pointer(pub)))
		startedCh <- fmt.Errorf("等待 Wi-Fi Direct SoftAP 启动超时（状态=%d）", status)
		return
	}

	startedCh <- nil

	// 维持 WinRT Publisher 存活，同时监测意外中断（如休眠唤醒或驱动抖动）并执行有界自动恢复。
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	recoverAttempts := 0
	for {
		select {
		case <-stopCh:
			// IWiFiDirectAdvertisementPublisher::Stop = slot 11
			_, _, _ = syscallN(pub.vtbl[11], uintptr(unsafe.Pointer(pub)))
			return
		case <-ticker.C:
			var cur uint32
			if hrS, _, _ := syscallN(pub.vtbl[7], uintptr(unsafe.Pointer(pub)), uintptr(unsafe.Pointer(&cur))); int32(hrS) >= 0 {
				if cur == wfdStatusStopped || cur == wfdStatusAborted {
					if recoverAttempts < 3 {
						recoverAttempts++
						setRouterHealth("healing", fmt.Sprintf("检测到无线广播意外中断，正在自动恢复（第 %d/3 次）", recoverAttempts))
						time.Sleep(time.Duration(recoverAttempts) * 1200 * time.Millisecond)
						if hrR, _, _ := syscallN(pub.vtbl[10], uintptr(unsafe.Pointer(pub))); int32(hrR) >= 0 {
							waitEnd := time.Now().Add(4 * time.Second)
							recovered := false
							for time.Now().Before(waitEnd) {
								var st uint32
								if hrC, _, _ := syscallN(pub.vtbl[7], uintptr(unsafe.Pointer(pub)), uintptr(unsafe.Pointer(&st))); int32(hrC) >= 0 && st == wfdStatusStarted {
									recovered = true
									break
								}
								time.Sleep(150 * time.Millisecond)
							}
							if recovered {
								noteRouterHeal("无线广播从瞬时中断中自动恢复")
								continue
							}
						}
					}
					globalSelfAP.mu.Lock()
					if globalSelfAP.running {
						globalSelfAP.running = false
						globalSelfAP.lastErr = "无线热点被系统中断（可能 Wi-Fi 无线电已关闭）"
					}
					globalSelfAP.mu.Unlock()
					restoreWLANAfterHotspot()
					stopRouterWatchdog()
					CleanupFallbackDHCP()
					CleanupSelfRouterNAT()
					return
				}
				recoverAttempts = 0
			}
		}
	}
}

func isWiFiDirectVirtualAdapter(a adapterMeta) bool {
	desc := strings.ToLower(a.description)
	return strings.Contains(desc, "wi-fi direct virtual adapter") || strings.Contains(desc, "microsoft hosted network virtual adapter")
}

func snapshotWiFiDirectAdapters() map[uint32]bool {
	res := make(map[uint32]bool)
	for _, a := range listWindowsAdapters() {
		if a.operUp && isWiFiDirectVirtualAdapter(a) {
			res[a.ifIndex] = true
		}
	}
	return res
}

func waitWiFiDirectAdapterUp(beforeUp map[uint32]bool, timeout time.Duration) (adapterMeta, error) {
	deadline := time.Now().Add(timeout)
	var fallback adapterMeta
	for time.Now().Before(deadline) {
		adapters := listWindowsAdapters()
		for _, a := range adapters {
			if !a.operUp || !isWiFiDirectVirtualAdapter(a) {
				continue
			}
			// 优先选择本次启动后新变为 Up 的虚拟网卡。
			if !beforeUp[a.ifIndex] {
				return a, nil
			}
			fallback = a
		}
		// 若已有 Up 状态的虚拟网卡（例如复用了 #2），等待短窗口确认没有新建其他虚拟网卡后即可采用。
		if fallback.ifIndex != 0 && time.Until(deadline) < timeout-1200*time.Millisecond {
			return fallback, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	if fallback.ifIndex != 0 {
		return fallback, nil
	}
	return adapterMeta{}, fmt.Errorf("未检测到已激活的 Microsoft Wi-Fi Direct Virtual Adapter")
}

func waitStaticGatewayBindable(ifIndex uint32, gwIP string, timeout time.Duration) {
	gw := net.ParseIP(gwIP).To4()
	if gw == nil {
		return
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, a := range listWindowsAdapters() {
			if a.ifIndex == ifIndex && a.ipv4Pref[gwIP] {
				if c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: gw, Port: 0}); err == nil {
					_ = c.Close()
					return
				}
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// collectUnrestrictedShareProfiles 枚举本机所有活跃 IPv4 网络连接（以太网、Wi-Fi、VPN、Tailscale、Clash TUN 等），
// 在自研虚拟路由引擎下全部允许共享，彻底打破 Windows 移动热点的 Sharable 与联网检测限制。
func collectUnrestrictedShareProfiles(winrtProfiles []ShareProfile) []ShareProfile {
	adapters := listWindowsAdapters()
	byGUID := make(map[string]ShareProfile, len(winrtProfiles))
	var order []string

	for _, p := range winrtProfiles {
		p.Sharable = true // 自研路由引擎不受 Windows 移动热点 Sharable 限制
		byGUID[p.ID] = p
		order = append(order, p.ID)
	}

	_, _, _, selfIfIdx, selfGW, _, _, _ := globalSelfAP.snapshot()

	for _, a := range adapters {
		if !a.operUp || a.ifIndex == 0 || a.ifIndex == selfIfIdx || isWiFiDirectVirtualAdapter(a) {
			continue
		}
		// 跳过回环与仅链路本地（169.254.x.x）网卡。
		hasIP := false
		for _, ipStr := range a.ipv4s {
			ip := net.ParseIP(ipStr).To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			if ipStr == selfGW || strings.HasPrefix(ipStr, "192.168.137.") {
				continue
			}
			hasIP = true
			break
		}
		if !hasIP {
			continue
		}
		if _, exists := byGUID[a.guid]; exists {
			continue
		}
		name := a.friendlyName
		if name == "" {
			name = a.description
		}
		pType := ianaTypeName(0, a.friendlyName, a.description)
		if pType == "other" {
			low := strings.ToLower(a.friendlyName + " " + a.description)
			switch {
			case strings.Contains(low, "wi-fi") || strings.Contains(low, "wlan") || strings.Contains(low, "wireless"):
				pType = "wifi"
			case strings.Contains(low, "ethernet") || strings.Contains(low, "以太网") || strings.Contains(low, "gbe") || strings.Contains(low, "lan"):
				pType = "ethernet"
			}
		}
		byGUID[a.guid] = ShareProfile{
			ID:          a.guid,
			Name:        name,
			AdapterName: a.friendlyName,
			Type:        pType,
			Connected:   true,
			Default:     false,
			Sharable:    true,
		}
		order = append(order, a.guid)
	}

	out := make([]ShareProfile, 0, len(order))
	for _, id := range order {
		out = append(out, byGUID[id])
	}
	return out
}

// readSelfRouterClients 通过自研 DHCP 租约表与热点网卡专用 ARP 表发现所有已连接设备（无 8 设备上限）。
func readSelfRouterClients(ifIndex uint32, gatewayIP string) []Client {
	arp := readARPTableForIfIndex(ifIndex)
	leases := fallbackDHCPLeases()
	seenMAC := make(map[string]bool)
	clients := make([]Client, 0, len(leases)+len(arp))

	for mac, l := range leases {
		if l.IP == nil {
			continue
		}
		ipStr := l.IP.String()
		// 仅展示活跃租约（ARP 可见或最近 5 分钟内刚续约/获取）。
		if arp[mac] == "" && time.Until(l.Expiry) < (dhcpDefaultLeaseSecs*time.Second-5*time.Minute) {
			continue
		}
		seenMAC[mac] = true
		clients = append(clients, Client{
			MAC:      mac,
			IP:       ipStr,
			HostName: l.HostName,
			Vendor:   LookupVendor(mac),
			Blocked:  isClientBlocked(mac, ipStr),
		})
	}
	// 补充静态配置 IP 但未走 DHCP 的客户端。
	for mac, ipStr := range arp {
		if seenMAC[mac] || ipStr == "" || ipStr == gatewayIP {
			continue
		}
		seenMAC[mac] = true
		clients = append(clients, Client{
			MAC:      mac,
			IP:       ipStr,
			HostName: "",
			Vendor:   LookupVendor(mac),
			Blocked:  isClientBlocked(mac, ipStr),
		})
	}
	return clients
}
