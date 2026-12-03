package devcore

import (
	"bytes"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"

	"github.com/Escapedurance/reversetether/internal/protocol"
)

// fakeTun 是一个内存里的 tun 设备。
//
// 真实 tun 只有一个来源：Android 的 /dev/tun 或 VpnService 交过来的 fd，
// 桌面上根本建不出来。用内存版本才能在开发机上验证「包进 → 流出去」。
// 语义与 tun 一致：一个 Read 对应一个完整 IP 包，不是字节流。
type fakeTun struct {
	in   chan []byte
	out  chan []byte
	once sync.Once
	done chan struct{}
}

func newFakeTun() *fakeTun {
	return &fakeTun{
		in:   make(chan []byte, 64),
		out:  make(chan []byte, 64),
		done: make(chan struct{}),
	}
}

func (f *fakeTun) Read(p []byte) (int, error) {
	select {
	case pkt := <-f.in:
		return copy(p, pkt), nil
	case <-f.done:
		return 0, io.EOF
	}
}

func (f *fakeTun) Write(p []byte) (int, error) {
	buf := make([]byte, len(p))
	copy(buf, p)
	select {
	case f.out <- buf:
		return len(p), nil
	case <-f.done:
		return 0, io.EOF
	}
}

func (f *fakeTun) Close() error {
	f.once.Do(func() { close(f.done) })
	return nil
}

// fakeRelay 冒充电脑端中继：收握手、回 OK，然后把连接交给测试驱动。
type fakeRelay struct {
	headers chan protocol.Header
	conns   chan net.Conn
}

func startFakeRelay(t *testing.T) (*fakeRelay, string) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听中继端口失败: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	r := &fakeRelay{
		headers: make(chan protocol.Header, 4),
		conns:   make(chan net.Conn, 4),
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				h, err := protocol.ReadHeader(c)
				if err != nil {
					_ = c.Close()
					return
				}
				if _, err := c.Write([]byte{protocol.StatusOK}); err != nil {
					_ = c.Close()
					return
				}
				r.headers <- *h
				r.conns <- c
			}(c)
		}
	}()
	return r, ln.Addr().String()
}

// tcpPacket 是 buildTCPPacket 的输入。
type tcpPacket struct {
	src, dst string
	srcPort  uint16
	dstPort  uint16
	seq, ack uint32
	flags    header.TCPFlags
	payload  []byte
}

// buildTCPPacket 手工拼一个 IPv4+TCP 包（含正确的校验和）。
//
// 设备侧的包本来由内核生成，测试里必须自己造：校验和算错协议栈会直接丢包，
// 而症状是「什么都没发生」，非常难查，所以用 gVisor 自己的 header 工具算。
func buildTCPPacket(p tcpPacket) []byte {
	const (
		ipLen  = header.IPv4MinimumSize
		tcpLen = header.TCPMinimumSize
	)
	total := ipLen + tcpLen + len(p.payload)
	b := make([]byte, total)

	ip := header.IPv4(b)
	ip.Encode(&header.IPv4Fields{
		TotalLength: uint16(total),
		TTL:         64,
		Protocol:    uint8(header.TCPProtocolNumber),
		SrcAddr:     tcpip.AddrFromSlice(net.ParseIP(p.src).To4()),
		DstAddr:     tcpip.AddrFromSlice(net.ParseIP(p.dst).To4()),
	})
	ip.SetChecksum(0)
	ip.SetChecksum(^ip.CalculateChecksum())

	tcpHdr := header.TCP(b[ipLen:])
	tcpHdr.Encode(&header.TCPFields{
		SrcPort:    p.srcPort,
		DstPort:    p.dstPort,
		SeqNum:     p.seq,
		AckNum:     p.ack,
		DataOffset: tcpLen,
		Flags:      p.flags,
		WindowSize: 65535,
	})
	copy(b[ipLen+tcpLen:], p.payload)

	xsum := header.PseudoHeaderChecksum(header.TCPProtocolNumber, ip.SourceAddress(),
		ip.DestinationAddress(), uint16(tcpLen+len(p.payload)))
	xsum = checksum.Checksum(b[ipLen:], xsum)
	tcpHdr.SetChecksum(^xsum)

	return b
}

