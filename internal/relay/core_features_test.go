package relay

import (
	"bufio"
	"encoding/base64"
	"io"
	"net"
	"strings"
	"testing"
)

func TestParseAndSanitizeUpstreamAddr(t *testing.T) {
	cases := []struct {
		raw      string
		scheme   string
		hostPort string
		user     string
		pass     string
		display  string
		wantErr  bool
	}{
		{raw: "127.0.0.1:7890", scheme: "http", hostPort: "127.0.0.1:7890", display: "127.0.0.1:7890"},
		{raw: "http://alice:s3cr3t@127.0.0.1:7890", scheme: "http", hostPort: "127.0.0.1:7890", user: "alice", pass: "s3cr3t", display: "http://alice:***@127.0.0.1:7890"},
		{raw: "socks5://bob:pwd@127.0.0.1:1080", scheme: "socks5", hostPort: "127.0.0.1:1080", user: "bob", pass: "pwd", display: "socks5://bob:***@127.0.0.1:1080"},
		{raw: "socks5h://127.0.0.1:1080", scheme: "socks5", hostPort: "127.0.0.1:1080", display: "socks5://127.0.0.1:1080"},
		{raw: "ftp://127.0.0.1:21", wantErr: true},
		{raw: "127.0.0.1:99999", wantErr: true},
		{raw: "badhost", wantErr: true},
	}

	for _, tc := range cases {
		spec, err := ParseUpstreamAddr(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("ParseUpstreamAddr(%q) 预期失败，实际成功: %+v", tc.raw, spec)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ParseUpstreamAddr(%q) 意外失败: %v", tc.raw, err)
		}
		if spec.Scheme != tc.scheme || spec.HostPort != tc.hostPort || spec.Username != tc.user || spec.Password != tc.pass {
			t.Fatalf("ParseUpstreamAddr(%q) = %+v, want scheme=%s host=%s user=%s", tc.raw, spec, tc.scheme, tc.hostPort, tc.user)
		}
		if got := SanitizeUpstreamAddr(tc.raw); got != tc.display {
			t.Fatalf("SanitizeUpstreamAddr(%q) = %q, want %q", tc.raw, got, tc.display)
		}
	}
}

func TestDialHTTPConnectWithBasicAuth(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("u1:p2"))
	errCh := make(chan error, 1)
	go func() {
		c, acceptErr := ln.Accept()
		if acceptErr != nil {
			errCh <- acceptErr
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		var gotAuth string
		for {
			line, rerr := br.ReadString('\n')
			if rerr != nil {
				errCh <- rerr
				return
			}
			if strings.HasPrefix(line, "Proxy-Authorization:") {
				gotAuth = strings.TrimSpace(strings.TrimPrefix(line, "Proxy-Authorization:"))
			}
			if line == "\r\n" {
				break
			}
		}
		if gotAuth != wantAuth {
			_, _ = io.WriteString(c, "HTTP/1.1 407 Proxy Auth Required\r\n\r\n")
			errCh <- io.ErrUnexpectedEOF
			return
		}
		_, _ = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
		_, _ = io.WriteString(c, "pong")
		errCh <- nil
	}()

	srv := NewServer("", "", false, nil)
	srv.SetUpstream("http://u1:p2@" + ln.Addr().String())
	conn, err := srv.dial("example.com:443")
	if err != nil {
		t.Fatalf("dial 失败: %v", err)
	}
	defer conn.Close()

	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("读取响应失败: %v", err)
	}
	if string(buf) != "pong" {
		t.Fatalf("响应 = %q, want pong", string(buf))
	}
	if serr := <-errCh; serr != nil {
		t.Fatalf("模拟代理端错误: %v", serr)
	}
}

func TestDialSOCKS5WithUsernamePasswordAuth(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	errCh := make(chan error, 1)
	go func() {
		c, acceptErr := ln.Accept()
		if acceptErr != nil {
			errCh <- acceptErr
			return
		}
		defer c.Close()

		// 1. 读协商头（VER=5, NMETHODS=2, [0x00, 0x02]）
		hdr := make([]byte, 4)
		if _, err := io.ReadFull(c, hdr); err != nil {
			errCh <- err
			return
		}
		// 选择用户名密码认证 0x02
		_, _ = c.Write([]byte{0x05, 0x02})

		// 2. 读 RFC 1929 认证请求
		var verUlen [2]byte
		if _, err := io.ReadFull(c, verUlen[:]); err != nil {
			errCh <- err
			return
		}
		user := make([]byte, verUlen[1])
		if _, err := io.ReadFull(c, user); err != nil {
			errCh <- err
			return
		}
		var plen [1]byte
		if _, err := io.ReadFull(c, plen[:]); err != nil {
			errCh <- err
			return
		}
		pass := make([]byte, plen[0])
		if _, err := io.ReadFull(c, pass); err != nil {
			errCh <- err
			return
		}
		if string(user) != "alice" || string(pass) != "secret" {
			_, _ = c.Write([]byte{0x01, 0x01})
			errCh <- io.ErrUnexpectedEOF
			return
		}
		_, _ = c.Write([]byte{0x01, 0x00})

		// 3. 读 CONNECT 请求头
		var reqHead [4]byte
		if _, err := io.ReadFull(c, reqHead[:]); err != nil {
			errCh <- err
			return
		}
		if reqHead[3] == socksAtypDomain {
			var dlen [1]byte
			_, _ = io.ReadFull(c, dlen[:])
			rest := make([]byte, int(dlen[0])+2)
			_, _ = io.ReadFull(c, rest)
		}
		// 返回成功应答
		_, _ = c.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0x00, 0x50})
		_, _ = io.WriteString(c, "ok")
		errCh <- nil
	}()

	srv := NewServer("", "", false, nil)
	srv.SetUpstream("socks5://alice:secret@" + ln.Addr().String())
	conn, err := srv.dial("example.com:443")
	if err != nil {
		t.Fatalf("dial SOCKS5 失败: %v", err)
	}
	defer conn.Close()

	buf := make([]byte, 2)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("读回包失败: %v", err)
	}
	if string(buf) != "ok" {
		t.Fatalf("响应 = %q, want ok", string(buf))
	}
	if serr := <-errCh; serr != nil {
		t.Fatalf("模拟 SOCKS5 错误: %v", serr)
	}
}

func TestGeoIPCNAndIPv6QType(t *testing.T) {
	cnIPs := []string{"223.5.5.5", "119.29.29.29", "114.114.114.114", "47.96.1.1", "43.132.1.1"}
	for _, s := range cnIPs {
		if !isGeoIPCN(net.ParseIP(s)) {
			t.Errorf("isGeoIPCN(%s) = false, want true", s)
		}
	}
	foreignIPs := []string{"8.8.8.8", "1.1.1.1", "142.250.190.46", "151.101.1.69"}
	for _, s := range foreignIPs {
		if isGeoIPCN(net.ParseIP(s)) {
			t.Errorf("isGeoIPCN(%s) = true, want false", s)
		}
	}

	if !shouldBlockQType(dnsTypeAAAA, false, false) {
		t.Errorf("默认关闭 IPv6 时应拦截 AAAA")
	}
	if shouldBlockQType(dnsTypeAAAA, false, true) {
		t.Errorf("开启 IPv6 时应放行 AAAA")
	}
	if !shouldBlockQType(dnsTypeHTTPS, false, true) {
		t.Errorf("关闭 QUIC 时即使开启 IPv6 仍应拦截 HTTPS 记录")
	}
}
