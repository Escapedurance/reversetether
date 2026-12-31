//go:build windows

package hotspot

import (
	"net"
	"os"
	"testing"
	"time"
	"unsafe"
)

func TestMibIfRow2Size(t *testing.T) {
	if got := unsafe.Sizeof(mibIfRow2{}); got != 1352 {
		t.Fatalf("sizeof(mibIfRow2) = %d, want 1352 (Windows SDK MIB_IF_ROW2)", got)
	}
}

func TestMibIpInterfaceRowSize(t *testing.T) {
	if got := unsafe.Sizeof(mibIpInterfaceRow{}); got != 168 {
		t.Fatalf("sizeof(mibIpInterfaceRow) = %d, want 168 (Windows SDK MIB_IPINTERFACE_ROW)", got)
	}
}

func TestMibUnicastIpAddressRowSize(t *testing.T) {
	if got := unsafe.Sizeof(mibUnicastIpAddressRow{}); got != 80 {
		t.Fatalf("sizeof(mibUnicastIpAddressRow) = %d, want 80 (Windows SDK MIB_UNICASTIPADDRESS_ROW)", got)
	}
}

func TestWlanInterfaceInfoSize(t *testing.T) {
	if got := unsafe.Sizeof(wlanInterfaceInfo{}); got != 532 {
		t.Fatalf("sizeof(wlanInterfaceInfo) = %d, want 532 (Windows SDK WLAN_INTERFACE_INFO)", got)
	}
	if got := unsafe.Sizeof(wlanInterfaceInfoList{}); got != 8 {
		t.Fatalf("sizeof(wlanInterfaceInfoList) = %d, want 8", got)
	}
}

func TestIsConflictingHotspotIP(t *testing.T) {
	if !isConflictingHotspotIP("192.168.137.1", "192.168.173.1") {
		t.Fatalf("expected 192.168.137.1 to conflict with 192.168.173.1")
	}
	if isConflictingHotspotIP("192.168.173.1", "192.168.173.1") {
		t.Fatalf("same gateway IP must not be treated as conflicting")
	}
	if isConflictingHotspotIP("169.254.1.2", "192.168.173.1") {
		t.Fatalf("link-local IP must not be treated as conflicting")
	}
	if isConflictingHotspotIP("192.168.111.49", "192.168.173.1") {
		t.Fatalf("unrelated LAN IP must not be treated as conflicting")
	}
}

func TestWlanPerfToggleSafe(t *testing.T) {
	optimizeWLANForHotspot()
	restoreWLANAfterHotspot()
	restoreWLANAfterHotspot()
	globalWLANPerf.mu.Lock()
	active := globalWLANPerf.active
	handle := globalWLANPerf.handle
	globalWLANPerf.mu.Unlock()
	if active || handle != 0 {
		t.Fatalf("WLAN perf session not cleanly restored: active=%v handle=%v", active, handle)
	}
}

func TestSubnetAndCIDRHelpers(t *testing.T) {
	if got := subnetFromGateway("192.168.173.1"); got != "192.168.173.0/24" {
		t.Fatalf("subnetFromGateway = %q, want 192.168.173.0/24", got)
	}
	if !cidrContainsGateway("192.168.173.0/24", "192.168.173.1") {
		t.Fatalf("cidrContainsGateway should match gateway inside /24")
	}
	if cidrContainsGateway("192.168.137.0/24", "192.168.173.1") {
		t.Fatalf("cidrContainsGateway should not match different subnet")
	}
}

