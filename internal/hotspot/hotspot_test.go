package hotspot

import (
	"encoding/binary"
	"net"
	"strings"
	"testing"
)

func TestConfigValidate(t *testing.T) {
	cases := []struct {
		name    string
		cfg     Config
		wantErr string
	}{
		{"两项为空沿用系统设置", Config{}, ""},
		{"仅指定频段", Config{Band: Band5}, ""},
		{"不支持的频段", Config{Band: "7"}, "频段"},
		{"合法", Config{SSID: "rvt-test", Password: "Test12345", Band: Band24}, ""},
		{"Emoji 热点名称合法", Config{SSID: "☕MyWiFi🚀", Password: "Test12345"}, ""},
		{"中文名称按字节计算超长", Config{SSID: strings.Repeat("网", 11), Password: "Test12345"}, "网络名称"},
		{"中文名称恰好 30 字节", Config{SSID: strings.Repeat("网", 10), Password: "Test12345"}, ""},
		{"只有密码没有名称", Config{Password: "Test12345"}, "网络名称"},
		{"只有名称没有密码", Config{SSID: "rvt-test"}, "密码"},
		{"密码过短", Config{SSID: "rvt-test", Password: "1234567"}, "密码"},
		{"密码过长", Config{SSID: "rvt-test", Password: strings.Repeat("a", 64)}, "密码"},
		{"中文密码按字符计算", Config{SSID: "rvt-test", Password: "热点密码热点密码"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.cfg.Validate()
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("Validate() = %v, want 包含 %q", err, c.wantErr)
			}
		})
	}
}

func TestNormalizeMACAndVendor(t *testing.T) {
	if got := NormalizeMAC("a4-5e-60-11-22-33"); got != "A4:5E:60:11:22:33" {
		t.Fatalf("NormalizeMAC = %q", got)
	}
	if got := LookupVendor("a4-5e-60-11-22-33"); got != "Apple" {
		t.Fatalf("LookupVendor(Apple) = %q", got)
	}
	if got := LookupVendor("02:11:22:33:44:55"); got != "隐私随机 MAC" {
		t.Fatalf("LookupVendor(LAA) = %q", got)
	}
}

func TestResolveDNSPreset(t *testing.T) {
	got, err := ResolveDNSPreset(DNSPresetCloudflare, "")
	if err != nil || len(got) != 2 || got[0] != "1.1.1.1" {
		t.Fatalf("cloudflare preset = %v, %v", got, err)
	}
	got, err = ResolveDNSPreset(DNSPresetCustom, "114.114.114.114, 223.5.5.5")
	if err != nil || len(got) != 2 || got[1] != "223.5.5.5" {
		t.Fatalf("custom preset = %v, %v", got, err)
	}
	if _, err := ResolveDNSPreset(DNSPresetCustom, "not-an-ip"); err == nil {
		t.Fatalf("expected error for invalid custom DNS")
	}
	if _, err := ResolveDNSPreset("unknown", ""); err == nil {
		t.Fatalf("expected error for unknown preset")
	}
}

func TestAdDomainMatchingAndDNSBlockResponse(t *testing.T) {
	if !isAdDomain("pagead.doubleclick.net.") {
		t.Fatalf("expected doubleclick subdomain to be blocked")
	}
	if !isAdDomain("gdt.qq.com") {
		t.Fatalf("expected gdt.qq.com to be blocked")
	}
	if isAdDomain("www.github.com") {
		t.Fatalf("did not expect www.github.com to be blocked")
	}

	// 构造最小 A 记录查询报文：doubleclick.net
	req := []byte{
		0x12, 0x34, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		11, 'd', 'o', 'u', 'b', 'l', 'e', 'c', 'l', 'i', 'c', 'k',
		3, 'n', 'e', 't', 0,
		0x00, 0x01, 0x00, 0x01,
	}
	name, qtype, endOff, err := parseDNSQuestion(req)
	if err != nil || name != "doubleclick.net" || qtype != 1 || endOff != len(req) {
		t.Fatalf("parseDNSQuestion = (%q, %d, %d, %v)", name, qtype, endOff, err)
	}
	resp := buildBlockedDNSResponse(req, qtype, endOff)
	if len(resp) != len(req)+16 {
		t.Fatalf("blocked A response len = %d, want %d", len(resp), len(req)+16)
	}
	if binary.BigEndian.Uint16(resp[0:2]) != 0x1234 || binary.BigEndian.Uint16(resp[6:8]) != 1 {
		t.Fatalf("unexpected DNS response header: %x", resp[:12])
	}
	if ip := net.IP(resp[len(resp)-4:]).String(); ip != "0.0.0.0" {
		t.Fatalf("blocked IP = %s, want 0.0.0.0", ip)
	}
}

