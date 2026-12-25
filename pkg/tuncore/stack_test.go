package tuncore

import (
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"

	"github.com/Escapedurance/reversetether/internal/loopback"
)

func TestBuildStackTCPTuning(t *testing.T) {
	s, ep, err := BuildStack(StackConfig{
		MTU:             DefaultMTU,
		TunIPv4:         "10.66.0.1/24",
		UseInternalAddr: true,
	})
	if err != nil {
		t.Fatalf("BuildStack 失败: %v", err)
	}
	defer func() {
		ep.Attach(nil)
		s.Close()
		s.Wait()
	}()

	var sack tcpip.TCPSACKEnabled
	if err := s.TransportProtocolOption(tcp.ProtocolNumber, &sack); err != nil || !bool(sack) {
		t.Fatalf("SACK 未启用: val=%v err=%v", sack, err)
	}
	var moderate tcpip.TCPModerateReceiveBufferOption
	if err := s.TransportProtocolOption(tcp.ProtocolNumber, &moderate); err != nil || !bool(moderate) {
		t.Fatalf("接收缓冲自动调优未启用: val=%v err=%v", moderate, err)
	}
	var cc tcpip.CongestionControlOption
	if err := s.TransportProtocolOption(tcp.ProtocolNumber, &cc); err != nil || string(cc) != "cubic" {
		t.Fatalf("拥塞控制 = %q (err=%v)，期望 cubic", cc, err)
	}
	var recovery tcpip.TCPRecovery
	if err := s.TransportProtocolOption(tcp.ProtocolNumber, &recovery); err != nil || recovery != 0 {
		t.Fatalf("TCPRecovery = %v (err=%v)，期望 0（关闭 RACK）", recovery, err)
	}
	var delay tcpip.TCPDelayEnabled
	if err := s.TransportProtocolOption(tcp.ProtocolNumber, &delay); err != nil || bool(delay) {
		t.Fatalf("TCPDelayEnabled = %v (err=%v)，期望 false", delay, err)
	}
	var rcvBuf tcpip.TCPReceiveBufferSizeRangeOption
	if err := s.TransportProtocolOption(tcp.ProtocolNumber, &rcvBuf); err != nil || rcvBuf.Default < 2<<20 {
		t.Fatalf("默认接收缓冲 = %+v (err=%v)，期望 >= 2MiB", rcvBuf, err)
	}
}