// parsedTCP 是从 tun 上读回来的包的关键字段。
type parsedTCP struct {
	raw     []byte
	srcPort uint16
	dstPort uint16
	seq     uint32
	ack     uint32
	flags   header.TCPFlags
	payload []byte
}

// readTCP 从 tun 上读一个 TCP 包，跳过不关心的纯 ACK。
//
// 有超时：协议栈没吐出预期的包时要明确失败，不能把整个测试挂死。
func readTCP(t *testing.T, tun *fakeTun, want header.TCPFlags) parsedTCP {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case pkt := <-tun.out:
			ip := header.IPv4(pkt)
			if ip.Protocol() != uint8(header.TCPProtocolNumber) {
				continue
			}
			seg := header.TCP(ip.Payload())
			got := parsedTCP{
				raw:     pkt,
				srcPort: seg.SourcePort(),
				dstPort: seg.DestinationPort(),
				seq:     seg.SequenceNumber(),
				ack:     seg.AckNumber(),
				flags:   seg.Flags(),
				payload: append([]byte(nil), seg.Payload()...),
			}
			if want != 0 && !got.flags.Contains(want) {
				continue
			}
			return got
		case <-deadline:
			t.Fatalf("3 秒内没等到带 %v 标志的包", want)
		}
	}
}