func TestProxyBridgePrivateIPGuard(t *testing.T) {
	if !isPrivateOrLoopback(&net.TCPAddr{IP: net.ParseIP("192.168.137.42"), Port: 12345}) {
		t.Fatalf("hotspot subnet should be allowed")
	}
	if !isPrivateOrLoopback(&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 12345}) {
		t.Fatalf("loopback should be allowed")
	}
	if isPrivateOrLoopback(&net.TCPAddr{IP: net.ParseIP("8.8.8.8"), Port: 12345}) {
		t.Fatalf("public IP must be rejected")
	}
}

func TestRandomSSIDAndAntiCrackPassword(t *testing.T) {
	seenSSID := make(map[string]bool)
	seenPass := make(map[string]bool)
	for i := 0; i < 20; i++ {
		ssid := GenerateRandomSSID()
		if len(ssid) == 0 || len(ssid) > 32 {
			t.Fatalf("invalid random SSID %q (len=%d)", ssid, len(ssid))
		}
		seenSSID[ssid] = true

		pass := GenerateStrongPassword(20)
		if len(pass) != 20 {
			t.Fatalf("password len = %d, want 20", len(pass))
		}
		var hasUp, hasLow, hasDig, hasSym bool
		for _, r := range pass {
			switch {
			case strings.ContainsRune(passUpperCharset, r):
				hasUp = true
			case strings.ContainsRune(passLowerCharset, r):
				hasLow = true
			case strings.ContainsRune(passDigitCharset, r):
				hasDig = true
			case strings.ContainsRune(passSymCharset, r):
				hasSym = true
			}
		}
		if !hasUp || !hasLow || !hasDig || !hasSym {
			t.Fatalf("password %q missing character class (up=%v low=%v dig=%v sym=%v)", pass, hasUp, hasLow, hasDig, hasSym)
		}
		if err := (Config{SSID: ssid, Password: pass}).Validate(); err != nil {
			t.Fatalf("Config{SSID:%q, Password:%q}.Validate() = %v", ssid, pass, err)
		}
		seenPass[pass] = true
	}
	if len(seenSSID) < 15 || len(seenPass) < 18 {
		t.Fatalf("insufficient randomness: uniqueSSID=%d uniquePass=%d", len(seenSSID), len(seenPass))
	}
}