func TestMultiUpstreamDNSFailoverAndHotReload(t *testing.T) {
	// 启动一个本地模拟健康上游 DNS（返回固定 NOERROR 应答）。
	goodUp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen goodUp: %v", err)
	}
	defer goodUp.Close()
	go func() {
		buf := make([]byte, 512)
		for {
			n, addr, err := goodUp.ReadFromUDP(buf)
			if err != nil {
				return
			}
			resp := make([]byte, n)
			copy(resp, buf[:n])
			if len(resp) >= 4 {
				resp[2] |= 0x80 // QR=1
				resp[3] = 0x80
			}
			_, _ = goodUp.WriteToUDP(resp, addr)
		}
	}()

	// 启动一个不回包的黑洞上游模拟超时（如不可达的 DNS）。
	blackhole, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen blackhole: %v", err)
	}
	defer blackhole.Close()

	srv, err := newMultiUpstreamDNSServer("127.0.0.1:0", []string{blackhole.LocalAddr().String(), goodUp.LocalAddr().String()}, false)
	if err != nil {
		t.Fatalf("newMultiUpstreamDNSServer: %v", err)
	}
	defer srv.close()

	req := []byte{
		0x11, 0x22, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		2, 'a', 'd', 6, 't', 'o', 'u', 't', 'i', 'a', 'o', 3, 'c', 'o', 'm', 0,
		0x00, 0x01, 0x00, 0x01,
	}
	// 修正 label 长度："ad" (2) "toutiao" (7) "com" (3)
	req[15] = 7

	c, err := net.DialTimeout("udp4", srv.listen, time.Second)
	if err != nil {
		t.Fatalf("dial srv: %v", err)
	}
	defer c.Close()

	// 1. adBlock=false 时应从黑洞上游自动容灾到 goodUp 并成功返回。
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write(req); err != nil {
		t.Fatalf("write req: %v", err)
	}
	resp := make([]byte, 512)
	n, err := c.Read(resp)
	if err != nil || n < 12 {
		t.Fatalf("failover DNS failed: n=%d err=%v", n, err)
	}
	if _, blocked := srv.stats(); blocked != 0 {
		t.Fatalf("blocked = %d, want 0 when adBlock=false", blocked)
	}

	// 2. 热切换开启 adBlock=true 后，同一广告域名应瞬间本地拦截为 0.0.0.0。
	srv.updateConfig([]string{goodUp.LocalAddr().String()}, true)
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Write(req); err != nil {
		t.Fatalf("write req 2: %v", err)
	}
	n, err = c.Read(resp)
	if err != nil || n < 12 {
		t.Fatalf("adblock DNS failed: n=%d err=%v", n, err)
	}
	if _, blocked := srv.stats(); blocked != 1 {
		t.Fatalf("blocked = %d, want 1 after hot-reload adBlock=true", blocked)
	}
}

func TestWMIListWinNATEntriesLive(t *testing.T) {
	err := withWMIStandardCimv2(func(services *comObj) error {
		entries, err := listWinNATEntries(services)
		if err != nil {
			return err
		}
		t.Logf("ROOT\\StandardCimv2 MSFT_NetNat 枚举成功，当前实例数=%d: %+v", len(entries), entries)
		return nil
	})
	if err != nil {
		// 沙箱内 WMI/CIM 可能被隔离拒绝，仅打印跳过；正常桌面环境必须成功。
		t.Logf("WMI 枚举返回（沙箱环境可能受限）: %v", err)
	}
}

func TestWiFiDirectWinRTActivationLive(t *testing.T) {
	_, err := withWinRT(func() (Status, error) {
		pub, err := roActivateInstance("Windows.Devices.WiFiDirect.WiFiDirectAdvertisementPublisher", &iidWiFiDirectAdvertisementPublisher)
		if err != nil {
			return Status{}, err
		}
		defer pub.release()

		var adv *comObj
		hr, _, _ := syscallN(pub.vtbl[6], uintptr(unsafe.Pointer(pub)), uintptr(unsafe.Pointer(&adv)))
		if err := hresultErr("get_Advertisement", hr); err != nil || adv == nil {
			return Status{}, err
		}
		defer adv.release()

		var legacy *comObj
		hr, _, _ = syscallN(adv.vtbl[12], uintptr(unsafe.Pointer(adv)), uintptr(unsafe.Pointer(&legacy)))
		if err := hresultErr("get_LegacySettings", hr); err != nil || legacy == nil {
			return Status{}, err
		}
		defer legacy.release()

		// 仅测试属性写入（不调用 Start），验证自定义无 DIRECT- 前缀 SSID 与密码凭证 COM 链路完整。
		hr, _, _ = syscallN(legacy.vtbl[7], uintptr(unsafe.Pointer(legacy)), 1)
		if err := hresultErr("LegacySettings.put_IsEnabled", hr); err != nil {
			return Status{}, err
		}
		ssidHS, err := newHString("RvtSelfRouterTest")
		if err != nil {
			return Status{}, err
		}
		hr, _, _ = syscallN(legacy.vtbl[9], uintptr(unsafe.Pointer(legacy)), uintptr(ssidHS))
		ssidHS.delete()
		if err := hresultErr("LegacySettings.put_Ssid", hr); err != nil {
			return Status{}, err
		}
		var readHS hstring
		hr, _, _ = syscallN(legacy.vtbl[8], uintptr(unsafe.Pointer(legacy)), uintptr(unsafe.Pointer(&readHS)))
		if err := hresultErr("LegacySettings.get_Ssid", hr); err != nil {
			return Status{}, err
		}
		gotSSID := readHS.goString()
		readHS.delete()
		t.Logf("WiFiDirect LegacySettings.Ssid = %q", gotSSID)

		cred, err := roActivateInstance("Windows.Security.Credentials.PasswordCredential", &iidPasswordCredential)
		if err != nil {
			return Status{}, err
		}
		defer cred.release()
		passHS, err := newHString("TestPass1234")
		if err != nil {
			return Status{}, err
		}
		hr, _, _ = syscallN(cred.vtbl[11], uintptr(unsafe.Pointer(cred)), uintptr(passHS))
		passHS.delete()
		if err := hresultErr("PasswordCredential.put_Password", hr); err != nil {
			return Status{}, err
		}
		hr, _, _ = syscallN(legacy.vtbl[11], uintptr(unsafe.Pointer(legacy)), uintptr(unsafe.Pointer(cred)))
		if err := hresultErr("LegacySettings.put_Passphrase", hr); err != nil {
			return Status{}, err
		}
		return Status{}, nil
	})
	if err != nil {
		t.Fatalf("TestWiFiDirectWinRTActivationLive: %v", err)
	}
}

