// Package tuncore 提供设备端用户态协议栈与隧道转发的共享数据面实现，
// 同时服务 root 全隧道（internal/devcore）与 APK 全隧道（legacy/core）。
package tuncore

import (
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"

	"github.com/Escapedurance/reversetether/internal/protocol"
)

const (
	// NICID 是 netstack 中唯一一张虚拟网卡的编号。
	NICID tcpip.NICID = 1
	// DefaultMTU 与 VpnService.Builder.setMtu 及设备端 ip 命令保持一致。
	DefaultMTU = 1500
	// MaxInFlight 限制同时握手的 TCP 流数量，防止内存被大量 SYN 打爆。
	MaxInFlight = 1024
	// LinkQueue 是网卡与协议栈之间的收发队列长度。
	LinkQueue = 2048
	// tunnelSockBuf 是设备端连接电脑中继的外层 TCP 缓冲大小（2 MiB）。
	tunnelSockBuf = 2 << 20
	// UDPIdleTimeout 是 UDP 会话的无流量回收时间。
	UDPIdleTimeout = 2 * time.Minute
)

var (
	copyBufPool = sync.Pool{
		New: func() any {
			b := make([]byte, 64*1024)
			return &b
		},
	}
	udpBufPool = sync.Pool{
		New: func() any {
			b := make([]byte, 65535)
			return &b
		},
	}
)

// Stats 保存可观测计数，全部使用原子操作，避免加锁影响数据面。
type Stats struct {
	RxPackets atomic.Int64
	TxPackets atomic.Int64
	TCPOpened atomic.Int64
	TCPActive atomic.Int64
	UDPActive atomic.Int64
	BytesUp   atomic.Int64
	BytesDown atomic.Int64
	Failures  atomic.Int64
}

// Snapshot 返回当前计数的只读快照。
func (s *Stats) Snapshot() (rx, tx, tcpOpen, tcpCur, udpCur, up, down, fail int64) {
	return s.RxPackets.Load(), s.TxPackets.Load(), s.TCPOpened.Load(),
		s.TCPActive.Load(), s.UDPActive.Load(), s.BytesUp.Load(),
		s.BytesDown.Load(), s.Failures.Load()
}

// RingLog 是一个固定容量的日志环形缓冲。
type RingLog struct {
	mu    sync.Mutex
	lines []string
}

const logCapacity = 200

// Add 追加一条日志，超出上限时丢弃最早的行（原地左移保持固定容量，避免底层数组漂移扩容）。
func (l *RingLog) Add(msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.lines) < logCapacity {
		l.lines = append(l.lines, msg)
		return
	}
	copy(l.lines, l.lines[1:])
	l.lines[len(l.lines)-1] = msg
}

// Lines 返回当前所有日志行副本。
func (l *RingLog) Lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, len(l.lines))
	copy(out, l.lines)
	return out
}

// Text 将所有日志行拼接为换行分隔的字符串。
func (l *RingLog) Text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var sb strings.Builder
	sb.Grow(len(l.lines) * 48)
	for _, line := range l.lines {
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	return sb.String()
}

// StackConfig 描述虚拟协议栈的构建参数。
type StackConfig struct {
	MTU             int
	TunIPv4         string
	TunIPv6         string
	UseInternalAddr bool
}

