// Package core is the device-side data plane for reverse tethering.
//
// Data path:
//
//	VpnService tun fd -> gVisor userspace TCP/IP stack -> one tunnel TCP
//	connection per flow -> adb reverse -> PC relay -> the real internet
//
// gVisor netstack is used instead of a hand-written minimal stack because it
// already provides a dual IPv4/IPv6 stack, a TCP state machine, UDP sessions
// and PMTU handling, and it is fast enough on phones without any C code in
// the NDK.
//
// NOTE: comments on exported symbols are deliberately English. gobind copies
// them into the generated Java, and javac on Windows defaults to GBK, which
// fails on UTF-8 Chinese comments. Keep exported docs ASCII.
package core

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/stack"

	"github.com/Escapedurance/reversetether/legacy/protocol"
)

const (
	// nicID 是 netstack 中唯一一张虚拟网卡的编号。
	nicID tcpip.NICID = 1
	// defaultMTU 与 VpnService.Builder.setMtu 保持一致。
	defaultMTU = 1500
	// maxInFlight 限制同时握手的 TCP 流数量，防止内存被大量 SYN 打爆。
	maxInFlight = 1024
	// linkQueue 是网卡与协议栈之间的收发队列长度。
	linkQueue = 1024
	// udpIdleTimeout 是 UDP 会话的无流量回收时间。
	udpIdleTimeout = 2 * time.Minute
	// icmpTimeout 是等待电脑代发回显应答的最长时间。
	icmpTimeout = 5 * time.Second
	// 心跳参数：每隔 3 秒探一次中继端口，连续 3 次不通就认定链路已断。
	//
	// 为什么需要它：每条流各自连中继，没有流量时就没有任何连接可以反映
	// 链路状态。电脑被关掉、USB 被拔掉以后，tun 还挂着，应用的所有请求
	// 都进了黑洞，手机表现为「连着 VPN 但完全没网」，只能手动去关。
	heartbeatInterval = 3 * time.Second
	heartbeatTimeout  = 2 * time.Second
	heartbeatFailMax  = 3
	// heartbeatGrace 是启动宽限期：隧道刚建立时中继可能还在收尾，
	// 这段时间内探测失败不计数，避免刚连上就自我了断。
	heartbeatGrace = 10 * time.Second
)

// Engine 持有一次隧道的全部运行时状态。
type engine struct {
	// tunFD 是 dup 出来的 tun 描述符，读写一律用系统调用，不走 os.File。
	tunFD  int
	linkEP *channel.Endpoint
	stack  *stack.Stack

	relay     string
	mtu       int
	dialer    net.Dialer
	startedAt time.Time

	closeOnce sync.Once
	closed    chan struct{}

	// tunMu 串行化对 tun 的写入：writeLoop 与 ICMP 应答都要写 tun，
	// 不加锁两个写可能交叉，拼出损坏的报文。
	tunMu sync.Mutex

	stats stats
	logs  ringLog
}

var (
	mu     sync.Mutex
	active *engine
	// linkLostFlag 记录本次隧道是否因与电脑失联而被自动关闭。
	// 服务层据此给用户一个明确的原因，而不是「莫名其妙断开了」。
	linkLostFlag atomic.Bool
)

// Start launches the device-side tunnel core.
//
// tunFd is the descriptor owned by VpnService, mtu is usually 1500,
// relayAddr is the tunnel peer (the relay port on the PC after adb reverse),
// tunIPv4/tunIPv6 are the virtual interface addresses, e.g. "10.66.0.1/24"
// and "fd66::1/64".
func Start(tunFd int, mtu int, relayAddr, tunIPv4, tunIPv6 string) error {
	mu.Lock()
	defer mu.Unlock()
	if active != nil {
		return errors.New("core: 已经处于运行状态")
	}
	e, err := newEngine(tunFd, mtu, relayAddr, tunIPv4, tunIPv6)
	if err != nil {
		return err
	}
	linkLostFlag.Store(false)
	active = e
	return nil
}

// LinkLost reports whether the tunnel was shut down automatically because the
// link to the PC relay disappeared (USB unplugged, PC shutdown, relay gone).
//
// The service layer polls this after Running() turns false to show the user a
// concrete reason instead of a silent stop.
func LinkLost() bool {
	return linkLostFlag.Load()
}

// Stop stops the core and closes the tun descriptor. Safe to call twice.
func Stop() {
	mu.Lock()
	e := active
	active = nil
	mu.Unlock()
	if e != nil {
		e.Close()
	}
}

