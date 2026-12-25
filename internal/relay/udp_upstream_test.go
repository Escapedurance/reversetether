package relay

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/Escapedurance/reversetether/internal/loopback"
	"github.com/Escapedurance/reversetether/internal/protocol"
)

// fakeSOCKSUDP 是最简 SOCKS5 UDP 服务端：接受 UDP ASSOCIATE，并把收到的
// 数据报原样回显（保持 SOCKS5 头不变），用来验证中继的上游 UDP 通路。
type fakeSOCKSUDP struct {
	addr      string
	refuse    bool
	blackhole bool

	mu   sync.Mutex
	seen []string // 收到的目标地址（ATYP + ADDR + PORT 原文）
}

func newFakeSOCKSUDP(t *testing.T, refuse bool) *fakeSOCKSUDP {
	return newFakeSOCKSUDPWithOpts(t, refuse, false)
}

func newFakeSOCKSUDPWithOpts(t *testing.T, refuse, blackhole bool) *fakeSOCKSUDP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("假代理监听失败: %v", err)
	}
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		ln.Close()
		t.Fatalf("假代理 UDP 监听失败: %v", err)
	}
	f := &fakeSOCKSUDP{addr: ln.Addr().String(), refuse: refuse, blackhole: blackhole}

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serveCtrl(c, pc.LocalAddr().(*net.UDPAddr))
		}
	}()
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if n >= 4 {
				// 只记录「地址头」部分（ATYP + ADDR + PORT），不含载荷。
				end := -1
				switch buf[3] {
				case socksAtypIPv4:
					end = 4 + 4 + 2
				case socksAtypIPv6:
					end = 4 + 16 + 2
				case socksAtypDomain:
					if n >= 5 {
						end = 4 + 1 + int(buf[4]) + 2
					}
				}
				if end > 0 && end <= n {
					f.record(string(buf[3:end]))
				}
			}
			if !f.blackhole {
				_, _ = pc.WriteTo(buf[:n], from)
			}
		}
	}()

	t.Cleanup(func() {
		ln.Close()
		pc.Close()
	})
	return f
}

func (f *fakeSOCKSUDP) record(target string) {
	f.mu.Lock()
	f.seen = append(f.seen, target)
	f.mu.Unlock()
}

func (f *fakeSOCKSUDP) targets() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.seen))
	copy(out, f.seen)
	return out
}

