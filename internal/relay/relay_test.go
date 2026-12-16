package relay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Escapedurance/reversetether/internal/logs"
	"github.com/Escapedurance/reversetether/internal/loopback"
	"github.com/Escapedurance/reversetether/internal/protocol"
)

// startServer 在随机端口上启动中继，返回监听地址。
func startServer(t *testing.T, srv *Server) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = srv.Serve(ctx, ln) }()
	return ln.Addr().String()
}

// handshake 模拟手机侧建立一条隧道，返回握手成功后的连接。
func handshake(t *testing.T, relayAddr string, hdr protocol.Header) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", relayAddr)
	if err != nil {
		t.Fatalf("连接中继失败: %v", err)
	}
	if _, err := c.Write(hdr.Encode()); err != nil {
		t.Fatalf("写握手失败: %v", err)
	}
	var st [1]byte
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(c, st[:]); err != nil {
		t.Fatalf("读握手应答失败: %v", err)
	}
	if st[0] != protocol.StatusOK {
		t.Fatalf("握手被拒绝，状态=%d", st[0])
	}
	_ = c.SetReadDeadline(time.Time{})
	return c
}

// tcpEchoServer 起一个回显服务器。
func tcpEchoServer(t *testing.T) *net.TCPAddr {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("启动回显服务失败: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr)
}

// udpEchoServer 起一个数据报回显服务器。
func udpEchoServer(t *testing.T) *net.UDPAddr {
	t.Helper()
	// 本机回环 UDP 被安全软件拦截时（实测火绒会改写 loopback 行为，
	// datagram 一去不回），这个回显服务器永远等不到包。
	// 那是环境问题，不是被测代码的问题——跳过并写明原因。
	if !loopback.UDPLoopbackSupported() {
		t.Skip("本机 127.0.0.1 上的 UDP 回环不通（疑似安全软件拦截 loopback），跳过 UDP 用例")
	}
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("启动 UDP 回显失败: %v", err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(buf[:n], addr)
		}
	}()
	return pc.LocalAddr().(*net.UDPAddr)
}

func TestProxyTCP(t *testing.T) {
	echo := tcpEchoServer(t)
	relay := startServer(t, NewServer("223.5.5.5", "", false, nil))

	conn := handshake(t, relay, protocol.NewHeader(protocol.ProtoTCP, echo.IP, uint16(echo.Port)))
	defer conn.Close()

	payload := []byte("hello reverse tethering")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("发送失败: %v", err)
	}
	got := make([]byte, len(payload))
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("接收失败: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("回显不一致: 期望 %q 实际 %q", payload, got)
	}
}

func TestProxyTCPLargePayload(t *testing.T) {
	echo := tcpEchoServer(t)
	relay := startServer(t, NewServer("223.5.5.5", "", false, nil))

	conn := handshake(t, relay, protocol.NewHeader(protocol.ProtoTCP, echo.IP, uint16(echo.Port)))
	defer conn.Close()

	payload := bytes.Repeat([]byte("0123456789abcdef"), 64*1024) // 1 MiB
	go func() {
		_, _ = conn.Write(payload)
	}()

	got := make([]byte, len(payload))
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("大包接收失败: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("大包回显不一致，长度 %d/%d", len(got), len(payload))
	}
}

