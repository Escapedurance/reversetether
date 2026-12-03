// Package devcore 是设备端的数据面：把 tun 上的 IP 包交给用户态协议栈处理，
// 再按流隧道转发到电脑端中继。
//
// 数据路径：
//
//	tun fd -> gVisor 用户态 TCP/IP 栈 -> 每条流一条隧道 TCP 连接
//	-> adb reverse -> 电脑中继 -> 真实互联网
//
// 用 gVisor netstack 而不是自研精简栈，是因为它已经提供了双栈 IPv4/IPv6、
// TCP 状态机、UDP 会话与 PMTU 处理，在手机上足够快，且不需要在 NDK 里写 C。
//
// 这个包同时服务两种部署方式：
//   - root 免安装模式：设备端独立 ELF 自行创建 tun 并配置路由
//   - 历史 APK 模式：Kotlin VpnService 建立 tun 后把 fd 交给这里
package devcore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/stack"

	"github.com/Escapedurance/reversetether/internal/protocol"
)

const (
	// nicID 是 netstack 中唯一一张虚拟网卡的编号。
	nicID tcpip.NICID = 1
	// defaultMTU 与 VpnService.Builder.setMtu 以及设备端 ip 命令保持一致。
	defaultMTU = 1500
	// maxInFlight 限制同时握手的 TCP 流数量，防止内存被大量 SYN 打爆。
	maxInFlight = 1024
	// linkQueue 是网卡与协议栈之间的收发队列长度。
	linkQueue = 1024
	// udpIdleTimeout 是 UDP 会话的无流量回收时间。
	udpIdleTimeout = 2 * time.Minute
)

// Config 是引擎的启动参数。
type Config struct {
	// TunFD 是 tun 设备文件描述符，由调用方负责创建与生命周期。
	TunFD int
	// MTU 是虚拟网卡 MTU，0 表示使用默认值 1500。
	MTU int
	// RelayAddr 是隧道对端地址，形如 "127.0.0.1:31416"。
	RelayAddr string
	// TunIPv4 是虚拟网卡 IPv4 地址，形如 "10.66.0.1/24"。
	TunIPv4 string
	// TunIPv6 是虚拟网卡 IPv6 地址，形如 "fd66::1/64"，可为空。
	TunIPv6 string
}

// Stats 是运行统计快照。
type Stats struct {
	RxPackets  int64 `json:"rxPackets"`
	TxPackets  int64 `json:"txPackets"`
	TCPOpened  int64 `json:"tcpOpened"`
	TCPActive  int64 `json:"tcpActive"`
	UDPActive  int64 `json:"udpActive"`
	BytesUp    int64 `json:"bytesUp"`
	BytesDown  int64 `json:"bytesDown"`
	Failures   int64 `json:"failures"`
	UptimeSecs int64 `json:"uptimeSecs"`
}

// Engine 持有一次隧道的全部运行时状态。
type Engine struct {
	tun    io.ReadWriteCloser
	linkEP *channel.Endpoint
	stack  *stack.Stack

	relay     string
	mtu       int
	dialer    net.Dialer
	startedAt time.Time

	// ctx 随 Close 一起取消，用来叫停 writeLoop 的阻塞读。
	ctx    context.Context
	cancel context.CancelFunc

	closeOnce sync.Once

	stats stats
	logs  ringLog
}

// New 创建并启动引擎。
//
// tunFd 由调用方创建：root 模式下是设备端自己 open /dev/net/tun 得到的，
// APK 模式下是 VpnService 交过来的 ParcelFileDescriptor。
func New(cfg Config) (*Engine, error) {
	// tun 的所有权在调用方，这里复制一份句柄，两边互不干扰。
	dupFd, err := dupFD(cfg.TunFD)
	if err != nil {
		return nil, fmt.Errorf("devcore: 复制 tun fd 失败: %w", err)
	}
	f := os.NewFile(uintptr(dupFd), "rvt-tun")
	if f == nil {
		closeFD(dupFd)
		return nil, errors.New("devcore: 包装 tun fd 失败")
	}

	e, err := newEngine(f, cfg)
	if err != nil {
		f.Close()
		return nil, err
	}
	return e, nil
}