// waitStats 轮询统计直到条件成立或超时。
//
// 计数是在数据面 goroutine 里累加的，测试读到的时刻取决于调度，
// 直接断言会偶发失败。
func waitStats(t *testing.T, e *Engine, cond func(Stats) bool, what string) Stats {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		st := e.Stats()
		if cond(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("等不到「%s」，当前统计 %+v", what, st)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestEngineForwardsTCPThroughRelay 是最核心的一条：把设备发出的 SYN
// 一路走到中继，验证协议栈装配、Forwarder、握手头与双向数据。
//
// 这条路径此前完全没有覆盖 —— 而它是 APK / root 两种模式共用的数据面，
// 坏了就是「手机连上了但完全没网」。
func TestEngineForwardsTCPThroughRelay(t *testing.T) {
	relay, relayAddr := startFakeRelay(t)
	tun := newFakeTun()

	e, err := newEngine(tun, Config{RelayAddr: relayAddr, TunIPv4: "10.66.0.1/24"})
	if err != nil {
		t.Fatalf("创建引擎失败: %v", err)
	}
	defer e.Close()

	const (
		devIP   = "10.66.0.1"
		dstIP   = "93.184.216.34"
		devPort = 12345
		dstPort = 80
		iss     = 1000
	)

	// 1. 设备发起 SYN。
	tun.in <- buildTCPPacket(tcpPacket{
		src: devIP, dst: dstIP, srcPort: devPort, dstPort: dstPort,
		seq: iss, flags: header.TCPFlagSyn,
	})

	// 2. 协议栈应当回 SYN-ACK，源端口是被访问的目标端口。
	synAck := readTCP(t, tun, header.TCPFlagSyn|header.TCPFlagAck)
	if synAck.srcPort != dstPort || synAck.dstPort != devPort {
		t.Fatalf("SYN-ACK 端口不对: %d -> %d", synAck.srcPort, synAck.dstPort)
	}
	if synAck.ack != iss+1 {
		t.Errorf("SYN-ACK 的 ack = %d，期望 %d", synAck.ack, iss+1)
	}

	// 3. 完成三次握手。
	tun.in <- buildTCPPacket(tcpPacket{
		src: devIP, dst: dstIP, srcPort: devPort, dstPort: dstPort,
		seq: iss + 1, ack: synAck.seq + 1, flags: header.TCPFlagAck,
	})

	// 4. 握手完成后引擎应主动连中继，并带上正确的目标。
	var hdr protocol.Header
	select {
	case hdr = <-relay.headers:
	case <-time.After(3 * time.Second):
		t.Fatal("中继没收到隧道握手：Forwarder 没有建流")
	}
	if hdr.Proto != protocol.ProtoTCP {
		t.Errorf("握手协议号 = %d，期望 %d（TCP）", hdr.Proto, protocol.ProtoTCP)
	}
	if !hdr.IP().Equal(net.ParseIP(dstIP)) {
		t.Errorf("握手目标地址 = %v，期望 %s", hdr.IP(), dstIP)
	}
	if hdr.Port != dstPort {
		t.Errorf("握手目标端口 = %d，期望 %d", hdr.Port, dstPort)
	}

	var remote net.Conn
	select {
	case remote = <-relay.conns:
	case <-time.After(time.Second):
		t.Fatal("中继没交出连接")
	}
	defer remote.Close()

	// 5. 上行：设备 → 隧道。
	up := []byte("hello")
	tun.in <- buildTCPPacket(tcpPacket{
		src: devIP, dst: dstIP, srcPort: devPort, dstPort: dstPort,
		seq: iss + 1, ack: synAck.seq + 1, flags: header.TCPFlagPsh | header.TCPFlagAck,
		payload: up,
	})
	got := make([]byte, len(up))
	_ = remote.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(remote, got); err != nil {
		t.Fatalf("中继没收到上行数据: %v", err)
	}
	if !bytes.Equal(got, up) {
		t.Errorf("上行数据 = %q，期望 %q", got, up)
	}

	// 6. 下行：隧道 → 设备。
	down := []byte("world")
	if _, err := remote.Write(down); err != nil {
		t.Fatalf("中继写下行失败: %v", err)
	}
	var echoed parsedTCP
	deadline := time.After(3 * time.Second)
	for len(echoed.payload) == 0 {
		select {
		case pkt := <-tun.out:
			ip := header.IPv4(pkt)
			if ip.Protocol() != uint8(header.TCPProtocolNumber) {
				continue
			}
			seg := header.TCP(ip.Payload())
			if len(seg.Payload()) == 0 {
				continue
			}
			echoed = parsedTCP{payload: append([]byte(nil), seg.Payload()...)}
		case <-deadline:
			t.Fatal("3 秒内没等到下行数据包")
		}
	}
	if !bytes.Equal(echoed.payload, down) {
		t.Errorf("下行数据 = %q，期望 %q", echoed.payload, down)
	}

	// 7. 统计要能反映这条流。
	st := waitStats(t, e, func(s Stats) bool {
		return s.TCPOpened == 1 && s.BytesUp >= int64(len(up)) && s.BytesDown >= int64(len(down))
	}, "流已建立且双向计了字节")
	if st.TCPActive != 1 {
		t.Errorf("TCPActive = %d，期望 1", st.TCPActive)
	}
	if st.RxPackets == 0 || st.TxPackets == 0 {
		t.Errorf("收发包计数为 0: %+v", st)
	}
	if st.UptimeSecs < 0 {
		t.Errorf("UptimeSecs 为负: %d", st.UptimeSecs)
	}
}

// TestEngineReportsRefusedTarget 验证中继拒绝时这条流被收尾：
// 不能留下一个永远挂着的计数，也不能把错误静默吞掉。
func TestEngineReportsRefusedTarget(t *testing.T) {
	// 这个中继一律回「拒绝」。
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
				if _, err := protocol.ReadHeader(c); err != nil {
					return
				}
				_, _ = c.Write([]byte{protocol.StatusRefused})
			}(c)
		}
	}()

	tun := newFakeTun()
	e, err := newEngine(tun, Config{RelayAddr: ln.Addr().String(), TunIPv4: "10.66.0.1/24"})
	if err != nil {
		t.Fatalf("创建引擎失败: %v", err)
	}
	defer e.Close()

	const (
		devIP   = "10.66.0.1"
		devPort = 23456
		iss     = 5000
	)
	tun.in <- buildTCPPacket(tcpPacket{
		src: devIP, dst: "1.1.1.1", srcPort: devPort, dstPort: 443,
		seq: iss, flags: header.TCPFlagSyn,
	})
	synAck := readTCP(t, tun, header.TCPFlagSyn|header.TCPFlagAck)
	tun.in <- buildTCPPacket(tcpPacket{
		src: devIP, dst: "1.1.1.1", srcPort: devPort, dstPort: 443,
		seq: iss + 1, ack: synAck.seq + 1, flags: header.TCPFlagAck,
	})

	st := waitStats(t, e, func(s Stats) bool { return s.Failures >= 1 }, "记录了一次建流失败")
	if st.TCPOpened != 1 {
		t.Errorf("TCPOpened = %d，期望 1", st.TCPOpened)
	}
	// 流已收尾，活跃数必须归零，否则界面会一直显示「有连接」。
	if st.TCPActive != 0 {
		t.Errorf("失败后 TCPActive 应为 0，实际 %d", st.TCPActive)
	}
	if lines := e.Logs(); len(lines) == 0 {
		t.Error("建流失败应当写进日志，否则用户无从排查")
	}
}