func TestParseCIDR(t *testing.T) {
	cases := []struct {
		in       string
		wantIP   string
		wantOnes int
		wantErr  bool
	}{
		{in: "10.66.0.1/24", wantIP: "10.66.0.1", wantOnes: 24},
		{in: "10.66.0.1", wantIP: "10.66.0.1", wantOnes: 24},
		{in: "10.66.0.1/16", wantIP: "10.66.0.1", wantOnes: 16},
		{in: "fd66::1/64", wantIP: "fd66::1", wantOnes: 64},
		{in: "fd66::1", wantIP: "fd66::1", wantOnes: 64},
		{in: "", wantErr: true},
		{in: "不是地址", wantErr: true},
	}

	for _, c := range cases {
		got, ones, err := ParseCIDR(c.in, 24)
		if c.wantErr {
			if err == nil {
				t.Errorf("ParseCIDR(%q) 应当报错，得到 %v/%d", c.in, got, ones)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseCIDR(%q) 报错: %v", c.in, err)
			continue
		}
		if ones != c.wantOnes {
			t.Errorf("ParseCIDR(%q) 前缀 = %d，期望 %d", c.in, ones, c.wantOnes)
		}
		want := net.ParseIP(c.wantIP)
		if v4 := want.To4(); v4 != nil {
			// IPv4 存在前 4 字节，其余必须为 0，否则拿去 AddrFrom4 会带进脏数据。
			if net.IP(got[:4]).String() != v4.String() {
				t.Errorf("ParseCIDR(%q) 地址 = %v，期望 %v", c.in, net.IP(got[:4]), v4)
			}
			continue
		}
		if net.IP(got[:]).String() != want.String() {
			t.Errorf("ParseCIDR(%q) 地址 = %v，期望 %v", c.in, net.IP(got[:]), want)
		}
	}
}

func TestIPOf(t *testing.T) {
	v4 := IPOf(tcpip.AddrFrom4([4]byte{93, 184, 216, 34}))
	if got := v4.String(); got != "93.184.216.34" {
		t.Errorf("IPv4 转换 = %q", got)
	}
	if v4.To4() == nil {
		t.Error("IPv4 结果应当是 4 字节形式，否则拼握手头时会走成 IPv6")
	}

	var a16 [16]byte
	a16[0], a16[15] = 0xfd, 0x01
	v6 := IPOf(tcpip.AddrFrom16(a16))
	if len(v6) != net.IPv6len {
		t.Errorf("IPv6 长度 = %d，期望 %d", len(v6), net.IPv6len)
	}
	if v6.To4() != nil {
		t.Error("IPv6 结果被误判成 IPv4")
	}
}

// TestCounterConnCountsBothDirections 覆盖计费包装：方向搞反的话，
// 界面上行下行会整个对调，看起来像「下载没速度」。
func TestCounterConnCountsBothDirections(t *testing.T) {
	var up, down atomic.Int64
	client, server := net.Pipe()
	defer client.Close()

	wrapped := CounterConn{Conn: client, Up: &up, Down: &down}

	written := make(chan struct{})
	go func() {
		_, _ = server.Write([]byte("12345")) // 下行：隧道 → 设备
		close(written)
	}()

	buf := make([]byte, 5)
	if _, err := io.ReadFull(wrapped, buf); err != nil {
		t.Fatalf("读失败: %v", err)
	}
	<-written
	if got := down.Load(); got != 5 {
		t.Errorf("下行计数 = %d，期望 5", got)
	}
	if got := up.Load(); got != 0 {
		t.Errorf("只读不写时上行计数应为 0，实际 %d", got)
	}

	read := make(chan struct{})
	go func() {
		_, _ = io.ReadFull(server, make([]byte, 3))
		close(read)
	}()
	if _, err := wrapped.Write([]byte("abc")); err != nil {
		t.Fatalf("写失败: %v", err)
	}
	<-read
	if got := up.Load(); got != 3 {
		t.Errorf("上行计数 = %d，期望 3", got)
	}
}

// tcpPair 造一对已连通的 TCP 连接。
//
// 只有 *net.TCPConn 才有 CloseWrite，半关闭语义必须用它验；
// net.Pipe 会走到「直接 Close」的退路，测不出真实行为。
func tcpPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	defer ln.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		accepted <- c
	}()

	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	server := <-accepted
	t.Cleanup(func() {
		_ = client.Close()
		if server != nil {
			_ = server.Close()
		}
	})
	return client, server
}

// TestPipeBothWaysHalfClose 验证单侧关闭写方向后，另一侧仍能继续发数据。
//
// 直接把两侧都 Close 掉的话，中继一读到 EOF 就掐断整个连接，
// 用户看到的是「大文件下载到最后一段卡住」。
func TestPipeBothWaysHalfClose(t *testing.T) {
	// 本机回环的半关闭被过滤驱动破坏时（实测火绒网络防护），
	// shutdown(SHUT_WR) 之后反向数据全部丢失，用例必然失败。
	// 这是环境问题，不是 PipeBothWays 的缺陷。
	if !loopback.TCPHalfCloseSupported() {
		t.Skip("本机 127.0.0.1 上的 TCP 半关闭不可用（疑似安全软件拦截 loopback），跳过")
	}
	// devX 是设备侧，relayX 是隧道侧；中间两条由 PipeBothWays 对接。
	dev, devTunnel := tcpPair(t)
	relay, relayDev := tcpPair(t)

	done := make(chan struct{})
	go func() {
		PipeBothWays(devTunnel, relayDev)
		close(done)
	}()

	request := []byte("GET / HTTP/1.1\r\n\r\n")
	if _, err := dev.Write(request); err != nil {
		t.Fatalf("设备侧写请求失败: %v", err)
	}
	// 请求发完就关写方向，模拟「设备没有更多要发的」。
	if err := dev.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatalf("关闭设备侧写方向失败: %v", err)
	}

	got := make([]byte, len(request))
	_ = relay.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(relay, got); err != nil {
		t.Fatalf("隧道侧没收到完整请求: %v", err)
	}

	// 设备侧已关写方向，但反方向仍应能把响应送回去。
	response := []byte("HTTP/1.1 200 OK\r\n\r\n")
	if _, err := relay.Write(response); err != nil {
		t.Fatalf("半关闭后隧道侧仍应可写: %v", err)
	}
	back := make([]byte, len(response))
	_ = dev.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(dev, back); err != nil {
		t.Fatalf("设备侧没收到响应: %v", err)
	}

	// 两个方向都结束后，PipeBothWays 必须返回，不能留下泄漏的 goroutine。
	_ = relay.(*net.TCPConn).CloseWrite()
	_ = dev.Close()
	_ = relay.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("两个方向都结束后 PipeBothWays 仍未返回")
	}
}
