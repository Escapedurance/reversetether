package tuncore

import (
	"bytes"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"

	"github.com/Escapedurance/reversetether/internal/protocol"
)

func TestParseCIDRAndIPOf(t *testing.T) {
	ip4, prefix, err := ParseCIDR("10.66.0.1/24", 24)
	if err != nil || prefix != 24 || !bytes.Equal(ip4[:4], []byte{10, 66, 0, 1}) {
		t.Fatalf("ParseCIDR IPv4 = %v/%d err=%v", ip4[:4], prefix, err)
	}
	ip4NoMask, prefix, err := ParseCIDR("10.66.0.2", 24)
	if err != nil || prefix != 24 || !bytes.Equal(ip4NoMask[:4], []byte{10, 66, 0, 2}) {
		t.Fatalf("ParseCIDR IPv4 no mask = %v/%d err=%v", ip4NoMask[:4], prefix, err)
	}
	_, prefix6, err := ParseCIDR("fd66::1/64", 64)
	if err != nil || prefix6 != 64 {
		t.Fatalf("ParseCIDR IPv6 = /%d err=%v", prefix6, err)
	}
	if _, _, err := ParseCIDR("", 24); err == nil {
		t.Error("空地址应报错")
	}
	if _, _, err := ParseCIDR("not-an-ip", 24); err == nil {
		t.Error("非法地址应报错")
	}

	got4 := IPOf(tcpip.AddrFrom4([4]byte{1, 2, 3, 4}))
	if got4.String() != "1.2.3.4" {
		t.Errorf("IPOf v4 = %s", got4)
	}
	got6 := IPOf(tcpip.AddrFrom16([16]byte{0xfd, 0x66, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}))
	if got6.String() != "fd66::1" {
		t.Errorf("IPOf v6 = %s", got6)
	}
}

func TestChecksumAndRingLogAndStats(t *testing.T) {
	msg := []byte{8, 0, 0, 0, 0x12, 0x34, 0x00, 0x01, 'a', 'b', 'c'}
	FixICMPChecksum(msg)
	if Checksum(msg) != 0 {
		t.Fatalf("重算 ICMP 校验和后整包校验应为 0，实际 0x%x", Checksum(msg))
	}

	var rl RingLog
	for i := 0; i < logCapacity+20; i++ {
		rl.Add("line")
	}
	if len(rl.Lines()) != logCapacity {
		t.Fatalf("RingLog 容量 = %d，期望 %d", len(rl.Lines()), logCapacity)
	}
	if !strings.Contains(rl.Text(), "line\n") {
		t.Error("RingLog.Text 缺少日志内容")
	}

	var st Stats
	st.RxPackets.Add(1)
	st.TxPackets.Add(2)
	st.TCPOpened.Add(3)
	st.TCPActive.Add(4)
	st.UDPActive.Add(5)
	st.BytesUp.Add(6)
	st.BytesDown.Add(7)
	st.Failures.Add(8)
	rx, tx, to, ta, ua, up, dn, fl := st.Snapshot()
	if rx != 1 || tx != 2 || to != 3 || ta != 4 || ua != 5 || up != 6 || dn != 7 || fl != 8 {
		t.Fatalf("Stats.Snapshot 异常: %d %d %d %d %d %d %d %d", rx, tx, to, ta, ua, up, dn, fl)
	}
}

func TestCounterConnAndPipeBothWays(t *testing.T) {
	a1, a2 := net.Pipe()
	b1, b2 := net.Pipe()
	defer a1.Close()
	defer b2.Close()

	var up, down atomic.Int64
	cc := CounterConn{Conn: b1, Up: &up, Down: &down}

	done := make(chan struct{})
	go func() {
		PipeBothWays(a2, cc)
		close(done)
	}()

	msgA := []byte("from-client")
	msgB := []byte("from-server-reply")
	go func() {
		_, _ = a1.Write(msgA)
		buf := make([]byte, len(msgB))
		_, _ = io.ReadFull(a1, buf)
		_ = a1.Close()
	}()

	gotA := make([]byte, len(msgA))
	if _, err := io.ReadFull(b2, gotA); err != nil {
		t.Fatalf("read from client: %v", err)
	}
	if !bytes.Equal(gotA, msgA) {
		t.Fatalf("got %q, want %q", gotA, msgA)
	}
	if _, err := b2.Write(msgB); err != nil {
		t.Fatalf("write reply: %v", err)
	}
	_ = b2.Close()
	<-done

	if up.Load() != int64(len(msgA)) || down.Load() != int64(len(msgB)) {
		t.Fatalf("CounterConn 计数 up=%d down=%d, want %d/%d", up.Load(), down.Load(), len(msgA), len(msgB))
	}
}