// BuildStack 组装用户态协议栈及虚拟网卡，并配置路由表。
func BuildStack(cfg StackConfig) (*stack.Stack, *channel.Endpoint, error) {
	mtu := cfg.MTU
	if mtu <= 0 || mtu > 65535 {
		mtu = DefaultMTU
	}
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
		// 必须为 false：tun 注入的是出站包，HandleLocal=true 会把包当作本地交付而静默丢弃。
		HandleLocal: false,
	})

	ep := channel.New(LinkQueue, uint32(mtu), "")
	if err := s.CreateNIC(NICID, ep); err != nil {
		return nil, nil, fmt.Errorf("tuncore: 创建虚拟网卡失败: %v", err)
	}
	if err := s.SetPromiscuousMode(NICID, true); err != nil {
		return nil, nil, fmt.Errorf("tuncore: 开启混杂模式失败: %v", err)
	}
	if err := s.SetSpoofing(NICID, true); err != nil {
		return nil, nil, fmt.Errorf("tuncore: 开启地址伪装失败: %v", err)
	}

	if cfg.UseInternalAddr {
		// APK 模式：用与手机 tun 网段（10.66.0.0/24）不同的内部地址，避免回包环回。
		internalAddr := tcpip.AddrFrom4([4]byte{172, 31, 0, 1})
		if err := s.AddProtocolAddress(NICID, tcpip.ProtocolAddress{
			Protocol: ipv4.ProtocolNumber,
			AddressWithPrefix: tcpip.AddressWithPrefix{
				Address:   internalAddr,
				PrefixLen: 24,
			},
		}, stack.AddressProperties{}); err != nil {
			return nil, nil, fmt.Errorf("tuncore: 配置内部地址失败: %v", err)
		}
	} else {
		if addr, ones, err := ParseCIDR(cfg.TunIPv4, 24); err == nil {
			var a4 [4]byte
			copy(a4[:], addr[:4])
			if err := s.AddProtocolAddress(NICID, tcpip.ProtocolAddress{
				Protocol: ipv4.ProtocolNumber,
				AddressWithPrefix: tcpip.AddressWithPrefix{
					Address:   tcpip.AddrFrom4(a4),
					PrefixLen: ones,
				},
			}, stack.AddressProperties{}); err != nil {
				return nil, nil, fmt.Errorf("tuncore: 配置 IPv4 地址失败: %v", err)
			}
		}
		if addr, ones, err := ParseCIDR(cfg.TunIPv6, 64); err == nil {
			if err := s.AddProtocolAddress(NICID, tcpip.ProtocolAddress{
				Protocol: ipv6.ProtocolNumber,
				AddressWithPrefix: tcpip.AddressWithPrefix{
					Address:   tcpip.AddrFrom16(addr),
					PrefixLen: ones,
				},
			}, stack.AddressProperties{}); err != nil {
				return nil, nil, fmt.Errorf("tuncore: 配置 IPv6 地址失败: %v", err)
			}
		}
	}

	s.SetRouteTable([]tcpip.Route{
		{Destination: header.IPv4EmptySubnet, NIC: NICID},
		{Destination: header.IPv6EmptySubnet, NIC: NICID},
	})
	tuneTCPStack(s)
	return s, ep, nil
}

// tuneTCPStack 为用户态协议栈开启 SACK、CUBIC 与更大的自动调优收发窗口，
// 并借鉴 sing-tun / mihomo 关闭 RACK 与 Nagle，避免虚拟 TUN 调度抖动被误判为丢包导致降速。
func tuneTCPStack(s *stack.Stack) {
	sack := tcpip.TCPSACKEnabled(true)
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &sack)

	moderate := tcpip.TCPModerateReceiveBufferOption(true)
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &moderate)

	// 关闭 RACK 丢包检测：在用户态 TUN 高负载 GC/调度抖动下，RACK 易将延迟抖动误判为丢包并砍半窗口。
	recovery := tcpip.TCPRecovery(0)
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &recovery)

	// 关闭 Nagle 延迟：本地 TUN 环回无需攒小包，避免交互与 ACK 额外 40ms 停顿。
	delay := tcpip.TCPDelayEnabled(false)
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &delay)

	cc := tcpip.CongestionControlOption("cubic")
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &cc)

	rcvBuf := tcpip.TCPReceiveBufferSizeRangeOption{
		Min:     4 << 10,
		Default: 2 << 20,
		Max:     4 << 20,
	}
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &rcvBuf)

	sndBuf := tcpip.TCPSendBufferSizeRangeOption{
		Min:     4 << 10,
		Default: 2 << 20,
		Max:     4 << 20,
	}
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &sndBuf)
}

func tuneTunnelConn(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetReadBuffer(tunnelSockBuf)
		_ = tc.SetWriteBuffer(tunnelSockBuf)
	}
}

// Forwarder 负责接管协议栈的 TCP/UDP 流并通过隧道转发到电脑中继。
type Forwarder struct {
	RelayAddr string
	AuthKey   []byte
	UseMux    bool
	Dialer    net.Dialer
	Stats     *Stats
	Logf      func(format string, args ...any)

	authOnce sync.Once
	authAEAD cipher.AEAD

	muxMu            sync.Mutex
	muxPool          [2]*protocol.MuxSession
	muxClosed        bool
	muxCooldownUntil time.Time
	muxLastErr       error
	muxIdx           atomic.Uint32
}

