package app

import (
	"bufio"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/Escapedurance/reversetether/internal/api"
	"github.com/Escapedurance/reversetether/internal/relay"
)

// Diagnose 执行一键网络链路体检：并行检测电脑直连、本机代理节点、SOCKS5 UDP、
// 加密 DNS (DoT) 与手机侧网络配置，3 秒左右即可定位故障环节。
func (m *Manager) Diagnose() api.DiagnoseReport {
	cfg := m.Config()
	up := strings.TrimSpace(cfg.ProxyAddr)
	if cfg.RouteMode != api.RouteDirect && up == "" {
		up = DetectUpstream()
	}

	items := make([]api.DiagnoseItem, 5)
	var wg sync.WaitGroup
	wg.Add(5)

	// 1. 电脑直连国内（基础网络）
	go func() {
		defer wg.Done()
		items[0] = diagDirectDomestic()
	}()

	// 2. 本机代理节点连通性（经代理 TLS 访问 google.com）
	go func() {
		defer wg.Done()
		items[1] = diagUpstreamProxy(up, cfg.RouteMode)
	}()

	// 3. 上游代理 SOCKS5 UDP 实测（检测黑洞）
	go func() {
		defer wg.Done()
		items[2] = diagUpstreamUDP(up, cfg.RouteMode, cfg.UDPDirect)
	}()

	// 4. 加密 DNS (DoT) 实测
	go func() {
		defer wg.Done()
		items[3] = diagDoT(up, cfg.RouteMode)
	}()

	// 5. 手机侧私人 DNS 与物理网状态
	go func() {
		defer wg.Done()
		items[4] = m.diagPhoneNetwork()
	}()

	wg.Wait()
	return api.DiagnoseReport{
		CheckedAt: time.Now(),
		Upstream:  up,
		Items:     items,
	}
}

func diagDirectDomestic() api.DiagnoseItem {
	start := time.Now()
	conn, err := net.DialTimeout("tcp", "www.baidu.com:443", 3*time.Second)
	if err != nil {
		return api.DiagnoseItem{
			ID:     "pc_direct",
			Name:   "电脑直连国内",
			Status: "error",
			Detail: fmt.Sprintf("直连 www.baidu.com:443 失败：%v", err),
		}
	}
	defer conn.Close()
	tlsConn := tls.Client(conn, &tls.Config{ServerName: "www.baidu.com", MinVersion: tls.VersionTLS12})
	_ = tlsConn.SetDeadline(time.Now().Add(3 * time.Second))
	if err := tlsConn.Handshake(); err != nil {
		return api.DiagnoseItem{
			ID:     "pc_direct",
			Name:   "电脑直连国内",
			Status: "error",
			Detail: fmt.Sprintf("TLS 握手失败：%v", err),
		}
	}
	ms := time.Since(start).Milliseconds()
	return api.DiagnoseItem{
		ID:        "pc_direct",
		Name:      "电脑直连国内",
		Status:    "ok",
		LatencyMs: ms,
		Detail:    fmt.Sprintf("直连畅通（TLS 握手 %dms）", ms),
	}
}

func diagUpstreamProxy(up string, routeMode api.RouteMode) api.DiagnoseItem {
	if routeMode == api.RouteDirect {
		return api.DiagnoseItem{
			ID:     "upstream_proxy",
			Name:   "本机上游代理",
			Status: "ok",
			Detail: "当前为纯直连模式，未启用上游代理",
		}
	}
	if up == "" {
		return api.DiagnoseItem{
			ID:     "upstream_proxy",
			Name:   "本机上游代理",
			Status: "warn",
			Detail: "未检测到本机代理（Clash / V2Ray / Bettbox 等），境外站点可能无法访问",
		}
	}
	start := time.Now()
	conn, err := dialHTTPConnect(up, "www.google.com:443", 3500*time.Millisecond)
	if err != nil {
		return api.DiagnoseItem{
			ID:     "upstream_proxy",
			Name:   "本机上游代理",
			Status: "error",
			Detail: fmt.Sprintf("代理 %s 无法建连：%v", up, err),
		}
	}
	defer conn.Close()
	tlsConn := tls.Client(conn, &tls.Config{ServerName: "www.google.com", MinVersion: tls.VersionTLS12})
	_ = tlsConn.SetDeadline(time.Now().Add(3500 * time.Millisecond))
	if err := tlsConn.Handshake(); err != nil {
		return api.DiagnoseItem{
			ID:     "upstream_proxy",
			Name:   "本机上游代理",
			Status: "error",
			Detail: fmt.Sprintf("代理 %s 端口正常但节点超时/不可用（请在代理软件切换节点）：%v", up, err),
		}
	}
	ms := time.Since(start).Milliseconds()
	return api.DiagnoseItem{
		ID:        "upstream_proxy",
		Name:      "本机上游代理",
		Status:    "ok",
		LatencyMs: ms,
		Detail:    fmt.Sprintf("代理 %s 节点可用（经代理握手 Google %dms）", up, ms),
	}
}