func TestProxyUDP(t *testing.T) {
	echo := udpEchoServer(t)
	srv := NewServer("223.5.5.5", "", false, nil)
	relay := startServer(t, srv)

	conn := handshake(t, relay, protocol.NewHeader(protocol.ProtoUDP, echo.IP, uint16(echo.Port)))
	defer conn.Close()

	payload := []byte("dns-ish datagram")
	if err := protocol.WriteFrame(conn, payload); err != nil {
		t.Fatalf("发送帧失败: %v", err)
	}
	buf := make([]byte, 65535)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	got, err := protocol.ReadFrame(conn, buf)
	if err != nil {
		t.Fatalf("接收帧失败: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("数据报不一致: 期望 %q 实际 %q", payload, got)
	}
	tcpActive, udpActive := srv.ProtocolActive()
	if tcpActive != 0 || udpActive != 1 {
		t.Fatalf("UDP 连接期间协议活跃数异常: tcp=%d udp=%d", tcpActive, udpActive)
	}
}

func TestUDPDNSRewrite(t *testing.T) {
	upstream := udpEchoServer(t)
	srv := NewServer(upstream.IP.String(), "10.66.0.1", false, nil)
	srv.dnsPort = fmt.Sprint(upstream.Port)
	relay := startServer(t, srv)

	// 手机把 DNS 指向虚拟网关 10.66.0.1:53，中继应改写到上游。
	hdr := protocol.NewHeader(protocol.ProtoUDP, net.ParseIP("10.66.0.1"), 53)
	conn := handshake(t, relay, hdr)
	defer conn.Close()

	payload := []byte("query-payload")
	if err := protocol.WriteFrame(conn, payload); err != nil {
		t.Fatalf("发送帧失败: %v", err)
	}
	buf := make([]byte, 65535)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	got, err := protocol.ReadFrame(conn, buf)
	if err != nil {
		t.Fatalf("接收帧失败: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("DNS 改写后回包不一致: %q", got)
	}
}

// TestUDPDNSRewriteAnyTarget 覆盖 root 模式：手机把 DNS 指向运营商/路由器
// 地址（电脑侧根本不可达），打开 SetRewriteAllDNS 后仍要改发上游。
func TestUDPDNSRewriteAnyTarget(t *testing.T) {
	upstream := udpEchoServer(t)
	srv := NewServer(upstream.IP.String(), "10.66.0.1", false, nil)
	srv.dnsPort = fmt.Sprint(upstream.Port)
	srv.SetRewriteAllDNS(true)
	relay := startServer(t, srv)

	// 目标不是虚拟网关，而是物理网络下发的私有地址。
	hdr := protocol.NewHeader(protocol.ProtoUDP, net.ParseIP("192.168.1.1"), 53)
	conn := handshake(t, relay, hdr)
	defer conn.Close()

	payload := []byte("query-payload")
	if err := protocol.WriteFrame(conn, payload); err != nil {
		t.Fatalf("发送帧失败: %v", err)
	}
	buf := make([]byte, 65535)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	got, err := protocol.ReadFrame(conn, buf)
	if err != nil {
		t.Fatalf("接收帧失败: %v（DNS 没有被改发上游）", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("DNS 改写后回包不一致: %q", got)
	}
}

// TestDNSRewriteOffByDefault 确认默认不碰非虚拟网关的 53 端口流量：
// 不然手机直连公网 DNS 也会被强行改写，配置了特定 DNS 的用户会莫名失效。
func TestDNSRewriteOffByDefault(t *testing.T) {
	srv := NewServer("223.5.5.5", "10.66.0.1", false, nil)
	hdr := protocol.NewHeader(protocol.ProtoUDP, net.ParseIP("192.168.1.1"), 53)
	if srv.shouldRewriteDNS(&hdr) {
		t.Error("默认不应改写非虚拟网关目标的 DNS")
	}
	srv.SetRewriteAllDNS(true)
	if !srv.shouldRewriteDNS(&hdr) {
		t.Error("打开 SetRewriteAllDNS 后应当改写")
	}
	// 没有上游 DNS 时改写没有意义，必须保持原目标。
	srv.upstreamDNS = ""
	if srv.shouldRewriteDNS(&hdr) {
		t.Error("没有上游 DNS 时不应改写")
	}
}

func TestRejectSelfLoop(t *testing.T) {
	srv := NewServer("223.5.5.5", "", false, nil)
	relay := startServer(t, srv)
	host, portStr, _ := net.SplitHostPort(relay)
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	// 目标是中继自己，必须拒绝，否则会无限回环。
	hdr := protocol.NewHeader(protocol.ProtoTCP, net.ParseIP(host), uint16(port))
	c, err := net.Dial("tcp", relay)
	if err != nil {
		t.Fatalf("连接中继失败: %v", err)
	}
	defer c.Close()
	if _, err := c.Write(hdr.Encode()); err != nil {
		t.Fatalf("写握手失败: %v", err)
	}
	var st [1]byte
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(c, st[:]); err != nil {
		t.Fatalf("读应答失败: %v", err)
	}
	if st[0] != protocol.StatusRefused {
		t.Fatalf("期望拒绝回环，实际状态 %d", st[0])
	}
}

func TestRejectsBadMagic(t *testing.T) {
	relay := startServer(t, NewServer("223.5.5.5", "", false, nil))
	c, err := net.Dial("tcp", relay)
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	defer c.Close()
	_, _ = c.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	var b [1]byte
	// 服务端应直接关闭连接，读到 EOF 或错误都算通过。
	if _, err := c.Read(b[:]); err == nil {
		t.Fatal("非法握手不应收到任何应答")
	}
}

// fakeUpstream 起一个只记录 CONNECT 目标并回显数据的假 HTTP 代理。
func fakeUpstream(t *testing.T) (string, chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("启动假上游失败: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	lines := make(chan string, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				line, err := br.ReadString('\n')
				if err != nil {
					return
				}
				lines <- strings.TrimSpace(line)
				for {
					l, err := br.ReadString('\n')
					if err != nil {
						return
					}
					if l == "\r\n" || l == "\n" {
						break
					}
				}
				if _, err := c.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
					return
				}
				_, _ = io.Copy(c, br)
			}()
		}
	}()
	return ln.Addr().String(), lines
}

