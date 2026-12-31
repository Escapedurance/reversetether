package relay

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/Escapedurance/reversetether/internal/logs"
	"github.com/Escapedurance/reversetether/internal/protocol"
)

func TestRelaySecureAuthEnforced(t *testing.T) {
	// 启动一个本地回显目标服务器
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	echoAddr := echoLn.Addr().(*net.TCPAddr)

	key, err := protocol.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	wrongKey, _ := protocol.GenerateKey()

	srv := NewServer("", "", false, nil)
	srv.SetAuthKey(key, true)

	relayLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen relay: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx, relayLn) }()
	defer srv.Close()

	relayAddr := relayLn.Addr().String()
	hdr := protocol.NewHeader(protocol.ProtoTCP, echoAddr.IP, uint16(echoAddr.Port))

	// 1. 未认证的明文 RVTP 连接必须被拒绝
	plainConn, err := net.DialTimeout("tcp", relayAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial plain: %v", err)
	}
	_ = plainConn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = plainConn.Write(hdr.Encode())
	var st [1]byte
	if _, err := io.ReadFull(plainConn, st[:]); err == nil {
		t.Fatalf("明文连接应被拒绝，却收到了状态字节 %d", st[0])
	}
	plainConn.Close()

	// 2. 错误密钥的加密连接必须被拒绝
	badConn, err := net.DialTimeout("tcp", relayAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial bad key: %v", err)
	}
	_ = badConn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := protocol.ClientSecureHandshake(badConn, wrongKey, hdr); err == nil {
		t.Fatal("错误密钥连接应被拒绝，实际握手成功")
	}
	badConn.Close()

	// 3. 正确密钥的加密连接应成功并完成端到端加密回显
	okConn, err := net.DialTimeout("tcp", relayAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial ok: %v", err)
	}
	defer okConn.Close()
	_ = okConn.SetDeadline(time.Now().Add(3 * time.Second))
	secConn, status, err := protocol.ClientSecureHandshake(okConn, key, hdr)
	if err != nil {
		t.Fatalf("正确密钥握手失败: %v", err)
	}
	if status != protocol.StatusOK {
		t.Fatalf("status = %d, want %d", status, protocol.StatusOK)
	}
	msg := []byte("hello encrypted reverse tether")
	if _, err := secConn.Write(msg); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(secConn, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != string(msg) {
		t.Fatalf("echo = %q, want %q", got, msg)
	}
}

func TestRelayBlocksSniffedLocalhostHost(t *testing.T) {
	for _, h := range []string{"localhost", "LOCALHOST.", "sub.localhost", "ip6-localhost", "localhost.localdomain"} {
		req := []byte("GET /api/health HTTP/1.1\r\nHost: " + h + ":8787\r\n\r\n")
		if got := sniffHost(req); got != "" {
			t.Errorf("sniffHost(%q) = %q，期望拦截回环主机名", h, got)
		}
	}

	srv := NewServer("", "", false, nil)
	srv.SetBlockedPort(8787)
	if !srv.isBlockedHostPort("localhost", 8787) {
		t.Error("期望拦截 localhost:8787")
	}
	if !srv.isBlockedHostPort("127.0.0.1", 8787) {
		t.Error("期望拦截 127.0.0.1:8787")
	}
	if srv.isBlockedHostPort("example.com", 8787) {
		t.Error("不应误拦普通域名 example.com:8787")
	}
}

