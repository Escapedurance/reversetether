package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/Escapedurance/reversetether/legacy/protocol"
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
	relay := startServer(t, NewServer("223.5.5.5", "", false))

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
	relay := startServer(t, NewServer("223.5.5.5", "", false))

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
	relay := startServer(t, NewServer("223.5.5.5", "", false))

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
}

func TestUDPDNSRewrite(t *testing.T) {
	upstream := udpEchoServer(t)
	srv := NewServer(upstream.IP.String(), "10.66.0.1", false)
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

func TestRejectSelfLoop(t *testing.T) {
	srv := NewServer("223.5.5.5", "", false)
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
	relay := startServer(t, NewServer("223.5.5.5", "", false))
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