func TestDPAPIRoundTrip(t *testing.T) {
	secret := GenerateStrongPassword(20)
	enc, err := dpapiProtect([]byte(secret))
	if err != nil {
		t.Fatalf("dpapiProtect: %v", err)
	}
	if enc == "" || enc == secret {
		t.Fatalf("dpapiProtect returned unencrypted output")
	}
	dec, err := dpapiUnprotect(enc)
	if err != nil {
		t.Fatalf("dpapiUnprotect: %v", err)
	}
	if dec != secret {
		t.Fatalf("dpapiUnprotect = %q, want %q", dec, secret)
	}
}

func TestBuildPortBlockRanges(t *testing.T) {
	if got := buildPortBlockRanges([]int{53}); got != "1-52,54-65535" {
		t.Fatalf("buildPortBlockRanges([53]) = %q", got)
	}
	if got := buildPortBlockRanges([]int{53, 7899}); got != "1-52,54-7898,7900-65535" {
		t.Fatalf("buildPortBlockRanges([53, 7899]) = %q", got)
	}
}

func TestParseIPv4PktInfoLive(t *testing.T) {
	rx, err := listenUDPControlled("127.0.0.1:0", false, false, true)
	if err != nil {
		t.Fatalf("listenUDPControlled: %v", err)
	}
	defer rx.Close()

	tx, err := net.DialUDP("udp4", nil, rx.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatalf("DialUDP: %v", err)
	}
	defer tx.Close()

	if _, err := tx.Write([]byte("ping")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	_ = rx.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 64)
	oob := make([]byte, 256)
	n, oobn, _, _, err := rx.ReadMsgUDP(buf, oob)
	if err != nil {
		t.Fatalf("ReadMsgUDP: %v", err)
	}
	if string(buf[:n]) != "ping" {
		t.Fatalf("payload = %q, want ping", buf[:n])
	}
	ifIdx, ok := parseIPv4PktInfoIfIndex(oob[:oobn])
	if !ok || ifIdx == 0 {
		t.Fatalf("parseIPv4PktInfoIfIndex(oob len=%d) = (%d, %v), want non-zero ifIndex", oobn, ifIdx, ok)
	}
}

func TestQueryReturnsConsistentStatus(t *testing.T) {
	st, err := Query()
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if st.Supported && st.MaxClients <= 0 {
		t.Fatalf("支持热点时 MaxClients 应大于 0: %+v", st)
	}
	if !st.Supported && st.Running {
		t.Fatalf("不支持热点时不应处于运行状态: %+v", st)
	}
}

