package relay

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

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