// Running reports whether the core is up.
func Running() bool {
	mu.Lock()
	defer mu.Unlock()
	return active != nil
}

func newEngine(tunFd, mtu int, relayAddr, tunIPv4, tunIPv6 string) (*engine, error) {
	if relayAddr == "" {
		return nil, errors.New("core: relay 地址不能为空")
	}
	if mtu <= 0 || mtu > 65535 {
		mtu = defaultMTU
	}

	// VpnService 持有的 ParcelFileDescriptor 由 Kotlin 侧管理生命周期，
	// 这里 dup 一份自己的句柄，两边互不干扰。
	dupFd, err := dupFD(tunFd)
	if err != nil {
		return nil, fmt.Errorf("core: 复制 tun fd 失败: %w", err)
	}

	e := &engine{
		tunFD:     dupFd,
		relay:     relayAddr,
		mtu:       mtu,
		closed:    make(chan struct{}),
		startedAt: time.Now(),
	}
	e.dialer.Timeout = 10 * time.Second
	e.dialer.KeepAlive = 30 * time.Second

	if err := e.buildStack(tunIPv4, tunIPv6); err != nil {
		closeFD(dupFd)
		return nil, err
	}

	go e.readLoop()
	go e.writeLoop()
	go e.heartbeat()
	e.logf("已连接中继 %s，MTU=%d，tun fd=%d", relayAddr, mtu, dupFd)
	return e, nil
}

// heartbeat 探测中继是否还活着，断链时自动关闭隧道。
//
// 探测方式就是向中继端口建一条空 TCP 连接后立刻关掉：中继在 accept 之后
// 读不到握手头会直接放弃，不产生任何副作用；而 adb reverse 一旦随 USB
// 断开消失，这个连接会立刻被拒或超时。
func (e *engine) heartbeat() {
	graceUntil := time.Now().Add(heartbeatGrace)
	fails := 0
	t := time.NewTicker(heartbeatInterval)
	defer t.Stop()

	for {
		select {
		case <-e.closed:
			return
		case <-t.C:
		}

		conn, err := net.DialTimeout("tcp", e.relay, heartbeatTimeout)
		if err == nil {
			_ = conn.Close()
			fails = 0
			continue
		}
		if time.Now().Before(graceUntil) {
			continue
		}
		fails++
		if fails < heartbeatFailMax {
			continue
		}

		e.logf("与电脑的连接已断开（连续 %d 次探测 %s 失败），隧道自动关闭", fails, e.relay)
		linkLostFlag.Store(true)
		// 关掉核心后 Running() 变 false，服务层据此收起 VPN。
		Stop()
		return
	}
}

// Close 关闭网卡、协议栈与 tun 句柄。
func (e *engine) Close() {
	e.closeOnce.Do(func() {
		close(e.closed)
		e.linkEP.Attach(nil)
		e.stack.Close()
		e.stack.Wait()
		closeFD(e.tunFD)
		e.logf("核心已停止")
	})
}

// readLoop 把 tun 上的 IP 包注入协议栈。
//
// 注意：Android 交给 VpnService 的 tun fd 经常是非阻塞的，Read 会以
// EAGAIN 立即返回。以前这里只要 err != nil 就 return，结果是数据面
// 静默死掉 —— tun 里积压着包（内核侧 TX 持续增长），应用永远收不到回应，
// 而界面还显示「已连接」。EAGAIN 必须当成「暂时没有包」重试。
func (e *engine) readLoop() {
	// 阻塞读会一直占着系统调用，必须锁定 OS 线程，否则 Go 调度器
	// 无法把它挪走，也收不到其他 goroutine 的信号。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	buf := make([]byte, 65536)
	failures := 0
	for {
		n, err := readFD(e.tunFD, buf)
		if err != nil {
			text := err.Error()
			if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) ||
				strings.Contains(text, "resource temporarily unavailable") {
				time.Sleep(5 * time.Millisecond)
				continue
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			failures++
			e.logf("tun 读取失败（第 %d 次）: %v", failures, err)
			if failures >= 5 {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if n < 1 {
			continue
		}
		// 协议栈接管 Payload 的所有权，必须拷贝一份，避免与下一次 Read 竞争。
		payload := make([]byte, n)
		copy(payload, buf[:n])

		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
			Payload: buffer.MakeWithData(payload),
		})
		switch payload[0] >> 4 {
		case 4:
			// ICMP 回显请求不进协议栈：netstack 只注册了 TCP/UDP，
			// ICMP 包注入进去会被静默丢掉，手机的 ping 永远超时。
			// 这里把它旁路出去，让电脑代发回显、应答再合成 IP 包写回 tun。
			if isEchoRequest(payload) {
				pkt.DecRef()
				go e.handleICMP(payload)
				continue
			}
			e.linkEP.InjectInbound(header.IPv4ProtocolNumber, pkt)
			e.stats.rxPackets.Add(1)
		case 6:
			e.linkEP.InjectInbound(header.IPv6ProtocolNumber, pkt)
			e.stats.rxPackets.Add(1)
		}
		pkt.DecRef()
	}
}