func diagUpstreamUDP(up string, routeMode api.RouteMode, udpDirect bool) api.DiagnoseItem {
	if routeMode == api.RouteDirect || udpDirect {
		return api.DiagnoseItem{
			ID:     "upstream_udp",
			Name:   "UDP 转发通道",
			Status: "ok",
			Detail: "当前已配置 UDP 全部直连（游戏 KCP/语音低延迟）",
		}
	}
	if up == "" {
		return api.DiagnoseItem{
			ID:     "upstream_udp",
			Name:   "UDP 转发通道",
			Status: "ok",
			Detail: "无上游代理，UDP 直接由本机出网",
		}
	}
	start := time.Now()
	ok, err := relay.ProbeSOCKS5UDP(up, 1800*time.Millisecond)
	ms := time.Since(start).Milliseconds()
	if !ok {
		return api.DiagnoseItem{
			ID:        "upstream_udp",
			Name:      "UDP 转发通道",
			Status:    "warn",
			LatencyMs: ms,
			Detail:    fmt.Sprintf("代理 %s 不支持或丢弃 UDP（%v），中继已自动降级为本机直连", up, err),
		}
	}
	return api.DiagnoseItem{
		ID:        "upstream_udp",
		Name:      "UDP 转发通道",
		Status:    "ok",
		LatencyMs: ms,
		Detail:    fmt.Sprintf("代理 %s SOCKS5 UDP 转发正常（%dms）；国内游戏/白名单 IP 自动直连", up, ms),
	}
}

func diagDoT(up string, routeMode api.RouteMode) api.DiagnoseItem {
	if routeMode == api.RouteDirect || up == "" {
		return api.DiagnoseItem{
			ID:     "dot_dns",
			Name:   "加密 DNS (DoT)",
			Status: "warn",
			Detail: "未接入上游代理，DNS 走国内明文（223.5.5.5 / 119.29.29.29）",
		}
	}
	start := time.Now()
	conn, err := dialHTTPConnect(up, cleanDoTAddr, 3500*time.Millisecond)
	if err != nil {
		return api.DiagnoseItem{
			ID:     "dot_dns",
			Name:   "加密 DNS (DoT)",
			Status: "error",
			Detail: fmt.Sprintf("连接 %s 失败：%v", cleanDoTAddr, err),
		}
	}
	defer conn.Close()
	tlsConn := tls.Client(conn, &tls.Config{ServerName: cleanDoTName, MinVersion: tls.VersionTLS12})
	_ = tlsConn.SetDeadline(time.Now().Add(3500 * time.Millisecond))
	if err := tlsConn.Handshake(); err != nil {
		return api.DiagnoseItem{
			ID:     "dot_dns",
			Name:   "加密 DNS (DoT)",
			Status: "error",
			Detail: fmt.Sprintf("DoT TLS 握手失败：%v", err),
		}
	}
	// 发送最小 A 查询 example.com 验证实际应答。
	q := []byte{
		0xab, 0xcd, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x07, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 0x03, 'c', 'o', 'm', 0x00,
		0x00, 0x01, 0x00, 0x01,
	}
	pkt := make([]byte, 2+len(q))
	binary.BigEndian.PutUint16(pkt[:2], uint16(len(q)))
	copy(pkt[2:], q)
	if _, err := tlsConn.Write(pkt); err != nil {
		return api.DiagnoseItem{
			ID:     "dot_dns",
			Name:   "加密 DNS (DoT)",
			Status: "error",
			Detail: fmt.Sprintf("DoT 发送查询失败：%v", err),
		}
	}
	var hdr [2]byte
	if _, err := io.ReadFull(tlsConn, hdr[:]); err != nil {
		return api.DiagnoseItem{
			ID:     "dot_dns",
			Name:   "加密 DNS (DoT)",
			Status: "error",
			Detail: fmt.Sprintf("DoT 读取应答失败：%v", err),
		}
	}
	ms := time.Since(start).Milliseconds()
	return api.DiagnoseItem{
		ID:        "dot_dns",
		Name:      "加密 DNS (DoT)",
		Status:    "ok",
		LatencyMs: ms,
		Detail:    fmt.Sprintf("加密 DNS (%s) 解析正常（%dms）", cleanDoTName, ms),
	}
}

func (m *Manager) diagPhoneNetwork() api.DiagnoseItem {
	serial := m.Serial()
	if serial == "" {
		return api.DiagnoseItem{
			ID:     "phone_net",
			Name:   "手机网络配置",
			Status: "warn",
			Detail: "当前未连接就绪设备",
		}
	}
	client, err := m.device(serial)
	if err != nil {
		return api.DiagnoseItem{
			ID:     "phone_net",
			Name:   "手机网络配置",
			Status: "warn",
			Detail: fmt.Sprintf("无法连接设备：%v", err),
		}
	}
	var notes []string
	status := "ok"
	if mode, err := client.Shell("settings", "get", "global", "private_dns_mode"); err == nil {
		mode = strings.TrimSpace(mode)
		if mode != "" && mode != "off" && mode != "null" {
			status = "warn"
			notes = append(notes, fmt.Sprintf("私人 DNS 为 %s（建议关闭，避免绕过中继）", mode))
		} else {
			notes = append(notes, "私人 DNS 已关闭")
		}
	}
	if !client.HasPhysicalNetwork() {
		status = "warn"
		notes = append(notes, "无物理网（飞行模式/关流量），部分游戏需配合 xposed-fakenet")
	} else {
		notes = append(notes, "物理网状态正常")
	}
	return api.DiagnoseItem{
		ID:     "phone_net",
		Name:   "手机网络配置",
		Status: status,
		Detail: strings.Join(notes, "；"),
	}
}

func dialHTTPConnect(proxyAddr, target string, timeout time.Duration) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", proxyAddr, timeout)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := io.WriteString(conn, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\n"); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil {
		conn.Close()
		return nil, err
	}
	for i := 0; i < 64; i++ {
		line, err := br.ReadString('\n')
		if err != nil {
			conn.Close()
			return nil, err
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	if !strings.Contains(status, " 200") {
		conn.Close()
		return nil, fmt.Errorf("代理返回 %s", strings.TrimSpace(status))
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}
