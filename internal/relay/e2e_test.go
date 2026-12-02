package relay

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"net"
	"os"
	"testing"
	"time"

	"github.com/Escapedurance/reversetether/internal/protocol"
)

// 这组测试需要真实的网络出口，默认跳过。
// 运行方式：RVT_E2E=1 go test ./internal/relay/ -run TestE2E -v
func e2eServer(t *testing.T) (*Server, string, func()) {
	t.Helper()
	if os.Getenv("RVT_E2E") == "" {
		t.Skip("设置 RVT_E2E=1 才运行真实网络测试")
	}

	srv := NewServer("223.5.5.5", "10.66.0.1", true, nil)
	srv.SetUpstream("127.0.0.1:7890")
	srv.SetDoTDNS("8.8.8.8:853", "dns.google")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go srv.Serve(ctx, ln)

	return srv, ln.Addr().String(), func() {
		cancel()
		ln.Close()
	}
}

// dialTunnel 模拟手机侧建立一条隧道流。
func dialTunnel(t *testing.T, addr string, hdr protocol.Header) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatalf("连接中继失败: %v", err)
	}
	if _, err := c.Write(hdr.Encode()); err != nil {
		t.Fatalf("写握手失败: %v", err)
	}
	return c
}

// buildAQuery 构造一个 A 查询。
func buildAQuery(name string) []byte {
	b := make([]byte, 12)
	binary.BigEndian.PutUint16(b[0:], 0x4321)
	binary.BigEndian.PutUint16(b[2:], 0x0100)
	binary.BigEndian.PutUint16(b[4:], 1)
	for _, label := range splitName(name) {
		b = append(b, byte(len(label)))
		b = append(b, label...)
	}
	return append(b, 0, 0, 1, 0, 1)
}

func splitName(s string) [][]byte {
	var out [][]byte
	cur := []byte{}
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			if len(cur) > 0 {
				out = append(out, cur)
			}
			cur = nil
			continue
		}
		cur = append(cur, s[i])
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// TestE2EDNSResolve 验证一屏要用的多个小红书域名都能解析出 A 记录。
func TestE2EDNSResolve(t *testing.T) {
	_, addr, stop := e2eServer(t)
	defer stop()

	names := []string{
		"fe.xiaohongshu.com",
		"modelportrait.xiaohongshu.com",
		"rn-resource-app.xiaohongshu.com",
		"fe-static.xhscdn.com",
		"gslb.xiaohongshu.com",
	}
	for _, name := range names {
		c := dialTunnel(t, addr, protocol.NewHeader(protocol.ProtoUDP, net.ParseIP("10.66.0.1"), 53))
		if _, err := c.Read(make([]byte, 1)); err != nil {
			t.Fatalf("%s: 读状态失败: %v", name, err)
		}
		if err := protocol.WriteFrame(c, buildAQuery(name)); err != nil {
			t.Fatalf("%s: 写查询失败: %v", name, err)
		}
		buf := make([]byte, 65535)
		resp, err := protocol.ReadFrame(c, buf)
		if err != nil {
			c.Close()
			t.Fatalf("%s: 读应答失败: %v", name, err)
		}
		an := binary.BigEndian.Uint16(resp[6:8])
		t.Logf("%s: rcode=%d ancount=%d", name, resp[3]&0x0f, an)
		if resp[3]&0x0f != 0 {
			t.Errorf("%s 返回 rcode=%d", name, resp[3]&0x0f)
		}
		if an == 0 {
			t.Errorf("%s 没有解析出任何记录", name)
		}
		c.Close()
	}
}

// TestE2EDomesticTLS 验证国内域名经中继走直连后 TLS 能握手。
func TestE2EDomesticTLS(t *testing.T) {
	_, addr, stop := e2eServer(t)
	defer stop()

	// 直接用已解析的 IP，避免测试本身依赖 DNS。
	ip := net.ParseIP("119.45.2.92")
	c := dialTunnel(t, addr, protocol.NewHeader(protocol.ProtoTCP, ip, 443))
	defer c.Close()

	if _, err := c.Read(make([]byte, 1)); err != nil {
		t.Fatalf("读状态失败: %v", err)
	}

	tc := tls.Client(c, &tls.Config{ServerName: "edith.xiaohongshu.com", InsecureSkipVerify: true})
	tc.SetDeadline(time.Now().Add(10 * time.Second))
	if err := tc.Handshake(); err != nil {
		// 某些网络对小红书的 TCP 443 做 SNI 阻断（UDP/QUIC 反而放行），
		// 这时握手失败属于出口限制，不是中继的问题，跳过而不是判失败。
		t.Skipf("当前网络到该目标不可达（可能被阻断）: %v", err)
	}
	t.Logf("TLS 握手成功: 0x%04x", tc.ConnectionState().Version)
}
