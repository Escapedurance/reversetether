package devcore

import (
	"fmt"
	"io"
	"net"
	"sync"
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

// buildStack 组装用户态协议栈，并把「所有外发连接」交给隧道处理。
func (e *Engine) buildStack(tunIPv4, tunIPv6 string) error {
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
		// 必须是 false。打开时 netstack 会把「源地址是本机地址」的入站包当作
		// martian 丢掉（ipv4.handleValidatedPacket 里那段 HandleLocal 判断），
		// 而 tun 的地址 10.66.0.1 同时配在网卡上 —— 手机发出来的每一个包
		// 源地址都等于我们自己的地址，结果全部在 IP 层被静默丢弃：
		// 手机显示已连接、零流量、什么都打不开。
		//
		// 关掉它还顺带修好下行：HandleLocal 为 true 时，协议栈发往 10.66.0.1
		// 的回包会被本机环回，而不是写回 tun，手机同样收不到。
		HandleLocal: false,
	})

	ep := channel.New(linkQueue, uint32(e.mtu), "")
	if err := s.CreateNIC(nicID, ep); err != nil {
		return fmt.Errorf("devcore: 创建虚拟网卡失败: %v", err)
	}
	// tun 没有真实链路层，不放开这两项的话，目的地址并非网卡地址的包会被丢弃。
	if err := s.SetPromiscuousMode(nicID, true); err != nil {
		return fmt.Errorf("devcore: 开启混杂模式失败: %v", err)
	}
	if err := s.SetSpoofing(nicID, true); err != nil {
		return fmt.Errorf("devcore: 开启地址伪装失败: %v", err)
	}

	if addr, ones, err := parseCIDR(tunIPv4, 24); err == nil {
		var a4 [4]byte
		copy(a4[:], addr[:4])
		if err := s.AddProtocolAddress(nicID, tcpip.ProtocolAddress{
			Protocol: ipv4.ProtocolNumber,
			AddressWithPrefix: tcpip.AddressWithPrefix{
				Address:   tcpip.AddrFrom4(a4),
				PrefixLen: ones,
			},
		}, stack.AddressProperties{}); err != nil {
			return fmt.Errorf("devcore: 配置 IPv4 地址失败: %v", err)
		}
	}
	if addr, ones, err := parseCIDR(tunIPv6, 64); err == nil {
		if err := s.AddProtocolAddress(nicID, tcpip.ProtocolAddress{
			Protocol: ipv6.ProtocolNumber,
			AddressWithPrefix: tcpip.AddressWithPrefix{
				Address:   tcpip.AddrFrom16(addr),
				PrefixLen: ones,
			},
		}, stack.AddressProperties{}); err != nil {
			return fmt.Errorf("devcore: 配置 IPv6 地址失败: %v", err)
		}
	}

	s.SetRouteTable([]tcpip.Route{
		{Destination: header.IPv4EmptySubnet, NIC: nicID},
		{Destination: header.IPv6EmptySubnet, NIC: nicID},
	})

	e.stack = s
	e.linkEP = ep
	e.installForwarders()
	return nil
}

// installForwarders 用官方的 Forwarder 接管设备发起的每一条 TCP/UDP 流。
func (e *Engine) installForwarders() {
	tcpFwd := tcp.NewForwarder(e.stack, 0, maxInFlight, func(r *tcp.ForwarderRequest) {
		id := r.ID()
		var wq waiter.Queue
		ep, err := r.CreateEndpoint(&wq)
		if err != nil {
			// 端点创建失败说明这条流本身不合法，回 RST 让设备端尽快失败。
			r.Complete(true)
			return
		}
		r.Complete(false)
		go e.serveTCP(gonet.NewTCPConn(&wq, ep), id)
	})
	e.stack.SetTransportProtocolHandler(tcp.ProtocolNumber, tcpFwd.HandlePacket)

	udpFwd := udp.NewForwarder(e.stack, func(r *udp.ForwarderRequest) bool {
		id := r.ID()
		var wq waiter.Queue
		ep, err := r.CreateEndpoint(&wq)
		if err != nil {
			e.stats.failures.Add(1)
			return false
		}
		go e.serveUDP(gonet.NewUDPConn(&wq, ep), id)
		return true
	})
	e.stack.SetTransportProtocolHandler(udp.ProtocolNumber, udpFwd.HandlePacket)
}

// serveTCP 把一条 TCP 流双向接到隧道上。
func (e *Engine) serveTCP(client *gonet.TCPConn, id stack.TransportEndpointID) {
	defer client.Close()
	e.stats.tcpOpened.Add(1)
	e.stats.tcpActive.Add(1)
	defer e.stats.tcpActive.Add(-1)

	// Forwarder 的 ID 里 LocalAddress/LocalPort 是这条流要访问的目标地址与端口。
	hdr := protocol.NewHeader(protocol.ProtoTCP, ipOf(id.LocalAddress), id.LocalPort)
	remote, err := e.dialTunnel(hdr)
	if err != nil {
		e.stats.failures.Add(1)
		e.logf("TCP %s 建流失败: %v", hdr.String(), err)
		return
	}
	defer remote.Close()

	up := counterConn{Conn: remote, up: &e.stats.bytesUp, down: &e.stats.bytesDown}
	pipeBothWays(client, up)
}

// serveUDP 把一条 UDP 会话接到隧道上，载荷按帧传输。
func (e *Engine) serveUDP(client *gonet.UDPConn, id stack.TransportEndpointID) {
	defer client.Close()
	e.stats.udpActive.Add(1)
	defer e.stats.udpActive.Add(-1)

	hdr := protocol.NewHeader(protocol.ProtoUDP, ipOf(id.LocalAddress), id.LocalPort)
	remote, err := e.dialTunnel(hdr)
	if err != nil {
		e.stats.failures.Add(1)
		return
	}
	defer remote.Close()

	buf := make([]byte, 65535)

	// 上行：设备 → 隧道。结束时关闭隧道写端，让下行循环随之退出。
	go func() {
		for {
			_ = client.SetReadDeadline(time.Now().Add(udpIdleTimeout))
			n, err := client.Read(buf)
			if err != nil {
				remote.Close()
				return
			}
			if err := protocol.WriteFrame(remote, buf[:n]); err != nil {
				return
			}
			e.stats.bytesUp.Add(int64(n))
		}
	}()

	// 下行：隧道 → 设备。
	for {
		_ = remote.SetReadDeadline(time.Now().Add(udpIdleTimeout))
		payload, err := protocol.ReadFrame(remote, buf)
		if err != nil {
			return
		}
		if _, err := client.Write(payload); err != nil {
			return
		}
		e.stats.bytesDown.Add(int64(len(payload)))
	}
}

// pipeBothWays 做全双工拷贝，单侧 EOF 时只关闭对侧的写方向，
// 保留另一半继续把残留数据送完。
func pipeBothWays(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(a, b)
		closeWrite(a)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(b, a)
		closeWrite(b)
	}()
	wg.Wait()
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = c.Close()
}

// parseCIDR 解析 "10.66.0.1/24" 这类地址；不带前缀时使用默认前缀。
func parseCIDR(s string, defaultPrefix int) ([16]byte, int, error) {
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
