package hotspot

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	DefaultProxyBridgePort = 7899
	proxyDialTimeout       = 8 * time.Second
)

var proxyCopyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 64*1024)
		return &b
	},
}

// UpstreamDetector 探测本机可用的上游代理（如 Clash 127.0.0.1:7890）。
var UpstreamDetector func() string

type proxyBridge struct {
	mu         sync.Mutex
	enabled    bool
	port       int
	customUp   string
	activeUp   string
	gatewayIP  string
	ln         net.Listener
	firewallOK bool
	lastErr    string
	closedCh   chan struct{}
}

var globalProxyBridge = &proxyBridge{port: DefaultProxyBridgePort}

// ConfigureProxyBridge 开启或关闭热点局域网代理桥接。
// 热点设备可通过 HTTP 代理（<gatewayIP>:<port>）或 PAC（http://<gatewayIP>:<port>/proxy.pac）
// 直接共享电脑本机代理（如 Clash / V2RayN）。
func ConfigureProxyBridge(cfg ProxyBridgeConfig) (ProxyBridgeStatus, error) {
	if !cfg.Enabled {
		globalProxyBridge.stop()
		return globalProxyBridge.status(), nil
	}
	port := cfg.Port
	if port == 0 {
		port = DefaultProxyBridgePort
	}
	if port < 1024 || port > 65535 {
		return globalProxyBridge.status(), fmt.Errorf("代理端口需在 1024 至 65535 之间")
	}
	up := strings.TrimSpace(cfg.Upstream)
	if up == "" && UpstreamDetector != nil {
		up = UpstreamDetector()
	}
	if up == "" {
		return globalProxyBridge.status(), fmt.Errorf("未检测到本机可用代理（如 Clash 7890），请先启动代理软件或手动填写上游地址")
	}
	if _, _, err := net.SplitHostPort(up); err != nil {
		return globalProxyBridge.status(), fmt.Errorf("上游代理格式应为 host:port，当前 %q", up)
	}
	if err := globalProxyBridge.start(port, up, strings.TrimSpace(cfg.Upstream)); err != nil {
		return globalProxyBridge.status(), err
	}
	return globalProxyBridge.status(), nil
}

// ProxyBridgeState 返回当前代理桥接状态。
func ProxyBridgeState() ProxyBridgeStatus {
	return globalProxyBridge.status()
}

// CleanupProxyBridge 在程序退出时停止代理桥接并清理防火墙规则。
func CleanupProxyBridge() {
	globalProxyBridge.stop()
}

func (b *proxyBridge) start(port int, resolvedUpstream, customUpstream string) error {
	b.stop()

	b.mu.Lock()
	defer b.mu.Unlock()

	ln, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		b.lastErr = fmt.Sprintf("监听端口 %d 失败: %v", port, err)
		return err
	}

	gw := detectHotspotGatewayIP()
	if gw == "" {
		gw = "192.168.137.1"
	}

	fwOK := false
	if IsAdmin() {
		if err := ensureInboundPortAllow("Proxy", "TCP", port); err == nil {
			fwOK = true
		}
	}

	b.enabled = true
	b.port = port
	b.customUp = customUpstream
	b.activeUp = resolvedUpstream
	b.gatewayIP = gw
	b.ln = ln
	b.firewallOK = fwOK
	b.lastErr = ""
	b.closedCh = make(chan struct{})

	go b.serve(ln, b.closedCh)
	return nil
}

func (b *proxyBridge) stop() {
	b.mu.Lock()
	ln := b.ln
	ch := b.closedCh
	wasFW := b.firewallOK
	port := b.port
	b.enabled = false
	b.ln = nil
	b.closedCh = nil
	b.firewallOK = false
	b.lastErr = ""
	b.mu.Unlock()

	if ch != nil {
		close(ch)
	}
	if ln != nil {
		_ = ln.Close()
	}
	if wasFW && port > 0 && IsAdmin() {
		_ = removeInboundPortAllow("Proxy", "TCP", port)
	}
}