// clientHello 构造一个只包含 SNI 的最小 TLS ClientHello。
func clientHello(host string) []byte {
	name := []byte(host)
	sni := make([]byte, 0, 5+len(name))
	sni = append(sni, 0, byte(len(name)+3)) // server_name_list length
	sni = append(sni, 0)                    // name_type = host_name
	sni = append(sni, byte(len(name)>>8), byte(len(name)))
	sni = append(sni, name...)

	ext := make([]byte, 0, 4+len(sni))
	ext = append(ext, 0, 0) // extension type = server_name
	ext = append(ext, byte(len(sni)>>8), byte(len(sni)))
	ext = append(ext, sni...)

	body := []byte{0x03, 0x03}
	body = append(body, make([]byte, 32)...) // random
	body = append(body, 0)                   // session id length
	body = append(body, 0, 2, 0x13, 0x01)    // cipher suites
	body = append(body, 1, 0)                // compression methods
	body = append(body, byte(len(ext)>>8), byte(len(ext)))
	body = append(body, ext...)

	hs := []byte{0x01, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}
	hs = append(hs, body...)

	rec := []byte{0x16, 0x03, 0x01, byte(len(hs) >> 8), byte(len(hs))}
	return append(rec, hs...)
}

func TestUpstreamUsesTLSSNI(t *testing.T) {
	up, lines := fakeUpstream(t)
	srv := NewServer("223.5.5.5", "", false, nil)
	srv.SetUpstream(up)
	relay := startServer(t, srv)

	// 目标 IP 故意写成 127.0.0.1，真正的域名只能来自 SNI。
	conn := handshake(t, relay, protocol.NewHeader(protocol.ProtoTCP, net.ParseIP("127.0.0.1"), 443))
	defer conn.Close()

	hello := clientHello("www.example.com")
	if _, err := conn.Write(hello); err != nil {
		t.Fatalf("发送 ClientHello 失败: %v", err)
	}
	got := make([]byte, len(hello))
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("回显失败: %v", err)
	}
	if !bytes.Equal(got, hello) {
		t.Fatal("首包被改动，原样转发失败")
	}

	select {
	case line := <-lines:
		if !strings.HasPrefix(line, "CONNECT www.example.com:443 ") {
			t.Fatalf("上游收到 %q，期望按 SNI 域名连接", line)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("上游没有收到 CONNECT")
	}
}

func TestUpstreamUsesHTTPHost(t *testing.T) {
	// 广告过滤器（实测 AdGuard 的 WFP 驱动）会劫持回环上的明文 HTTP：
	// 对端只收到 1 个字节，发送方拿回一个 502 拦截页。
	// 这种机器上「原样回显」根本不可能成立，跳过而不是误报失败。
	if !loopback.HTTPLoopbackIntact() {
		t.Skip("本机 127.0.0.1 上的明文 HTTP 会被过滤驱动改写，跳过")
	}
	up, lines := fakeUpstream(t)
	srv := NewServer("223.5.5.5", "", false, nil)
	srv.SetUpstream(up)
	relay := startServer(t, srv)

	conn := handshake(t, relay, protocol.NewHeader(protocol.ProtoTCP, net.ParseIP("127.0.0.1"), 80))
	defer conn.Close()

	req := []byte("GET / HTTP/1.1\r\nHost: example.org\r\nConnection: close\r\n\r\n")
	if _, err := conn.Write(req); err != nil {
		t.Fatalf("发送请求失败: %v", err)
	}
	got := make([]byte, len(req))
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("回显失败: %v", err)
	}
	if !bytes.Equal(got, req) {
		t.Fatal("首包被改动，原样转发失败")
	}

	select {
	case line := <-lines:
		if !strings.HasPrefix(line, "CONNECT example.org:80 ") {
			t.Fatalf("上游收到 %q，期望按 Host 域名连接", line)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("上游没有收到 CONNECT")
	}
}

func TestSniffTLSSNI(t *testing.T) {
	if got := sniffTLSSNI(clientHello("a.example")); got != "a.example" {
		t.Fatalf("SNI 解析失败: %q", got)
	}
	if got := sniffTLSSNI(clientHello("a.example")[:20]); got != "" {
		t.Fatalf("不完整 ClientHello 不应解析出域名: %q", got)
	}
}

