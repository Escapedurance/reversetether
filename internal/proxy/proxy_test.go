package proxy

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

// echoServer 起一个回显服务器，用来验证代理确实把流量转到了目标。
func echoServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "hello %s", r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// newTestServer 起一个代理实例，返回其 HTTP 代理地址。
func newTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	s := New(nil)
	if err := s.ListenHTTP("127.0.0.1:0"); err != nil {
		t.Fatalf("启动 HTTP 代理失败: %v", err)
	}
	t.Cleanup(s.Close)
	return s, "http://" + s.HTTPAddr()
}

// TestProxyForwardsPlainHTTP 验证普通 HTTP 请求能被代理转发到目标。
func TestProxyForwardsPlainHTTP(t *testing.T) {
	target := echoServer(t)
	srv, proxyURL := newTestServer(t)

	client := &http.Client{
		Transport: &http.Transport{
			Proxy: func(*http.Request) (*url.URL, error) {
				return url.Parse(proxyURL)
			},
		},
		Timeout: 10 * time.Second,
	}

	resp, err := client.Get(target.URL + "/world")
	if err != nil {
		t.Fatalf("通过代理请求失败: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d, 期望 200", resp.StatusCode)
	}
	if string(body) != "hello /world" {
		t.Fatalf("响应体 = %q, 期望 %q", body, "hello /world")
	}

	st := srv.Stats()
	if st.HTTPConns == 0 {
		t.Fatal("HTTP 连接计数没有增长")
	}
	if st.BytesDown == 0 {
		t.Fatal("下行字节数没有增长")
	}
}

// TestProxyTunnelsCONNECT 验证 CONNECT 隧道可用（浏览器访问 HTTPS 走这条）。
func TestProxyTunnelsCONNECT(t *testing.T) {
	// 起一个明文 TCP 回显服务，CONNECT 后直接对话。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				io.Copy(c, c)
			}(c)
		}
	}()

	_, proxyURL := newTestServer(t)
	pu, _ := url.Parse(proxyURL)

	conn, err := net.Dial("tcp", pu.Host)
	if err != nil {
		t.Fatalf("连接代理失败: %v", err)
	}
	defer conn.Close()

	host := ln.Addr().String()
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", host, host); err != nil {
		t.Fatalf("发送 CONNECT 失败: %v", err)
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("读取 CONNECT 响应失败: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT 状态码 = %d, 期望 200", resp.StatusCode)
	}

	// 隧道内应能原样收发数据。
	payload := "ping-payload"
	if _, err := io.WriteString(conn, payload); err != nil {
		t.Fatalf("写入隧道失败: %v", err)
	}
	buf := make([]byte, len(payload))
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(br, buf); err != nil {
		t.Fatalf("读取隧道数据失败: %v", err)
	}
	if string(buf) != payload {
		t.Fatalf("隧道数据 = %q, 期望 %q", buf, payload)
	}
}

// TestSOCKS5Connect 验证 SOCKS5 代理能建立到目标的连接。
func TestSOCKS5Connect(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				io.Copy(c, c)
			}(c)
		}
	}()

	s := New(nil)
	if err := s.ListenSOCKS("127.0.0.1:0"); err != nil {
		t.Fatalf("启动 SOCKS5 代理失败: %v", err)
	}
	defer s.Close()

	conn, err := net.Dial("tcp", s.SOCKSAddr())
	if err != nil {
		t.Fatalf("连接 SOCKS5 代理失败: %v", err)
	}
	defer conn.Close()

	// 握手：VER=5, NMETHODS=1, METHOD=0（无认证）
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatalf("发送握手失败: %v", err)
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(conn, resp); err != nil {
		t.Fatalf("读取握手响应失败: %v", err)
	}
	if resp[0] != 0x05 || resp[1] != 0x00 {
		t.Fatalf("握手响应 = %v, 期望 [5 0]", resp)
	}

	// 请求：VER=5, CMD=1(CONNECT), RSV=0, ATYP=1(IPv4), ADDR, PORT
	addr := ln.Addr().(*net.TCPAddr)
	req := []byte{0x05, 0x01, 0x00, 0x01}
	req = append(req, addr.IP.To4()...)
	req = append(req, byte(addr.Port>>8), byte(addr.Port))
	if _, err := conn.Write(req); err != nil {
		t.Fatalf("发送连接请求失败: %v", err)
	}

	reply := make([]byte, 10)
	if _, err := io.ReadFull(conn, reply); err != nil {
		t.Fatalf("读取连接响应失败: %v", err)
	}
	if reply[1] != 0x00 {
		t.Fatalf("SOCKS5 响应码 = %d, 期望 0", reply[1])
	}

	// 隧道内应能原样收发。
	payload := "socks-payload"
	if _, err := io.WriteString(conn, payload); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	buf := make([]byte, len(payload))
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if string(buf) != payload {
		t.Fatalf("数据 = %q, 期望 %q", buf, payload)
	}

	if st := s.Stats(); st.SOCKSConns == 0 {
		t.Fatal("SOCKS5 连接计数没有增长")
	}
}