func (b *proxyBridge) status() ProxyBridgeStatus {
	b.mu.Lock()
	defer b.mu.Unlock()

	gw := detectHotspotGatewayIP()
	if gw == "" {
		gw = b.gatewayIP
	}
	if gw == "" {
		gw = "192.168.137.1"
	}
	port := b.port
	if port == 0 {
		port = DefaultProxyBridgePort
	}
	running := b.ln != nil
	st := ProxyBridgeStatus{
		Enabled:    b.enabled,
		Running:    running,
		Port:       port,
		ListenAddr: fmt.Sprintf("%s:%d", gw, port),
		Upstream:   b.activeUp,
		PacURL:     fmt.Sprintf("http://%s:%d/proxy.pac", gw, port),
		FirewallOK: b.firewallOK,
		Error:      b.lastErr,
	}
	if running && !b.firewallOK {
		st.Error = "当前为普通权限，未自动添加防火墙放行规则；若设备无法连通，请以管理员身份重启"
	}
	return st
}

func (b *proxyBridge) serve(ln net.Listener, closed <-chan struct{}) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-closed:
				return
			default:
				continue
			}
		}
		go b.handleConn(conn)
	}
}

// isPrivateOrLoopback 限制只有本机与私网/热点网段设备可以访问代理桥接，避免变成公网开放代理。
func isPrivateOrLoopback(addr net.Addr) bool {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok || tcp.IP == nil {
		return false
	}
	ip := tcp.IP
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func (b *proxyBridge) upstreamAddr() string {
	b.mu.Lock()
	up := b.activeUp
	b.mu.Unlock()
	return up
}

func (b *proxyBridge) pacBody() string {
	b.mu.Lock()
	port := b.port
	gw := detectHotspotGatewayIP()
	if gw == "" {
		gw = b.gatewayIP
	}
	if gw == "" {
		gw = "192.168.137.1"
	}
	b.mu.Unlock()
	return fmt.Sprintf(`function FindProxyForURL(url, host) {
  if (isPlainHostName(host) ||
      shExpMatch(host, "*.local") ||
      isInNet(host, "127.0.0.0", "255.0.0.0") ||
      isInNet(host, "10.0.0.0", "255.0.0.0") ||
      isInNet(host, "172.16.0.0", "255.240.0.0") ||
      isInNet(host, "192.168.0.0", "255.255.0.0")) {
    return "DIRECT";
  }
  return "PROXY %s:%d; DIRECT";
}
`, gw, port)
}

func (b *proxyBridge) handleConn(client net.Conn) {
	defer client.Close()
	if !isPrivateOrLoopback(client.RemoteAddr()) {
		return
	}
	_ = client.SetReadDeadline(time.Now().Add(15 * time.Second))
	br := bufio.NewReader(client)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	_ = client.SetReadDeadline(time.Time{})

	// 提供 /proxy.pac 自动代理脚本，方便手机一键填入 PAC URL。
	if req.Method == http.MethodGet && (req.URL.Path == "/proxy.pac" || req.URL.Path == "/wpad.dat") {
		body := b.pacBody()
		_, _ = fmt.Fprintf(client,
			"HTTP/1.1 200 OK\r\nContent-Type: application/x-ns-proxy-autoconfig\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
			len(body), body)
		return
	}

	upAddr := b.upstreamAddr()
	if upAddr == "" {
		_, _ = io.WriteString(client, "HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\n\r\n")
		return
	}

	upConn, err := net.DialTimeout("tcp", upAddr, proxyDialTimeout)
	if err != nil {
		_, _ = io.WriteString(client, "HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\n\r\n")
		return
	}
	defer upConn.Close()

	if tc, ok := client.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	if tc, ok := upConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}

	// 将客户端的代理请求原样转发到本机上游代理（支持 CONNECT 与普通 HTTP）。
	if err := req.WriteProxy(upConn); err != nil {
		return
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		bp := proxyCopyBufPool.Get().(*[]byte)
		defer proxyCopyBufPool.Put(bp)
		_, _ = io.CopyBuffer(upConn, br, *bp)
		if tc, ok := upConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()

	bp := proxyCopyBufPool.Get().(*[]byte)
	_, _ = io.CopyBuffer(client, upConn, *bp)
	proxyCopyBufPool.Put(bp)
	if tc, ok := client.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
	<-done
}