func TestCounterConnPreservesCloseWrite(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	reply := []byte("after-half-close")
	srvErr := make(chan error, 1)
	go func() {
		srv, err := ln.Accept()
		if err != nil {
			srvErr <- err
			return
		}
		defer srv.Close()
		_ = srv.SetDeadline(time.Now().Add(3 * time.Second))
		// 客户端半关闭写端后，服务端应读到 EOF，但仍可沿反向写回响应。
		if _, err := io.ReadAll(srv); err != nil {
			srvErr <- err
			return
		}
		_, err = srv.Write(reply)
		srvErr <- err
	}()

	cli, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer cli.Close()
	_ = cli.SetDeadline(time.Now().Add(3 * time.Second))

	var up, down atomic.Int64
	cc := CounterConn{Conn: cli, Up: &up, Down: &down}
	if _, err := cc.Write([]byte("req")); err != nil {
		t.Fatalf("write: %v", err)
	}
	CloseWrite(cc)

	got := make([]byte, len(reply))
	if _, err := io.ReadFull(cc, got); err != nil {
		t.Fatalf("半关闭后应仍能读完服务端回包，实际失败: %v", err)
	}
	if !bytes.Equal(got, reply) {
		t.Fatalf("回包 = %q, 期望 %q", got, reply)
	}
	if err := <-srvErr; err != nil {
		t.Fatalf("服务端异常: %v", err)
	}
	if up.Load() != 3 || down.Load() != int64(len(reply)) {
		t.Fatalf("计数异常: up=%d down=%d", up.Load(), down.Load())
	}
}

func TestForwarderDialTunnelPlainAndSecure(t *testing.T) {
	key, err := protocol.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	hdr := protocol.NewHeader(protocol.ProtoTCP, net.ParseIP("1.1.1.1"), 443)

	// 1. 加密隧道握手与数据收发
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var magic [4]byte
		if _, err := io.ReadFull(c, magic[:]); err != nil {
			return
		}
		_, accept, err := protocol.ServerSecureHandshake(c, key)
		if err != nil {
			return
		}
		sc, err := accept(protocol.StatusOK)
		if err != nil {
			return
		}
		defer sc.Close()
		_, _ = io.Copy(sc, sc)
	}()

	fwd := &Forwarder{
		RelayAddr: ln.Addr().String(),
		AuthKey:   key,
		Dialer:    net.Dialer{Timeout: 2 * time.Second},
	}
	conn, err := fwd.DialTunnel(hdr)
	if err != nil {
		t.Fatalf("加密 DialTunnel 失败: %v", err)
	}
	defer conn.Close()

	payload := []byte("tuncore-encrypted-echo")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("echo mismatch: %q", got)
	}

	// 2. 明文握手（APK 模式兼容）
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen2: %v", err)
	}
	defer ln2.Close()

	go func() {
		c, err := ln2.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		if _, err := protocol.ReadHeader(c); err != nil {
			return
		}
		_, _ = c.Write([]byte{protocol.StatusRefused})
	}()

	fwdPlain := &Forwarder{
		RelayAddr: ln2.Addr().String(),
		Dialer:    net.Dialer{Timeout: 2 * time.Second},
	}
	if _, err := fwdPlain.DialTunnel(hdr); err == nil || !strings.Contains(err.Error(), "拒绝") {
		t.Fatalf("期望目标拒绝错误，实际: %v", err)
	}
}