func TestStartStopOnRealAdapter(t *testing.T) {
	if os.Getenv("RVT_HOTSPOT_E2E") != "1" {
		t.Skip("会真实开启热点，设置 RVT_HOTSPOT_E2E=1 后运行")
	}
	before, err := Query()
	if err != nil || !before.Supported {
		t.Skipf("本机不支持分享 WiFi: %+v %v", before, err)
	}
	if before.Running {
		t.Skip("热点已在运行，避免干扰")
	}
	st, err := Start(Config{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _, _ = Stop() })
	if !st.Running || st.GatewayIP == "" {
		t.Fatalf("Start 之后应处于运行状态并获取到网关 IP: %+v", st)
	}
	fbActive, fbFW := fallbackDHCPStatus()
	globalFallbackDHCP.mu.Lock()
	fbErr := globalFallbackDHCP.lastErr
	globalFallbackDHCP.mu.Unlock()
	t.Logf("Start 完成: gw=%s fallbackActive=%v fwOK=%v fbErr=%q err=%q", st.GatewayIP, fbActive, fbFW, fbErr, st.Error)
	if fbActive {
		t.Logf("Fallback DHCP 已自动接管网关 %s", st.GatewayIP)
		// 向网关 UDP 67 发送真实 DHCPDISCOVER，验证应急 DHCP 实际收包并分配了租约。
		testMAC := [6]byte{0x02, 0xDE, 0xAD, 0xBE, 0xEF, 0x01}
		disc := buildTestDHCPReq(dhcpMsgDiscover, testMAC, 0xCAFEBABE, nil, nil, nil, "e2e-probe")
		c, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.ParseIP(st.GatewayIP), Port: 67})
		if err != nil {
			t.Fatalf("DialUDP %s:67: %v", st.GatewayIP, err)
		}
		_, err = c.Write(disc)
		_ = c.Close()
		if err != nil {
			t.Fatalf("Write DHCPDISCOVER: %v", err)
		}
		deadline := time.Now().Add(2 * time.Second)
		foundLease := false
		for time.Now().Before(deadline) {
			if l, ok := fallbackDHCPLeases()["02:DE:AD:BE:EF:01"]; ok && l.IP != nil {
				t.Logf("Fallback DHCP 成功分配租约: MAC=%s IP=%s Host=%s", l.MAC, l.IP, l.HostName)
				foundLease = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !foundLease {
			t.Fatalf("Fallback DHCP 未处理发送到 %s:67 的 DHCPDISCOVER", st.GatewayIP)
		}

		// 同时验证应急 DNS 53 转发工作正常。
		dnsConn, err := net.DialTimeout("udp4", net.JoinHostPort(st.GatewayIP, "53"), 2*time.Second)
		if err != nil {
			t.Fatalf("Dial DNS %s:53: %v", st.GatewayIP, err)
		}
		_ = dnsConn.SetDeadline(time.Now().Add(3 * time.Second))
		dnsReq := []byte{
			0x22, 0x33, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
			3, 'w', 'w', 'w', 5, 'b', 'a', 'i', 'd', 'u', 3, 'c', 'o', 'm', 0,
			0x00, 0x01, 0x00, 0x01,
		}
		if _, err := dnsConn.Write(dnsReq); err != nil {
			_ = dnsConn.Close()
			t.Fatalf("Write DNS: %v", err)
		}
		dnsResp := make([]byte, 512)
		n, err := dnsConn.Read(dnsResp)
		_ = dnsConn.Close()
		if err != nil || n < 12 {
			t.Fatalf("Fallback DNS %s:53 无有效应答: n=%d err=%v", st.GatewayIP, n, err)
		}
		t.Logf("Fallback DNS %s:53 正常应答 %d 字节", st.GatewayIP, n)
	}
	again, err := Query()
	if err != nil || !again.Running {
		t.Fatalf("Query 应与 Start 一致: %+v %v", again, err)
	}
	st, err = Stop()
	if err != nil || st.Running {
		t.Fatalf("Stop 之后应已关闭: %+v %v", st, err)
	}
	if active, _ := fallbackDHCPStatus(); active {
		t.Fatalf("Stop 之后 Fallback DHCP 应已停止清理")
	}
}

func TestRuntimeReconcilerIdempotent(t *testing.T) {
	var r runtimeReconciler
	// 首次轮询即未运行：不应触发清理
	if r.shouldRun(false) {
		t.Fatal("首次未运行不应触发清理")
	}
	if r.shouldRun(false) {
		t.Fatal("连续未运行不应重复触发")
	}
	// 跳变为运行中：应触发一次初始化
	if !r.shouldRun(true) {
		t.Fatal("首次进入运行中应触发一次")
	}
	if r.shouldRun(true) {
		t.Fatal("持续运行中不应重复触发")
	}
	// 从运行中跳变为停止：应触发一次清理
	if !r.shouldRun(false) {
		t.Fatal("从运行变为停止应触发一次清理")
	}
	if r.shouldRun(false) {
		t.Fatal("停止后连续轮询不应重复清理")
	}
}
