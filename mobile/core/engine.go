// Package core is the device-side data plane for reverse tethering.
//
// Core stack, TCP/UDP forwarders and tunnel pipe logic live in the shared
// pkg/tuncore package; this package adapts them for Android VpnService and
// gomobile bindings (heartbeat, EAGAIN tun reads, ICMP bypass).
//
// NOTE: comments on exported symbols are deliberately English. gobind copies
// them into the generated Java, and javac on Windows defaults to GBK, which
// fails on UTF-8 Chinese comments. Keep exported docs ASCII.
package core

import (
	"context"
	"encoding/binary"
	"encoding/hex"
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
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/stack"

	"github.com/Escapedurance/reversetether/internal/protocol"
	"github.com/Escapedurance/reversetether/pkg/tuncore"
)

const (
	icmpTimeout       = 5 * time.Second
	heartbeatInterval = 3 * time.Second
	heartbeatTimeout  = 2 * time.Second
	heartbeatFailMax  = 3
	heartbeatGrace    = 10 * time.Second
)

var (
	checksum        = tuncore.Checksum
	fixICMPChecksum = tuncore.FixICMPChecksum
)

// Engine 持有一次隧道的全部运行时状态。
type engine struct {
	tunFD  int
	linkEP *channel.Endpoint
	stack  *stack.Stack

	relay     string
	mtu       int
	fwd       *tuncore.Forwarder
	startedAt time.Time

	closeOnce sync.Once
	closed    chan struct{}

	tunMu sync.Mutex

	stats tuncore.Stats
	logs  tuncore.RingLog
}

var (
	mu           sync.Mutex
	active       *engine
	linkLostFlag atomic.Bool
)

// Start launches the device-side tunnel core.
//
// tunFd is the descriptor owned by VpnService, mtu is usually 1500,
// relayAddr is the tunnel peer (the relay port on the PC after adb reverse),
// tunIPv4/tunIPv6 are the virtual interface addresses, e.g. "10.66.0.1/24"
// and "fd66::1/64".
func Start(tunFd int, mtu int, relayAddr, tunIPv4, tunIPv6 string) error {
	return StartWithKey(tunFd, mtu, relayAddr, tunIPv4, tunIPv6, "")
}

// StartWithKey launches the device-side tunnel core with an optional 64-char
// hex-encoded 256-bit pre-shared key for RVTS AES-256-GCM encryption.
func StartWithKey(tunFd int, mtu int, relayAddr, tunIPv4, tunIPv6, keyHex string) error {
	var authKey []byte
	if k := strings.TrimSpace(keyHex); k != "" {
		decoded, err := hex.DecodeString(k)
		if err != nil || len(decoded) != protocol.KeySize {
			return errors.New("core: invalid tunnel auth key")
		}
		authKey = decoded
	}
	mu.Lock()
	defer mu.Unlock()
	if active != nil {
		return errors.New("core: 已经处于运行状态")
	}
	e, err := newEngine(tunFd, mtu, relayAddr, tunIPv4, tunIPv6, authKey)
	if err != nil {
		return err
	}
	linkLostFlag.Store(false)
	active = e
	return nil
}

// LinkLost reports whether the tunnel was shut down automatically because the
// link to the PC relay disappeared (USB unplugged, PC shutdown, relay gone).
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

func newEngine(tunFd, mtu int, relayAddr, tunIPv4, tunIPv6 string, authKey []byte) (*engine, error) {
	if relayAddr == "" {
		return nil, errors.New("core: relay 地址不能为空")
	}
	if mtu <= 0 || mtu > 65535 {
		mtu = tuncore.DefaultMTU
	}

	dupFd, err := dupFD(tunFd)
	if err != nil {
		return nil, fmt.Errorf("core: 复制 tun fd 失败: %w", err)
	}

	s, ep, err := tuncore.BuildStack(tuncore.StackConfig{
		MTU:             mtu,
		TunIPv4:         tunIPv4,
		TunIPv6:         tunIPv6,
		UseInternalAddr: true,
	})
	if err != nil {
		closeFD(dupFd)
		return nil, err
	}

	e := &engine{
		tunFD:     dupFd,
		linkEP:    ep,
		stack:     s,
		relay:     relayAddr,
		mtu:       mtu,
		closed:    make(chan struct{}),
		startedAt: time.Now(),
	}
	e.fwd = &tuncore.Forwarder{
		RelayAddr: relayAddr,
		AuthKey:   authKey,
		UseMux:    true,
		Dialer: net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		},
		Stats: &e.stats,
		Logf:  e.logf,
	}
	e.fwd.Install(s, tuncore.MaxInFlight)

	go e.readLoop()
	go e.writeLoop()
	go e.heartbeat()
	e.logf("已连接中继 %s，MTU=%d，tun fd=%d", relayAddr, mtu, dupFd)
	return e, nil
}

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
		Stop()
		return
	}
}