// newEngine 用一份现成的 tun 句柄组装引擎。
//
// 单独抽出来是为了让测试能塞一个内存 tun：真实 tun 只有 Android / root
// 环境才有，桌面上不借这个口子，devcore 的任何行为都验不了（等于整个包
// 0 覆盖）。tun 的所有权在调用方：本函数出错时不关闭它。
func newEngine(tun io.ReadWriteCloser, cfg Config) (*Engine, error) {
	if cfg.RelayAddr == "" {
		return nil, errors.New("devcore: 隧道对端地址不能为空")
	}
	mtu := cfg.MTU
	if mtu <= 0 || mtu > 65535 {
		mtu = defaultMTU
	}

	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{
		tun:       tun,
		relay:     cfg.RelayAddr,
		mtu:       mtu,
		ctx:       ctx,
		cancel:    cancel,
		startedAt: time.Now(),
	}
	e.dialer.Timeout = 10 * time.Second
	e.dialer.KeepAlive = 30 * time.Second

	if err := e.buildStack(cfg.TunIPv4, cfg.TunIPv6); err != nil {
		return nil, err
	}

	go e.readLoop()
	go e.writeLoop()
	e.logf("已连接隧道对端 %s，MTU=%d", cfg.RelayAddr, mtu)
	return e, nil
}

// Close 关闭网卡、协议栈与 tun 句柄。
func (e *Engine) Close() {
	e.closeOnce.Do(func() {
		// 先取消上下文，让 writeLoop 从阻塞读里出来。
		e.cancel()
		e.linkEP.Attach(nil)
		e.stack.Close()
		e.stack.Wait()
		e.tun.Close()
		e.logf("数据面已停止")
	})
}

// Stats 返回当前统计快照。
func (e *Engine) Stats() Stats {
	rx, tx, opened, tcpCur, udpCur, up, down, fail := e.stats.Snapshot()
	return Stats{
		RxPackets:  rx,
		TxPackets:  tx,
		TCPOpened:  opened,
		TCPActive:  tcpCur,
		UDPActive:  udpCur,
		BytesUp:    up,
		BytesDown:  down,
		Failures:   fail,
		UptimeSecs: int64(time.Since(e.startedAt).Seconds()),
	}
}

// Logs 返回最近的日志行。
func (e *Engine) Logs() []string {
	return e.logs.dump()
}

// readLoop 把 tun 上的 IP 包注入协议栈。
func (e *Engine) readLoop() {
	buf := make([]byte, 65536)
	for {
		n, err := e.tun.Read(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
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
			e.linkEP.InjectInbound(header.IPv4ProtocolNumber, pkt)
			e.stats.rxPackets.Add(1)
		case 6:
			e.linkEP.InjectInbound(header.IPv6ProtocolNumber, pkt)
			e.stats.rxPackets.Add(1)
		}
		pkt.DecRef()
	}
}

// writeLoop 把协议栈产出的 IP 包写回 tun。
func (e *Engine) writeLoop() {
	for {
		// 必须用阻塞版：channel.Endpoint.Read() 是非阻塞的，队列为空时
		// 返回 nil。之前写成 `pkt := Read(); if pkt == nil { return }`，
		// 于是启动那一刻队列还没东西，goroutine 立刻退出 —— 下行流量
		// 从此再也没有人写回 tun，手机表现为「连上了但一个页面都打不开」。
		pkt := e.linkEP.ReadContext(e.ctx)
		if pkt == nil {
			return
		}
		view := pkt.ToView()
		if _, err := e.tun.Write(view.AsSlice()); err != nil {
			view.Release()
			pkt.DecRef()
			return
		}
		view.Release()
		pkt.DecRef()
		e.stats.txPackets.Add(1)
	}
}

// dialTunnel 建立一条隧道连接并完成握手。
func (e *Engine) dialTunnel(hdr protocol.Header) (net.Conn, error) {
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
