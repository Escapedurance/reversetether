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