func TestRelaySecureMuxTrunkAndRejectPlainMux(t *testing.T) {
	echo := tcpEchoServer(t)
	key, err := protocol.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	srv := NewServer("", "", false, nil)
	srv.SetAuthKey(key, true)
	relayAddr := startServer(t, srv)

	// 1. 强制认证模式下，未加密外层 RVTM 主干必须被拒绝
	plainMuxConn, err := net.DialTimeout("tcp", relayAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial plain mux: %v", err)
	}
	_ = plainMuxConn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = plainMuxConn.Write([]byte(protocol.MuxMagic + string(rune(protocol.MuxVersion))))
	var b [1]byte
	if _, err := plainMuxConn.Read(b[:]); err == nil {
		t.Fatal("未认证的明文 RVTM 主干应被直接关闭")
	}
	plainMuxConn.Close()

	// 2. RVTS 外层升级为加密 RVTM 主干后，内层逻辑流可完成端到端回显
	raw, err := net.DialTimeout("tcp", relayAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial secure mux: %v", err)
	}
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(3 * time.Second))
	muxHdr := protocol.NewHeader(protocol.ProtoMux, net.IPv4zero, 0)
	secTrunk, st, err := protocol.ClientSecureHandshake(raw, key, muxHdr)
	if err != nil || st != protocol.StatusOK {
		t.Fatalf("RVTS-over-RVTM 握手失败: status=%d err=%v", st, err)
	}
	_ = secTrunk.SetDeadline(time.Time{})

	sess, err := protocol.NewClientMux(secTrunk)
	if err != nil {
		t.Fatalf("NewClientMux: %v", err)
	}
	defer sess.Close()

	stream, err := sess.OpenStream()
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	defer stream.Close()

	hdr := protocol.NewHeader(protocol.ProtoTCP, echo.IP, uint16(echo.Port))
	if _, err := stream.Write(hdr.Encode()); err != nil {
		t.Fatalf("write inner RVTP header: %v", err)
	}
	var stBuf [1]byte
	if _, err := io.ReadFull(stream, stBuf[:]); err != nil {
		t.Fatalf("read inner status: %v", err)
	}
	if stBuf[0] != protocol.StatusOK {
		t.Fatalf("inner status = %d, want %d", stBuf[0], protocol.StatusOK)
	}
	msg := []byte("rvts-wrapped-rvtm-ok")
	if _, err := stream.Write(msg); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(stream, got); err != nil {
		t.Fatalf("read payload: %v", err)
	}
	if string(got) != string(msg) {
		t.Fatalf("echo = %q, want %q", got, msg)
	}
}

func TestRelayBlockLoopbackSSRF(t *testing.T) {
	echo := tcpEchoServer(t)
	srv := NewServerWithOptions(Options{BlockLoopback: true})
	relayAddr := startServer(t, srv)

	c, err := net.DialTimeout("tcp", relayAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial relay: %v", err)
	}
	defer c.Close()
	hdr := protocol.NewHeader(protocol.ProtoTCP, echo.IP, uint16(echo.Port))
	if _, err := c.Write(hdr.Encode()); err != nil {
		t.Fatalf("write header: %v", err)
	}
	var st [1]byte
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(c, st[:]); err != nil {
		t.Fatalf("read status: %v", err)
	}
	if st[0] != protocol.StatusRefused {
		t.Fatalf("BlockLoopback=true 时应拒绝访问 127.0.0.1，实际状态=%d", st[0])
	}
	if !srv.isBlockedHostPort("127.0.0.1", 5432) {
		t.Error("BlockLoopback=true 时应拦截任意回环端口")
	}
}

func TestRelayMaxStreamsLimit(t *testing.T) {
	echo := tcpEchoServer(t)
	srv := NewServerWithOptions(Options{MaxStreams: 1})
	relayAddr := startServer(t, srv)

	hdr := protocol.NewHeader(protocol.ProtoTCP, echo.IP, uint16(echo.Port))
	c1 := handshake(t, relayAddr, hdr)
	defer c1.Close()

	// 第 2 条并发流超出 MaxStreams=1 上限，应立即被拒绝
	c2, err := net.DialTimeout("tcp", relayAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial c2: %v", err)
	}
	defer c2.Close()
	if _, err := c2.Write(hdr.Encode()); err != nil {
		t.Fatalf("write c2 header: %v", err)
	}
	var st [1]byte
	_ = c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(c2, st[:]); err != nil {
		t.Fatalf("read c2 status: %v", err)
	}
	if st[0] != protocol.StatusRefused {
		t.Fatalf("超出 MaxStreams 时应返回 StatusRefused，实际=%d", st[0])
	}
}

func TestRelayAuthRejectLogRateLimit(t *testing.T) {
	hub := logs.New()
	srv := NewServerWithOptions(Options{Verbose: true, Hub: hub})
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 60000}

	for i := 0; i < 20; i++ {
		srv.logAuthReject("拒绝未认证的明文复用连接", addr, protocol.ErrPlainBlocked)
	}
	entries := hub.Since(time.Time{})
	if len(entries) != tcpFailLogBurst {
		t.Fatalf("10 秒窗口内应只记录 %d 条拒绝日志，实际=%d", tcpFailLogBurst, len(entries))
	}
	if entries[0].Level != "warn" {
		t.Fatalf("首条拒绝日志应为 warn 提示，实际=%s", entries[0].Level)
	}
}