// Close 关闭所有常驻多路复用连接（用于隧道停止时清理资源）。
func (f *Forwarder) Close() {
	f.muxMu.Lock()
	f.muxClosed = true
	pool := f.muxPool
	f.muxPool = [2]*protocol.MuxSession{}
	f.muxMu.Unlock()

	for _, sess := range pool {
		if sess != nil {
			_ = sess.Close()
		}
	}
}

func (f *Forwarder) openMuxStream() (net.Conn, bool, error) {
	slot := int(f.muxIdx.Add(1)-1) % len(f.muxPool)
	trunkEncrypted := len(f.AuthKey) == protocol.KeySize

	for attempt := 0; attempt < 2; attempt++ {
		f.muxMu.Lock()
		if f.muxClosed {
			f.muxMu.Unlock()
			return nil, false, protocol.ErrMuxClosed
		}
		sess := f.muxPool[slot]
		if sess == nil || sess.IsClosed() {
			if now := time.Now(); now.Before(f.muxCooldownUntil) {
				lastErr := f.muxLastErr
				f.muxMu.Unlock()
				if lastErr != nil {
					return nil, false, lastErr
				}
				return nil, false, protocol.ErrMuxClosed
			}
			f.muxMu.Unlock()
			raw, err := f.Dialer.Dial("tcp", f.RelayAddr)
			if err != nil {
				f.setMuxCooldown(err)
				return nil, false, err
			}
			tuneTunnelConn(raw)
			trunkConn := raw
			if trunkEncrypted {
				_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
				muxHdr := protocol.NewHeader(protocol.ProtoMux, net.IPv4zero, 0)
				secConn, st, hsErr := protocol.ClientSecureHandshakeWithAEAD(raw, f.AuthKey, f.pskAEAD(), muxHdr)
				if hsErr != nil || st != protocol.StatusOK {
					_ = raw.Close()
					if hsErr == nil {
						hsErr = protocol.ErrAuthFailed
					}
					f.setMuxCooldown(hsErr)
					return nil, false, hsErr
				}
				_ = secConn.SetDeadline(time.Time{})
				trunkConn = secConn
			}
			newSess, err := protocol.NewClientMux(trunkConn)
			if err != nil {
				_ = trunkConn.Close()
				f.setMuxCooldown(err)
				return nil, false, err
			}
			f.muxMu.Lock()
			if f.muxClosed {
				f.muxMu.Unlock()
				_ = newSess.Close()
				return nil, false, protocol.ErrMuxClosed
			}
			if cur := f.muxPool[slot]; cur != nil && !cur.IsClosed() {
				// 并发拨号时已有其他 goroutine 建好新会话，复用已有的并关掉多余连接。
				sess = cur
				f.muxMu.Unlock()
				_ = newSess.Close()
			} else {
				f.muxPool[slot] = newSess
				f.muxCooldownUntil = time.Time{}
				f.muxLastErr = nil
				sess = newSess
				f.muxMu.Unlock()
			}
		} else {
			f.muxMu.Unlock()
		}

		st, err := sess.OpenStream()
		if err == nil {
			return st, trunkEncrypted, nil
		}
		_ = sess.Close()
		f.muxMu.Lock()
		if f.muxPool[slot] == sess {
			f.muxPool[slot] = nil
		}
		f.muxMu.Unlock()
	}
	return nil, false, protocol.ErrMuxClosed
}

// setMuxCooldown 在多路复用主干建连/认证失败后设置短暂退避窗口，避免高并发流瞬间打爆中继监听端口。
func (f *Forwarder) setMuxCooldown(err error) {
	f.muxMu.Lock()
	f.muxCooldownUntil = time.Now().Add(500 * time.Millisecond)
	f.muxLastErr = err
	f.muxMu.Unlock()
}

func (f *Forwarder) pskAEAD() cipher.AEAD {
	f.authOnce.Do(func() {
		if len(f.AuthKey) == protocol.KeySize {
			if aead, err := protocol.NewPSKAEAD(f.AuthKey); err == nil {
				f.authAEAD = aead
			}
		}
	})
	return f.authAEAD
}