// TestEngineRejectsBadConfig 覆盖参数校验：没有对端地址时不能建引擎。
func TestEngineRejectsBadConfig(t *testing.T) {
	if _, err := newEngine(newFakeTun(), Config{TunIPv4: "10.66.0.1/24"}); err == nil {
		t.Fatal("缺少 RelayAddr 时应当报错")
	}
}

// TestEngineCloseIsIdempotent 验证重复 Close 不 panic：
// 调用方可能在 defer 和信号处理里各关一次。
func TestEngineCloseIsIdempotent(t *testing.T) {
	e, err := newEngine(newFakeTun(), Config{RelayAddr: "127.0.0.1:1", TunIPv4: "10.66.0.1/24"})
	if err != nil {
		t.Fatalf("创建引擎失败: %v", err)
	}
	e.Close()
	e.Close()
	if !e.startedAt.IsZero() {
		return // 只是为了用到 startedAt，避免被当成未使用
	}
}

// buildUDPPacket 拼一个 IPv4+UDP 包（含校验和）。
func buildUDPPacket(src, dst string, srcPort, dstPort uint16, payload []byte) []byte {
	const (
		ipLen  = header.IPv4MinimumSize
		udpLen = header.UDPMinimumSize
	)
	total := ipLen + udpLen + len(payload)
	b := make([]byte, total)

	ip := header.IPv4(b)
	ip.Encode(&header.IPv4Fields{
		TotalLength: uint16(total),
		TTL:         64,
		Protocol:    uint8(header.UDPProtocolNumber),
		SrcAddr:     tcpip.AddrFromSlice(net.ParseIP(src).To4()),
		DstAddr:     tcpip.AddrFromSlice(net.ParseIP(dst).To4()),
	})
	ip.SetChecksum(0)
	ip.SetChecksum(^ip.CalculateChecksum())

	udp := header.UDP(b[ipLen:])
	udp.Encode(&header.UDPFields{
		SrcPort: srcPort,
		DstPort: dstPort,
		Length:  uint16(udpLen + len(payload)),
	})
	copy(b[ipLen+udpLen:], payload)

	xsum := header.PseudoHeaderChecksum(header.UDPProtocolNumber, ip.SourceAddress(),
		ip.DestinationAddress(), uint16(udpLen+len(payload)))
	xsum = checksum.Checksum(b[ipLen:], xsum)
	if c := ^xsum; c != 0 {
		udp.SetChecksum(c)
	} else {
		udp.SetChecksum(0xffff)
	}
	return b
}

