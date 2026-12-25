package relay

import (
	"crypto/tls"
	"net"
	"testing"
	"time"
)

// clientHelloBytes 用 net.Pipe 捕获一份真实的 TLS ClientHello。
func clientHelloBytes(t *testing.T, serverName string) []byte {
	t.Helper()
	c1, c2 := net.Pipe()
	go func() {
		defer c1.Close()
		tc := tls.Client(c1, &tls.Config{ServerName: serverName, InsecureSkipVerify: true})
		_ = tc.Handshake()
	}()
	_ = c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 4096)
	n, err := c2.Read(buf)
	if err != nil {
		t.Fatalf("捕获 ClientHello 失败: %v", err)
	}
	c2.Close()
	return buf[:n]
}

func TestSniffRealClientHello(t *testing.T) {
	for _, name := range []string{
		"edith.xiaohongshu.com",
		"www.xiaohongshu.com",
		"fe.xiaohongshu.com",
	} {
		hello := clientHelloBytes(t, name)
		got := sniffHost(hello)
		t.Logf("%s: hello=%d 字节, sniff=%q", name, len(hello), got)
		if got != name {
			t.Errorf("sniffHost(%s) = %q, want %q", name, got, name)
		}
	}
}

func TestSniffPrefixFastExitForBinaryProtocol(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	payload := []byte{0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07}
	go func() {
		_, _ = c1.Write(payload)
		// 保持连接打开，模拟等待服务端回包的二进制协议（如游戏登录）。
		time.Sleep(2 * time.Second)
	}()

	start := time.Now()
	got := sniffPrefix(c2)
	elapsed := time.Since(start)

	if string(got) != string(payload) {
		t.Fatalf("sniffPrefix 返回 %x, 期望 %x", got, payload)
	}
	if elapsed >= 300*time.Millisecond {
		t.Fatalf("非 TLS/HTTP 协议不应等待 sniffWait 超时，实际耗时 %v", elapsed)
	}
}

func TestSniffPrefixFastExitForIPHostHTTPDNS(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	// 模拟国内 App 常用的腾讯/阿里 HTTPDNS（Host 为裸 IP）。
	req := []byte("GET /d?dn=api.example.com HTTP/1.1\r\nHost: 119.29.29.98\r\n\r\n")
	go func() {
		_, _ = c1.Write(req)
		time.Sleep(2 * time.Second)
	}()

	start := time.Now()
	got := sniffPrefix(c2)
	elapsed := time.Since(start)

	if string(got) != string(req) {
		t.Fatalf("sniffPrefix 返回 %q, 期望 %q", got, req)
	}
	if elapsed >= 300*time.Millisecond {
		t.Fatalf("完整 IP-Host HTTP 请求不应等待 sniffWait 超时，实际耗时 %v", elapsed)
	}
}

func TestSniffPrefixFastExitForNoSNITLS(t *testing.T) {
	hello := clientHelloBytes(t, "")
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	go func() {
		_, _ = c1.Write(hello)
		time.Sleep(2 * time.Second)
	}()

	start := time.Now()
	got := sniffPrefix(c2)
	elapsed := time.Since(start)

	if len(got) != len(hello) {
		t.Fatalf("sniffPrefix 返回 %d 字节, 期望 %d", len(got), len(hello))
	}
	if elapsed >= 300*time.Millisecond {
		t.Fatalf("无 SNI 的完整 TLS ClientHello 不应等待 sniffWait 超时，实际耗时 %v", elapsed)
	}
}
