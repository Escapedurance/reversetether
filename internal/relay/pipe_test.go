package relay

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	"github.com/Escapedurance/reversetether/internal/loopback"
	"github.com/Escapedurance/reversetether/internal/protocol"
)

// TestPipeStreamsReclaimsHalfClosed 验证「客户端一侧已关闭、目标端却不断开」
// 的流会在宽限期后被强制回收。
//
// 这是下载中断的根因之一：手机上每条流结束后，中继侧的 remote 若是
// keep-alive 长连接就不会自己断开，以前会一直占着 fd、goroutine 和一条
// 到上游代理的连接，越积越多把并发额度吃满。
func TestPipeStreamsReclaimsHalfClosed(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	defer ln.Close()

	gone := make(chan time.Duration, 1)
	start := time.Now()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		// 读到客户端 FIN 就返回，但故意不关闭，模拟 keep-alive 服务端。
		_, _ = io.Copy(io.Discard, c)
		buf := make([]byte, 1)
		_, _ = c.Read(buf) // 应阻塞到中继强拆
		gone <- time.Since(start)
	}()

	srv := NewServer("", "", false, nil)
	srv.halfClose = 150 * time.Millisecond
	addr := startServer(t, srv)

	port := ln.Addr().(*net.TCPAddr).Port
	client := handshake(t, addr, protocol.NewHeader(protocol.ProtoTCP, net.ParseIP("127.0.0.1"), uint16(port)))
	defer client.Close()

	if _, err := client.Write([]byte("hello")); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	cw, ok := client.(interface{ CloseWrite() error })
	if !ok {
		t.Fatal("握手连接不支持半关闭")
	}
	_ = cw.CloseWrite()

	select {
	case d := <-gone:
		if d > 3*time.Second {
			t.Fatalf("回收太慢: %v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("半关闭的流没有被回收，连接泄漏")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if active, _, _, _, _ := srv.Stats(); active == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	if active, _, _, _, _ := srv.Stats(); active != 0 {
		t.Fatalf("流结束后 active=%d，没有归零", active)
	}
}

// TestPipeStreamsDeliversAfterHalfClose 验证半关闭之后反向数据仍能完整送达。
//
// 修泄漏不能靠「一侧结束就立刻关闭两端」——那会把还在路上的响应截断。
func TestPipeStreamsDeliversAfterHalfClose(t *testing.T) {
	// 本机回环的半关闭被过滤驱动破坏时（实测火绒），反向数据全部丢失，
	// 这条用例会稳定失败——但那是环境问题，不是中继的缺陷。
	if !loopback.TCPHalfCloseSupported() {
		t.Skip("本机 127.0.0.1 上的 TCP 半关闭不可用（疑似安全软件拦截 loopback），跳过")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	defer ln.Close()

	payload := []byte("0123456789abcdef")
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		buf := make([]byte, 1024)
		_, _ = c.Read(buf) // 等客户端的请求
		time.Sleep(100 * time.Millisecond)
		_, _ = c.Write(payload) // 客户端已半关闭，仍要能回写
	}()

	srv := NewServer("", "", false, nil)
	srv.halfClose = 3 * time.Second // 宽限留足，确保不是靠强拆完成
	addr := startServer(t, srv)

	port := ln.Addr().(*net.TCPAddr).Port
	client := handshake(t, addr, protocol.NewHeader(protocol.ProtoTCP, net.ParseIP("127.0.0.1"), uint16(port)))
	defer client.Close()

	if _, err := client.Write([]byte("go")); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	_ = client.(interface{ CloseWrite() error }).CloseWrite()

	_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
	got, err := io.ReadAll(client)
	if err != nil {
		t.Fatalf("读取响应失败: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("响应被截断: got %q, want %q", got, payload)
	}
}
