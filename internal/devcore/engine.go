// Package devcore 是设备端的数据面：把 tun 上的 IP 包交给用户态协议栈处理，
// 再按流隧道转发到电脑端中继。
//
// 核心协议栈与转发逻辑已统一抽至 pkg/tuncore，本包仅负责 root 模式的 tun 读写循环。
package devcore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/stack"

	"github.com/Escapedurance/reversetether/pkg/tuncore"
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
	// AuthKey 是 32 字节隧道预共享密钥；非空时启用 RVTS 加密与双向认证。
	AuthKey []byte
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
	tun       io.ReadWriteCloser
	linkEP    *channel.Endpoint
	stack     *stack.Stack
	relay     string
	mtu       int
	startedAt time.Time

	ctx    context.Context
	cancel context.CancelFunc

	closeOnce sync.Once

	stats tuncore.Stats
	logs  tuncore.RingLog
}

// New 创建并启动引擎。
func New(cfg Config) (*Engine, error) {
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

// newEngine 用一份现成的 tun 句柄组装引擎（便于测试注入内存 tun）。
func newEngine(tun io.ReadWriteCloser, cfg Config) (*Engine, error) {
	if cfg.RelayAddr == "" {
		return nil, errors.New("devcore: 隧道对端地址不能为空")
	}
	mtu := cfg.MTU
	if mtu <= 0 || mtu > 65535 {
		mtu = tuncore.DefaultMTU
	}

	s, ep, err := tuncore.BuildStack(tuncore.StackConfig{
		MTU:     mtu,
		TunIPv4: cfg.TunIPv4,
		TunIPv6: cfg.TunIPv6,
	})
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{
		tun:       tun,
		linkEP:    ep,
		stack:     s,
		relay:     cfg.RelayAddr,
		mtu:       mtu,
		ctx:       ctx,
		cancel:    cancel,
		startedAt: time.Now(),
	}

	fwd := &tuncore.Forwarder{
		RelayAddr: cfg.RelayAddr,
		AuthKey:   cfg.AuthKey,
		Dialer: net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		},
		Stats: &e.stats,
		Logf:  e.logf,
	}
	fwd.Install(s, tuncore.MaxInFlight)

	go e.readLoop()
	go e.writeLoop()
	e.logf("已连接隧道对端 %s，MTU=%d", cfg.RelayAddr, mtu)
	return e, nil
}

func (e *Engine) logf(format string, args ...any) {
	e.logs.Add(time.Now().Format("15:04:05") + " " + fmt.Sprintf(format, args...))
}

// Close 关闭网卡、协议栈与 tun 句柄。
func (e *Engine) Close() {
	e.closeOnce.Do(func() {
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
	return e.logs.Lines()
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
		payload := make([]byte, n)
		copy(payload, buf[:n])

		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
			Payload: buffer.MakeWithData(payload),
		})
		switch payload[0] >> 4 {
		case 4:
			e.linkEP.InjectInbound(header.IPv4ProtocolNumber, pkt)
			e.stats.RxPackets.Add(1)
		case 6:
			e.linkEP.InjectInbound(header.IPv6ProtocolNumber, pkt)
			e.stats.RxPackets.Add(1)
		}
		pkt.DecRef()
	}
}

// writeLoop 把协议栈产出的 IP 包写回 tun。
func (e *Engine) writeLoop() {
	for {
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
		e.stats.TxPackets.Add(1)
	}
}