func TestSmartDNSRebindingDefenseAndCache(t *testing.T) {
	// 1. 测试 DNS Rebinding 判定函数：公网域名返回私网/回环 IP 必须被拦截，返回公网 IP 与 0.0.0.0 放行。
	buildAResp := func(txID uint16, ip [4]byte) []byte {
		pkt := []byte{
			byte(txID >> 8), byte(txID), 0x81, 0x80,
			0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00,
			4, 'e', 'v', 'i', 'l', 3, 'c', 'o', 'm', 0,
			0x00, 0x01, 0x00, 0x01,
			0xC0, 0x0C, 0x00, 0x01, 0x00, 0x01,
			0x00, 0x00, 0x00, 0x3C, // TTL 60s
			0x00, 0x04, ip[0], ip[1], ip[2], ip[3],
		}
		return pkt
	}
	if !containsPrivateDNSAnswer(buildAResp(1, [4]byte{127, 0, 0, 1})) {
		t.Fatalf("expected 127.0.0.1 to be detected as DNS rebinding")
	}
	if !containsPrivateDNSAnswer(buildAResp(1, [4]byte{192, 168, 111, 49})) {
		t.Fatalf("expected 192.168.111.49 to be detected as DNS rebinding")
	}
	if containsPrivateDNSAnswer(buildAResp(1, [4]byte{93, 184, 216, 34})) {
		t.Fatalf("public IP 93.184.216.34 should not be flagged as rebinding")
	}
	if containsPrivateDNSAnswer(buildAResp(1, [4]byte{0, 0, 0, 0})) {
		t.Fatalf("0.0.0.0 adblock sinkhole should not be flagged as rebinding")
	}

	// 2. 启动模拟恶意上游（对 evil.com 返回 127.0.0.1，对 ok.com 返回 93.184.216.34）测试完整拦截与缓存命中。
	up, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen up: %v", err)
	}
	defer up.Close()
	go func() {
		buf := make([]byte, 512)
		for {
			n, addr, err := up.ReadFromUDP(buf)
			if err != nil {
				return
			}
			name, _, qEnd, err := parseDNSQuestion(buf[:n])
			if err != nil {
				continue
			}
			resp := make([]byte, 0, qEnd+16)
			resp = append(resp, buf[:qEnd]...)
			resp[2] = 0x81
			resp[3] = 0x80
			binary.BigEndian.PutUint16(resp[6:8], 1)
			ip := [4]byte{93, 184, 216, 34}
			if name == "evil.com" {
				ip = [4]byte{127, 0, 0, 1}
			}
			resp = append(resp, 0xC0, 0x0C, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x3C, 0x00, 0x04, ip[0], ip[1], ip[2], ip[3])
			_, _ = up.WriteToUDP(resp, addr)
		}
	}()

	srv, err := newSmartDNSServer("127.0.0.1:0", []string{up.LocalAddr().String()}, false, false, true)
	if err != nil {
		t.Fatalf("newSmartDNSServer: %v", err)
	}
	defer srv.close()

	evilReq := []byte{
		0xAB, 0xCD, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		4, 'e', 'v', 'i', 'l', 3, 'c', 'o', 'm', 0,
		0x00, 0x01, 0x00, 0x01,
	}
	respEvil := srv.handleQuery(evilReq)
	if len(respEvil) < 12 || (respEvil[3]&0x0F) != 5 {
		t.Fatalf("evil.com rebinding expected RCODE=REFUSED(5), got %x", respEvil)
	}
	if m := srv.metrics(); m.RebindingBlocked != 1 {
		t.Fatalf("RebindingBlocked = %d, want 1", m.RebindingBlocked)
	}

	okReq1 := []byte{
		0x11, 0x11, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		2, 'o', 'k', 3, 'c', 'o', 'm', 0,
		0x00, 0x01, 0x00, 0x01,
	}
	r1 := srv.handleQuery(okReq1)
	if len(r1) < 12 || r1[0] != 0x11 || r1[1] != 0x11 {
		t.Fatalf("ok.com first query failed: %x", r1)
	}
	okReq2 := append([]byte(nil), okReq1...)
	okReq2[0], okReq2[1] = 0x22, 0x33
	r2 := srv.handleQuery(okReq2)
	if len(r2) < 12 || r2[0] != 0x22 || r2[1] != 0x33 {
		t.Fatalf("ok.com cached query TXID rewrite failed: %x", r2)
	}
	if m := srv.metrics(); m.CacheHits != 1 {
		t.Fatalf("CacheHits = %d, want 1", m.CacheHits)
	}
}

func TestDHCPAdaptiveMTUAndStarvationGuard(t *testing.T) {
	eng := newDHCPEngine(net.IPv4(192, 168, 173, 1), []net.IP{net.IPv4(192, 168, 173, 1)})
	eng.setMTU(1280)

	// 1. 验证 DHCP OFFER 携带 Option 26 (MTU=1280)
	req := buildTestDHCPReq(dhcpMsgDiscover, [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x01}, 0x12345678, nil, nil, nil, "phone")
	reply, _ := eng.handlePacket(req)
	if len(reply) < 240 {
		t.Fatalf("empty DHCP offer")
	}
	foundMTU := uint16(0)
	opts := reply[240:]
	for i := 0; i < len(opts); {
		code := opts[i]
		i++
		if code == 0 {
			continue
		}
		if code == dhcpOptEnd || i >= len(opts) {
			break
		}
		l := int(opts[i])
		i++
		if i+l > len(opts) {
			break
		}
		if code == dhcpOptInterfaceMTU && l == 2 {
			foundMTU = binary.BigEndian.Uint16(opts[i : i+2])
		}
		i += l
	}
	if foundMTU != 1280 {
		t.Fatalf("DHCP Option 26 MTU = %d, want 1280", foundMTU)
	}

	// 2. 验证防 DHCP Starvation：短时间突发超过 dhcpMaxNewMACBurst 个新 MAC 应触发丢弃保护。
	dropped := 0
	for i := 0; i < dhcpMaxNewMACBurst+5; i++ {
		mac := [6]byte{0x02, 0xAA, 0xBB, 0xCC, byte(i >> 8), byte(i)}
		r := buildTestDHCPReq(dhcpMsgDiscover, mac, uint32(i+1), nil, nil, nil, "")
		rep, _ := eng.handlePacket(r)
		if len(rep) == 0 {
			dropped++
		}
	}
	if dropped == 0 {
		t.Fatalf("expected DHCP starvation guard to throttle spoofed MAC flood")
	}
}