// Install 在协议栈上注册 TCP 与 UDP 转发器。
func (f *Forwarder) Install(s *stack.Stack, maxInFlight int) {
	if maxInFlight <= 0 {
		maxInFlight = MaxInFlight
	}
	tcpFwd := tcp.NewForwarder(s, 0, maxInFlight, func(r *tcp.ForwarderRequest) {
		id := r.ID()
		var wq waiter.Queue
		ep, err := r.CreateEndpoint(&wq)
		if err != nil {
			r.Complete(true)
			return
		}
		r.Complete(false)
		go f.ServeTCP(gonet.NewTCPConn(&wq, ep), id)
	})
	s.SetTransportProtocolHandler(tcp.ProtocolNumber, tcpFwd.HandlePacket)

	udpFwd := udp.NewForwarder(s, func(r *udp.ForwarderRequest) bool {
		id := r.ID()
		var wq waiter.Queue
		ep, err := r.CreateEndpoint(&wq)
		if err != nil {
			if f.Stats != nil {
				f.Stats.Failures.Add(1)
			}
			return false
		}
		go f.ServeUDP(gonet.NewUDPConn(&wq, ep), id)
		return true
	})
	s.SetTransportProtocolHandler(udp.ProtocolNumber, udpFwd.HandlePacket)
}

func (f *Forwarder) log(format string, args ...any) {
	if f.Logf != nil {
		f.Logf(format, args...)
	}
}

// ServeTCP 把一条 TCP 流双向接到隧道上。
func (f *Forwarder) ServeTCP(client *gonet.TCPConn, id stack.TransportEndpointID) {
	defer func() { _ = client.Close() }()
	if f.Stats != nil {
		f.Stats.TCPOpened.Add(1)
		f.Stats.TCPActive.Add(1)
		defer f.Stats.TCPActive.Add(-1)
	}

	hdr := protocol.NewHeader(protocol.ProtoTCP, IPOf(id.LocalAddress), id.LocalPort)
	remote, err := f.DialTunnel(hdr)
	if err != nil {
		if f.Stats != nil {
			f.Stats.Failures.Add(1)
		}
		f.log("TCP %s 建流失败: %v", hdr.String(), err)
		return
	}
	defer remote.Close()

	dst := remote
	if f.Stats != nil {
		dst = CounterConn{Conn: remote, Up: &f.Stats.BytesUp, Down: &f.Stats.BytesDown}
	}
	PipeBothWays(client, dst)
}

// ServeUDP 把一条 UDP 会话接到隧道上，载荷按帧传输（上下行使用独立池化缓冲）。
func (f *Forwarder) ServeUDP(client *gonet.UDPConn, id stack.TransportEndpointID) {
	defer func() { _ = client.Close() }()
	if f.Stats != nil {
		f.Stats.UDPActive.Add(1)
		defer f.Stats.UDPActive.Add(-1)
	}

	hdr := protocol.NewHeader(protocol.ProtoUDP, IPOf(id.LocalAddress), id.LocalPort)
	remote, err := f.DialTunnel(hdr)
	if err != nil {
		if f.Stats != nil {
			f.Stats.Failures.Add(1)
		}
		f.log("UDP %s 建流失败: %v", hdr.String(), err)
		return
	}
	defer remote.Close()

	upBp := udpBufPool.Get().(*[]byte)
	downBp := udpBufPool.Get().(*[]byte)
	defer udpBufPool.Put(downBp)
	upBuf := *upBp
	downBuf := *downBp

	go func() {
		defer udpBufPool.Put(upBp)
		for {
			_ = client.SetReadDeadline(time.Now().Add(UDPIdleTimeout))
			n, err := client.Read(upBuf)
			if err != nil {
				remote.Close()
				return
			}
			if err := protocol.WriteFrame(remote, upBuf[:n]); err != nil {
				remote.Close()
				return
			}
			if f.Stats != nil {
				f.Stats.BytesUp.Add(int64(n))
			}
		}
	}()

	for {
		_ = remote.SetReadDeadline(time.Now().Add(UDPIdleTimeout))
		payload, err := protocol.ReadFrame(remote, downBuf)
		if err != nil {
			return
		}
		if _, err := client.Write(payload); err != nil {
			return
		}
		if f.Stats != nil {
			f.Stats.BytesDown.Add(int64(len(payload)))
		}
	}
}