// isEchoRequest 判断一个 IPv4 报文是不是 ICMP 回显请求。
func isEchoRequest(pkt []byte) bool {
	if len(pkt) < 20 {
		return false
	}
	ihl := int(pkt[0]&0x0f) * 4
	if ihl < 20 || len(pkt) < ihl+8 {
		return false
	}
	return pkt[9] == 1 && pkt[ihl] == 8 && pkt[ihl+1] == 0
}

// handleICMP 把一条 ICMP 回显请求送进隧道，拿到应答后合成 IP 包写回 tun。
//
// 应答必须由手机内核自己匹配：id/seq 沿用原请求，源地址是目标 IP，
// 目的地址是虚拟网卡地址——只有这样，内核才知道这条回显是哪次请求的应答。
func (e *engine) handleICMP(pkt []byte) {
	ihl := int(pkt[0]&0x0f) * 4
	src := net.IP(pkt[12:16]) // 虚拟网卡地址
	dst := net.IP(pkt[16:20]) // 目标地址
	msg := pkt[ihl:]

	id := binary.BigEndian.Uint16(msg[4:6])
	seq := binary.BigEndian.Uint16(msg[6:8])
	start := time.Now()

	conn, err := e.dialTunnel(protocol.NewHeader(protocol.ProtoICMP, dst, 0))
	if err != nil {
		e.stats.failures.Add(1)
		e.logf("ICMP %s 建流失败: %v", dst, err)
		return
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(icmpTimeout))
	if err := protocol.WriteFrame(conn, msg); err != nil {
		e.logf("ICMP 请求写入隧道失败: %v", err)
		return
	}

	buf := make([]byte, 65535)
	reply, err := protocol.ReadFrame(conn, buf)
	if err != nil {
		e.logf("ICMP %s 读取应答失败: %v", dst, err)
		return
	}
	if len(reply) < 8 {
		e.logf("ICMP %s id=%d seq=%d 无应答", dst, id, seq)
		return // 目标没有应答，ping 自然超时
	}

	// 隧道里 ICMP 校验和由中继留空，这里补齐。
	fixICMPChecksum(reply)
	out := buildIPv4Packet(dst, src, reply)
	if err := e.writeTun(out); err != nil {
		e.logf("ICMP 应答写回 tun 失败: %v", err)
		return
	}
	e.logf("ICMP %s id=%d seq=%d 应答已写回（%v）", dst, id, seq,
		time.Since(start).Round(time.Millisecond))
}

// buildIPv4Packet 合成一个 IPv4 报文（目前只用于 ICMP 应答）。
func buildIPv4Packet(src, dst net.IP, payload []byte) []byte {
	pkt := make([]byte, 20+len(payload))
	pkt[0] = 0x45
	binary.BigEndian.PutUint16(pkt[2:4], uint16(len(pkt)))
	pkt[8] = 64 // TTL
	pkt[9] = 1  // ICMP
	copy(pkt[12:16], src.To4())
	copy(pkt[16:20], dst.To4())
	copy(pkt[20:], payload)
	binary.BigEndian.PutUint16(pkt[10:12], checksum(pkt[:20]))
	return pkt
}

// fixICMPChecksum 重算 ICMP 校验和。
//
// ICMPv4 的校验和只覆盖 ICMP 报文本身，**不含伪首部**——这是它和 TCP/UDP
// （以及 ICMPv6）最容易混淆的地方。之前照着 UDP 的写法把伪首部算进去，
// 结果自洽但内核一律按「校验和错误」丢弃：/proc/net/snmp 里表现为
// Icmp InMsgs 增加、InCsumErrors 同步增加、InEchoReps 始终为 0。
func fixICMPChecksum(msg []byte) {
	if len(msg) < 4 {
		return
	}
	msg[2], msg[3] = 0, 0
	binary.BigEndian.PutUint16(msg[2:4], checksum(msg))
}