func (f *fakeSOCKSUDP) serveCtrl(c net.Conn, udpAddr *net.UDPAddr) {
	defer c.Close()
	greet := make([]byte, 3)
	if _, err := io.ReadFull(c, greet); err != nil {
		return
	}
	if _, err := c.Write([]byte{0x05, 0x00}); err != nil {
		return
	}
	req := make([]byte, 4)
	if _, err := io.ReadFull(c, req); err != nil {
		return
	}
	if req[1] != socksCmdUDPAssociate {
		_, _ = c.Write([]byte{0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	// 消耗掉请求里的地址字段（客户端发的是 0.0.0.0:0）。
	var addrLen int
	switch req[3] {
	case socksAtypIPv4:
		addrLen = 4
	case socksAtypIPv6:
		addrLen = 16
	case socksAtypDomain:
		l := make([]byte, 1)
		if _, err := io.ReadFull(c, l); err != nil {
			return
		}
		addrLen = int(l[0])
	}
	if _, err := io.ReadFull(c, make([]byte, addrLen+2)); err != nil {
		return
	}

	if f.refuse {
		_, _ = c.Write([]byte{0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}

	rep := []byte{0x05, 0x00, 0x00, 0x01}
	rep = append(rep, udpAddr.IP.To4()...)
	port := make([]byte, 2)
	binary.BigEndian.PutUint16(port, uint16(udpAddr.Port))
	rep = append(rep, port...)
	if _, err := c.Write(rep); err != nil {
		return
	}
	// 控制连接必须保持打开，关掉代理就撤销中继地址。
	_, _ = io.Copy(io.Discard, c)
}

func TestDialUDPSOCKS5RoundTrip(t *testing.T) {
	if !loopback.UDPLoopbackSupported() {
		t.Skip("本机 UDP 回环不通，跳过")
	}
	fake := newFakeSOCKSUDP(t, false)
	conn, err := dialUDPSOCKS5(fake.addr, "203.0.113.7:443", 3*time.Second)
	if err != nil {
		t.Fatalf("建立 UDP 关联失败: %v", err)
	}
	defer conn.Close()

	payload := []byte("quic-initial")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("写数据报失败: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 2048)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("读数据报失败: %v", err)
	}
	if !bytes.Equal(buf[:n], payload) {
		t.Fatalf("回显不一致: 期望 %q 实际 %q", payload, buf[:n])
	}

	targets := fake.targets()
	if len(targets) == 0 {
		t.Fatal("假代理没有收到数据报")
	}
	// 报文头必须携带目标 IPv4 与端口，代理才能按目标转发。
	want := append([]byte{0x01}, net.ParseIP("203.0.113.7").To4()...)
	want = append(want, 0x01, 0xbb)
	if targets[0] != string(want) {
		t.Fatalf("数据报目标不对: % x vs % x", []byte(targets[0]), want)
	}
}

// TestProxyUDPViaUpstream 证明 UDP 流会经上游代理转发：
// 目标故意选不可路由的 TEST-NET 地址，直连不可能回包。
func TestProxyUDPViaUpstream(t *testing.T) {
	if !loopback.UDPLoopbackSupported() {
		t.Skip("本机 UDP 回环不通，跳过")
	}
	fake := newFakeSOCKSUDP(t, false)
	srv := NewServer("223.5.5.5", "", false, nil)
	srv.SetUpstream(fake.addr)
	relay := startServer(t, srv)

	conn := handshake(t, relay, protocol.NewHeader(protocol.ProtoUDP, net.ParseIP("203.0.113.7"), 8443))
	defer conn.Close()

	payload := []byte("udp-via-upstream")
	if err := protocol.WriteFrame(conn, payload); err != nil {
		t.Fatalf("发送帧失败: %v", err)
	}
	buf := make([]byte, 2048)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	got, err := protocol.ReadFrame(conn, buf)
	if err != nil {
		t.Fatalf("UDP 没有经上游代理回包: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("回包不一致: %q", got)
	}
}

// TestProxyUDPFallbackWhenUpstreamRefuses 覆盖「代理不支持 UDP」：
// 必须退回直连，而不是整条流失效。
func TestProxyUDPFallbackWhenUpstreamRefuses(t *testing.T) {
	if !loopback.UDPLoopbackSupported() {
		t.Skip("本机 UDP 回环不通，跳过")
	}
	echo := udpEchoServer(t)
	fake := newFakeSOCKSUDP(t, true)
	srv := NewServer("223.5.5.5", "", false, nil)
	srv.SetUpstream(fake.addr)
	relay := startServer(t, srv)

	conn := handshake(t, relay, protocol.NewHeader(protocol.ProtoUDP, echo.IP, uint16(echo.Port)))
	defer conn.Close()

	payload := []byte("fallback-direct")
	if err := protocol.WriteFrame(conn, payload); err != nil {
		t.Fatalf("发送帧失败: %v", err)
	}
	buf := make([]byte, 2048)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	got, err := protocol.ReadFrame(conn, buf)
	if err != nil {
		t.Fatalf("退回直连后仍无回包: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("回包不一致: %q", got)
	}
}

func TestProxyUDPBlocksQUICByDefault(t *testing.T) {
	srv := NewServer("223.5.5.5", "", false, nil)
	relay := startServer(t, srv)

	conn, err := net.DialTimeout("tcp", relay, 3*time.Second)
	if err != nil {
		t.Fatalf("连接中继失败: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	hdr := protocol.NewHeader(protocol.ProtoUDP, net.ParseIP("203.0.113.7"), 443)
	if _, err := conn.Write(hdr.Encode()); err != nil {
		t.Fatalf("写握手头失败: %v", err)
	}
	var status [1]byte
	if _, err := io.ReadFull(conn, status[:]); err != nil {
		t.Fatalf("读握手状态失败: %v", err)
	}
	if status[0] != protocol.StatusRefused {
		t.Fatalf("默认应拒绝 UDP 443，实际状态=%d", status[0])
	}
	if _, _, _, _, fail := srv.Stats(); fail != 0 {
		t.Fatalf("主动拒绝 QUIC 不应计入失败次数，实际=%d", fail)
	}
}

func TestProxyUDPAllowsQUICWhenEnabled(t *testing.T) {
	if !loopback.UDPLoopbackSupported() {
		t.Skip("本机 UDP 回环不通，跳过")
	}
	fake := newFakeSOCKSUDP(t, false)
	srv := NewServerWithOptions(Options{
		UpstreamDNS: "223.5.5.5",
		AllowQUIC:   true,
	})
	srv.SetUpstream(fake.addr)
	relay := startServer(t, srv)

	conn := handshake(t, relay, protocol.NewHeader(protocol.ProtoUDP, net.ParseIP("203.0.113.7"), 443))
	defer conn.Close()

	payload := []byte("quic-allowed")
	if err := protocol.WriteFrame(conn, payload); err != nil {
		t.Fatalf("发送帧失败: %v", err)
	}
	buf := make([]byte, 2048)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	got, err := protocol.ReadFrame(conn, buf)
	if err != nil {
		t.Fatalf("允许 QUIC 后未收到回包: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("回包不一致: %q", got)
	}
}

// TestProxyUDPFallbackWhenUpstreamBlackholes 覆盖「代理接受 UDP ASSOCIATE 但静默丢包」：
// 探测超时后必须自动退回直连，避免国内游戏 KCP/UDP 掉进黑洞。
func TestProxyUDPFallbackWhenUpstreamBlackholes(t *testing.T) {
	if !loopback.UDPLoopbackSupported() {
		t.Skip("本机 UDP 回环不通，跳过")
	}
	echo := udpEchoServer(t)
	fake := newFakeSOCKSUDPWithOpts(t, false, true)
	srv := NewServer("223.5.5.5", "", false, nil)
	srv.SetUpstream(fake.addr)
	relay := startServer(t, srv)

	// 先触发一次公开地址探测，确认黑洞代理会被识别并缓存为不可用。
	if srv.isUpstreamUDPWorking(fake.addr) {
		t.Fatal("黑洞 UDP 代理不应通过探测")
	}

	conn := handshake(t, relay, protocol.NewHeader(protocol.ProtoUDP, echo.IP, uint16(echo.Port)))
	defer conn.Close()

	payload := []byte("fallback-from-blackhole")
	if err := protocol.WriteFrame(conn, payload); err != nil {
		t.Fatalf("发送帧失败: %v", err)
	}
	buf := make([]byte, 2048)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	got, err := protocol.ReadFrame(conn, buf)
	if err != nil {
		t.Fatalf("黑洞代理退回直连后仍无回包: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("回包不一致: %q", got)
	}
}