// Close 关闭网卡、协议栈与 tun 句柄。
func (e *engine) Close() {
	e.closeOnce.Do(func() {
		close(e.closed)
		if e.fwd != nil {
			e.fwd.Close()
		}
		e.linkEP.Attach(nil)
		e.stack.Close()
		e.stack.Wait()
		closeFD(e.tunFD)
		e.logf("核心已停止")
	})
}

func (e *engine) readLoop() {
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
		raw := buf[:n]
		switch raw[0] >> 4 {
		case 4:
			if isEchoRequest(raw) {
				icmpCopy := make([]byte, n)
				copy(icmpCopy, raw)
				go e.handleICMP(icmpCopy)
				continue
			}
			// MakeWithData 内部会直接拷贝进 gVisor 池化 chunk，省去一次额外的切片分配与整包拷贝。
			pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
				Payload: buffer.MakeWithData(raw),
			})
			e.linkEP.InjectInbound(header.IPv4ProtocolNumber, pkt)
			e.stats.RxPackets.Add(1)
			pkt.DecRef()
		case 6:
			pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
				Payload: buffer.MakeWithData(raw),
			})
			e.linkEP.InjectInbound(header.IPv6ProtocolNumber, pkt)
			e.stats.RxPackets.Add(1)
			pkt.DecRef()
		}
	}
}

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

func (e *engine) handleICMP(pkt []byte) {
	ihl := int(pkt[0]&0x0f) * 4
	src := net.IP(pkt[12:16])
	dst := net.IP(pkt[16:20])
	msg := pkt[ihl:]

	id := binary.BigEndian.Uint16(msg[4:6])
	seq := binary.BigEndian.Uint16(msg[6:8])
	start := time.Now()

	conn, err := e.fwd.DialTunnel(protocol.NewHeader(protocol.ProtoICMP, dst, 0))
	if err != nil {
		e.stats.Failures.Add(1)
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
		return
	}

	fixICMPChecksum(reply)
	out := buildIPv4Packet(dst, src, reply)
	if err := e.writeTun(out); err != nil {
		e.logf("ICMP 应答写回 tun 失败: %v", err)
		return
	}
	e.logf("ICMP %s id=%d seq=%d 应答已写回（%v）", dst, id, seq,
		time.Since(start).Round(time.Millisecond))
}

func buildIPv4Packet(src, dst net.IP, payload []byte) []byte {
	pkt := make([]byte, 20+len(payload))
	pkt[0] = 0x45
	binary.BigEndian.PutUint16(pkt[2:4], uint16(len(pkt)))
	pkt[8] = 64
	pkt[9] = 1
	copy(pkt[12:16], src.To4())
	copy(pkt[16:20], dst.To4())
	copy(pkt[20:], payload)
	binary.BigEndian.PutUint16(pkt[10:12], checksum(pkt[:20]))
	return pkt
}

func (e *engine) writeLoop() {
	// 复用写缓冲并通过 AsViewList 零分配拼接，避免每包 pkt.ToView() 触发堆分配与 GC 停顿。
	writeBuf := make([]byte, 65536)
	for {
		pkt := e.linkEP.ReadContext(context.Background())
		if pkt == nil {
			e.logf("writeLoop: 网卡出队通道已关闭")
			return
		}
		out := copyPacketTo(writeBuf, pkt)
		pkt.DecRef()
		if len(out) == 0 {
			continue
		}
		if err := e.writeTun(out); err != nil {
			e.logf("写 tun 失败: %v", err)
			return
		}
	}
}

func copyPacketTo(dst []byte, pkt *stack.PacketBuffer) []byte {
	vl, offset := pkt.AsViewList()
	n := 0
	for v := vl.Front(); v != nil; v = v.Next() {
		s := v.AsSlice()
		if offset > 0 {
			if offset >= len(s) {
				offset -= len(s)
				continue
			}
			s = s[offset:]
			offset = 0
		}
		n += copy(dst[n:], s)
	}
	return dst[:n]
}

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
	e.stats.TxPackets.Add(1)
	return nil
}