// TestEngineForwardsDNSThroughRelay 覆盖 UDP / DNS 这条最容易坏的路。
//
// 手机把 DNS 查询发往 tun 自己的地址（10.66.0.1:53），电脑端中继靠这个
// 目标地址识别「这是 DNS」再改写成真实服务器。所以 devcore 必须把它当成
// 普通 UDP 流原样转发 —— 一旦被协议栈当成「发给本机」的包处理掉，
// 手机就会彻底解析不了域名，症状是「能连上但所有网站打不开」。
func TestEngineForwardsDNSThroughRelay(t *testing.T) {
	relay, relayAddr := startFakeRelay(t)
	tun := newFakeTun()

	e, err := newEngine(tun, Config{RelayAddr: relayAddr, TunIPv4: "10.66.0.1/24"})
	if err != nil {
		t.Fatalf("创建引擎失败: %v", err)
	}
	defer e.Close()

	query := []byte{
		0x12, 0x34, // 事务 ID
		0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x06, 'g', 'o', 'o', 'g', 'l', 'e', 0x03, 'c', 'o', 'm', 0x00,
		0x00, 0x01, 0x00, 0x01,
	}
	tun.in <- buildUDPPacket("10.66.0.1", "10.66.0.1", 5353, 53, query)

	var hdr protocol.Header
	select {
	case hdr = <-relay.headers:
	case <-time.After(3 * time.Second):
		t.Fatal("中继没收到 DNS 会话的握手：UDP 流没被转发")
	}
	if hdr.Proto != protocol.ProtoUDP {
		t.Errorf("握手协议号 = %d，期望 %d（UDP）", hdr.Proto, protocol.ProtoUDP)
	}
	if hdr.Port != 53 {
		t.Errorf("握手目标端口 = %d，期望 53", hdr.Port)
	}
	if !hdr.IP().Equal(net.ParseIP("10.66.0.1")) {
		t.Errorf("握手目标地址 = %v，期望 10.66.0.1（中继靠它识别 DNS）", hdr.IP())
	}

	var remote net.Conn
	select {
	case remote = <-relay.conns:
	case <-time.After(time.Second):
		t.Fatal("中继没交出 UDP 会话连接")
	}
	defer remote.Close()

	buf := make([]byte, 65535)
	_ = remote.SetReadDeadline(time.Now().Add(3 * time.Second))
	up, err := protocol.ReadFrame(remote, buf)
	if err != nil {
		t.Fatalf("中继没收到 DNS 查询帧: %v", err)
	}
	if !bytes.Equal(up, query) {
		t.Errorf("上行载荷不一致:\n got %v\nwant %v", up, query)
	}

	reply := []byte{0x12, 0x34, 0x81, 0x80, 0x00, 0x01, 0x00, 0x00}
	if err := protocol.WriteFrame(remote, reply); err != nil {
		t.Fatalf("写下行帧失败: %v", err)
	}

	deadline := time.After(3 * time.Second)
	for {
		select {
		case pkt := <-tun.out:
			ip := header.IPv4(pkt)
			if ip.Protocol() != uint8(header.UDPProtocolNumber) {
				continue
			}
			udp := header.UDP(ip.Payload())
			if udp.DestinationPort() != 5353 {
				continue
			}
			if !bytes.Equal(udp.Payload(), reply) {
				t.Fatalf("下行载荷 = %v，期望 %v", udp.Payload(), reply)
			}
			if udp.SourcePort() != 53 {
				t.Errorf("下行源端口 = %d，期望 53", udp.SourcePort())
			}
			st := waitStats(t, e, func(s Stats) bool {
				return s.UDPActive == 1 && s.BytesDown >= int64(len(reply))
			}, "UDP 会话计数")
			if st.BytesUp < int64(len(query)) {
				t.Errorf("上行字节 = %d，期望至少 %d", st.BytesUp, len(query))
			}
			return
		case <-deadline:
			t.Fatal("3 秒内没等到 DNS 应答写回 tun")
		}
	}
}