func TestSniffHTTPHost(t *testing.T) {
	req := []byte("POST /x HTTP/1.1\r\nUser-Agent: t\r\nHost: example.net:8080\r\n\r\nbody")
	if got := sniffHTTPHost(req); got != "example.net" {
		t.Fatalf("Host 解析失败: %q", got)
	}
	if got := sniffHTTPHost([]byte("POST /x HTTP/1.1\r\nHost: partial")); got != "" {
		t.Fatalf("不完整请求头不应解析: %q", got)
	}
}

func TestStatsUpdateDuringStream(t *testing.T) {
	echo := tcpEchoServer(t)
	srv := NewServer("223.5.5.5", "", false, nil)
	relay := startServer(t, srv)

	conn := handshake(t, relay, protocol.NewHeader(protocol.ProtoTCP, echo.IP, uint16(echo.Port)))
	defer conn.Close()

	payload := []byte("count-while-open")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("发送失败: %v", err)
	}
	got := make([]byte, len(payload))
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("接收失败: %v", err)
	}

	// 连接仍然开着，统计就应该已经增长；等连接关闭才计数会让界面一直显示 0。
	time.Sleep(50 * time.Millisecond)
	_, _, up, down, _ := srv.Stats()
	if up == 0 || down == 0 {
		t.Fatalf("长连接期间统计未更新: up=%d down=%d", up, down)
	}
	tcpActive, udpActive := srv.ProtocolActive()
	if tcpActive != 1 || udpActive != 0 {
		t.Fatalf("TCP 连接期间协议活跃数异常: tcp=%d udp=%d", tcpActive, udpActive)
	}
}

// dnsTestQuery 构造一条最小 DNS 查询。
func dnsTestQuery(name string, qtype uint16) []byte {
	var b bytes.Buffer
	b.Write([]byte{0x12, 0x34, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
	for _, p := range strings.Split(name, ".") {
		b.WriteByte(byte(len(p)))
		b.WriteString(p)
	}
	b.WriteByte(0)
	var tail [4]byte
	binary.BigEndian.PutUint16(tail[:2], qtype)
	binary.BigEndian.PutUint16(tail[2:], 1)
	b.Write(tail[:])
	return b.Bytes()
}

func TestIsAAAAQuery(t *testing.T) {
	if !isAAAAQuery(dnsTestQuery("www.google.com", 28)) {
		t.Fatal("AAAA 查询未被识别")
	}
	if isAAAAQuery(dnsTestQuery("www.google.com", 1)) {
		t.Fatal("A 查询被误判为 AAAA")
	}
	if isAAAAQuery(nil) || isAAAAQuery([]byte{1, 2, 3}) {
		t.Fatal("畸形报文不应被识别")
	}
}

func TestDNSNoData(t *testing.T) {
	q := dnsTestQuery("www.google.com", 28)
	resp := dnsNoData(q)
	if resp == nil {
		t.Fatal("AAAA 应返回 NODATA")
	}
	if resp[2]&0x80 == 0 {
		t.Fatal("响应缺少 QR 位")
	}
	if binary.BigEndian.Uint16(resp[4:6]) != 1 {
		t.Fatal("QDCOUNT 应为 1")
	}
	if binary.BigEndian.Uint16(resp[6:8]) != 0 {
		t.Fatal("ANCOUNT 应为 0")
	}
	if !bytes.Equal(resp[12:], q[12:]) {
		t.Fatal("问题段应原样保留")
	}
	if resp[0] != q[0] || resp[1] != q[1] {
		t.Fatal("事务 ID 应保留")
	}
	if got := dnsError(q, 2); got == nil || got[3]&0x0f != 2 {
		t.Fatal("SERVFAIL rcode 不正确")
	}
}

// TestCloseReleasesPort 验证 Close 同步释放端口。
//
// 会话 Stop 只靠 cancel 时，Serve 里那个「ctx 取消 → ln.Close」的 goroutine
// 还没被调度，端口就还占着：用户点「停止」再点「启动」会拿到
// 「端口被占用」。Close 必须让端口在返回时就可复用。
func TestCloseReleasesPort(t *testing.T) {
	srv := NewServer("", "198.18.0.1", false, logs.New())
	addr := startServer(t, srv)

	// Serve 是在 goroutine 里登记 listener 的，等它登记完再关。
	deadline := time.Now().Add(time.Second)
	for srv.Addr() == "" {
		if time.Now().After(deadline) {
			t.Fatal("Serve 没有登记监听地址")
		}
		time.Sleep(time.Millisecond)
	}

	if err := srv.Close(); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}

	// 关完立刻重听同一端口：中间不能有任何等待。
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("Close 返回后端口仍被占用: %v", err)
	}
	_ = ln.Close()

	// 重复关闭要幂等：Stop 可能被连点。
	if err := srv.Close(); err != nil {
		t.Errorf("重复关闭应当无错误，得到 %v", err)
	}
}