// checksum 计算 RFC 1071 的 Internet 校验和。
func checksum(b []byte) uint16 {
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

// writeLoop 把协议栈产出的 IP 包写回 tun。
//
// 必须用 ReadContext 而不是 Read：gVisor 这个版本的 Endpoint.Read() 是
// 非阻塞的（注释原文 "does non-blocking read"），出队队列为空时立刻返回 nil。
// 之前用它导致 writeLoop 启动瞬间就退出，下行数据全部丢在协议栈里，
// 表现为隧道"已连接"、中继有下行字节，而 tun0 的 RX 恒为 0。
func (e *engine) writeLoop() {
	for {
		pkt := e.linkEP.ReadContext(context.Background())
		if pkt == nil {
			e.logf("writeLoop: 网卡出队通道已关闭")
			return
		}
		view := pkt.ToView()
		// view 必须活到写完为止：AsSlice 指向包缓冲区的内存，
		// 提前 Release 会让 writeTun 读到已释放的内存。
		err := e.writeTun(view.AsSlice())
		view.Release()
		pkt.DecRef()
		if err != nil {
			e.logf("写 tun 失败: %v", err)
			return
		}
	}
}

// writeTun 串行地把一个 IP 包写回 tun。
//
// writeLoop 与 ICMP 应答共用 tun，必须加锁，否则两次写可能交叉。
func (e *engine) writeTun(pkt []byte) error {
	e.tunMu.Lock()
	defer e.tunMu.Unlock()
	n, err := writeFD(e.tunFD, pkt)
	if err != nil {
		return err
	}
	if n != len(pkt) {
		return fmt.Errorf("短写: %d/%d", n, len(pkt))
	}
	e.stats.txPackets.Add(1)
	return nil
}

// dialTunnel 建立一条隧道连接并完成握手。
func (e *engine) dialTunnel(hdr protocol.Header) (net.Conn, error) {
	conn, err := e.dialer.Dial("tcp", e.relay)
	if err != nil {
		return nil, err
	}
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		conn.Close()
		return nil, err
	}
	if _, err := conn.Write(hdr.Encode()); err != nil {
		conn.Close()
		return nil, err
	}
	var status [1]byte
	if _, err := conn.Read(status[:]); err != nil {
		conn.Close()
		return nil, err
	}
	if status[0] != protocol.StatusOK {
		conn.Close()
		switch status[0] {
		case protocol.StatusRefused:
			return nil, errors.New("中继：目标拒绝连接")
		default:
			return nil, errors.New("中继：目标不可达")
		}
	}
	// 握手完成后取消超时，数据阶段交由 TCP 自身管理。
	if err := conn.SetDeadline(time.Time{}); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// ipOf 把 netstack 的地址转成 net.IP。
func ipOf(a tcpip.Address) net.IP {
	if a.Len() == 4 {
		v := a.As4()
		return net.IPv4(v[0], v[1], v[2], v[3])
	}
	v := a.As16()
	ip := make(net.IP, net.IPv6len)
	copy(ip, v[:])
	return ip
}

// stats 保存可观测计数，全部使用原子操作，避免加锁影响数据面。
type stats struct {
	rxPackets atomic.Int64
	txPackets atomic.Int64
	tcpOpened atomic.Int64
	tcpActive atomic.Int64
	udpActive atomic.Int64
	bytesUp   atomic.Int64
	bytesDown atomic.Int64
	failures  atomic.Int64
}

// Snapshot 返回当前计数的只读快照。
func (s *stats) Snapshot() (rx, tx, tcpOpen, tcpCur, udpCur, up, down, fail int64) {
	return s.rxPackets.Load(), s.txPackets.Load(), s.tcpOpened.Load(),
		s.tcpActive.Load(), s.udpActive.Load(), s.bytesUp.Load(),
		s.bytesDown.Load(), s.failures.Load()
}

// counterConn 统计读写字节数的 net.Conn 包装。
type counterConn struct {
	net.Conn
	up, down *atomic.Int64
}

func (c counterConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.down.Add(int64(n))
	}
	return n, err
}

func (c counterConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.up.Add(int64(n))
	}
	return n, err
}