// DialTunnel 建立一条隧道连接并完成握手。
func (f *Forwarder) DialTunnel(hdr protocol.Header) (net.Conn, error) {
	var (
		conn           net.Conn
		trunkEncrypted bool
		err            error
	)
	if f.UseMux {
		conn, trunkEncrypted, err = f.openMuxStream()
	} else {
		conn, err = f.Dialer.Dial("tcp", f.RelayAddr)
		if err == nil {
			tuneTunnelConn(conn)
		}
	}
	if err != nil {
		return nil, err
	}
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		conn.Close()
		return nil, err
	}

	var status byte
	if !trunkEncrypted && len(f.AuthKey) == protocol.KeySize {
		secConn, st, err := protocol.ClientSecureHandshakeWithAEAD(conn, f.AuthKey, f.pskAEAD(), hdr)
		if err != nil {
			conn.Close()
			return nil, err
		}
		conn = secConn
		status = st
	} else {
		var hdrBuf [protocol.MaxHeaderLen]byte
		n := hdr.EncodeTo(hdrBuf[:])
		if _, err := conn.Write(hdrBuf[:n]); err != nil {
			conn.Close()
			return nil, err
		}
		var stBuf [1]byte
		if _, err := io.ReadFull(conn, stBuf[:]); err != nil {
			conn.Close()
			return nil, err
		}
		status = stBuf[0]
	}
	if status != protocol.StatusOK {
		conn.Close()
		switch status {
		case protocol.StatusRefused:
			return nil, errors.New("中继：目标拒绝连接")
		default:
			return nil, errors.New("中继：目标不可达")
		}
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// PipeBothWays 做全双工拷贝，单侧 EOF 时只关闭对侧的写方向。
// 当前 goroutine 承担一个方向，相比双 goroutine + wg.Wait 每条流少开 1 个 goroutine。
func PipeBothWays(a, b net.Conn) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		bp := copyBufPool.Get().(*[]byte)
		defer copyBufPool.Put(bp)
		_, _ = io.CopyBuffer(a, b, *bp)
		CloseWrite(a)
	}()

	bp := copyBufPool.Get().(*[]byte)
	_, _ = io.CopyBuffer(b, a, *bp)
	copyBufPool.Put(bp)
	CloseWrite(b)

	<-done
}

// CloseWrite 优先半关闭写端，不支持时退回整体关闭。
func CloseWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = c.Close()
}

// IPOf 把 netstack 地址转为 net.IP。
func IPOf(a tcpip.Address) net.IP {
	if a.Len() == 4 {
		v := a.As4()
		return net.IPv4(v[0], v[1], v[2], v[3])
	}
	v := a.As16()
	ip := make(net.IP, net.IPv6len)
	copy(ip, v[:])
	return ip
}

// ParseCIDR 解析 "10.66.0.1/24" 这类地址；不带前缀时使用默认前缀。
func ParseCIDR(s string, defaultPrefix int) ([16]byte, int, error) {
	var out [16]byte
	if s == "" {
		return out, 0, fmt.Errorf("空地址")
	}
	ip, ipnet, err := net.ParseCIDR(s)
	if err != nil {
		ip = net.ParseIP(s)
		if ip == nil {
			return out, 0, fmt.Errorf("无法解析地址 %q", s)
		}
		if v4 := ip.To4(); v4 != nil {
			copy(out[:], v4)
			return out, 24, nil
		}
		copy(out[:], ip.To16())
		return out, 64, nil
	}
	ones, _ := ipnet.Mask.Size()
	if v4 := ip.To4(); v4 != nil {
		copy(out[:], v4)
	} else {
		copy(out[:], ip.To16())
	}
	if ones < 0 {
		ones = defaultPrefix
	}
	return out, ones, nil
}

// CounterConn 统计读写字节数的 net.Conn 包装。
type CounterConn struct {
	net.Conn
	Up, Down *atomic.Int64
}

func (c CounterConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.Down.Add(int64(n))
	}
	return n, err
}

func (c CounterConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.Up.Add(int64(n))
	}
	return n, err
}

// CloseWrite 透传半关闭，避免嵌入 net.Conn 接口吞掉底层连接的 CloseWrite。
func (c CounterConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Close()
}

// Checksum 计算 RFC 1071 的 Internet 校验和。
func Checksum(b []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(b[i])<<8 | uint32(b[i+1])
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

// FixICMPChecksum 重算 ICMPv4 校验和（仅覆盖 ICMP 报文本身）。
func FixICMPChecksum(msg []byte) {
	if len(msg) < 4 {
		return
	}
	msg[2], msg[3] = 0, 0
	binary.BigEndian.PutUint16(msg[2:4], Checksum(msg))
}
