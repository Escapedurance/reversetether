package core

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

	"github.com/Escapedurance/reversetether/legacy/protocol"
)

// buildStack 组装用户态协议栈，并把「所有外发连接」交给隧道处理。
func (e *engine) buildStack(tunIPv4, tunIPv6 string) error {
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
		// 必须为 false：我们注入的是手机发出的「出站包」（源地址是虚拟网卡自己，
		// 目的地址是外网）。HandleLocal=true 时 netstack 会把这类包当成
		// 「本该由本地交付」的流量处理，直接丢掉，表现就是包能读到、
		// forwarder 却一次都不触发，一条隧道都建不起来。
		HandleLocal: false,
	})

	ep := channel.New(linkQueue, uint32(e.mtu), "")
	if err := s.CreateNIC(nicID, ep); err != nil {
		return fmt.Errorf("core: 创建虚拟网卡失败: %v", err)
	}
	// tun 没有真实链路层，不放开这两项的话，目的地址并非网卡地址的包会被丢弃。
	if err := s.SetPromiscuousMode(nicID, true); err != nil {
		return fmt.Errorf("core: 开启混杂模式失败: %v", err)
	}
	if err := s.SetSpoofing(nicID, true); err != nil {
		return fmt.Errorf("core: 开启地址伪装失败: %v", err)
	}

	// 给网卡配一个「内部」地址，且必须与手机 tun 网段（10.66.0.0/24）不同。
	//
	// 回包的目的地是手机 tun 的 10.66.0.1。如果 netstack 把 10.66.0.1
	// 当成自己的地址，回包会在协议栈内部环回、永远写不回 tun；
	// 而完全不给地址又会导致出站选不出源地址、包被丢弃。
	// 用一个不相干的内部地址，既满足出站寻址，又不会劫持 10.66.0.1。
	internalAddr := tcpip.AddrFrom4([4]byte{172, 31, 0, 1})
	if err := s.AddProtocolAddress(nicID, tcpip.ProtocolAddress{
		Protocol: ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddressWithPrefix{
			Address:   internalAddr,
			PrefixLen: 24,
		},
	}, stack.AddressProperties{}); err != nil {
		return fmt.Errorf("core: 配置内部地址失败: %v", err)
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

// installForwarders 用官方的 Forwarder 接管手机发起的每一条 TCP/UDP 流。
func (e *engine) installForwarders() {
	tcpFwd := tcp.NewForwarder(e.stack, 0, maxInFlight, func(r *tcp.ForwarderRequest) {
		id := r.ID()
		var wq waiter.Queue
		ep, err := r.CreateEndpoint(&wq)
		if err != nil {
			// 端点创建失败说明这条流本身不合法，回 RST 让手机侧尽快失败。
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
func (e *engine) serveTCP(client *gonet.TCPConn, id stack.TransportEndpointID) {
	defer client.Close()
	e.stats.tcpOpened.Add(1)
	e.stats.tcpActive.Add(1)
	defer e.stats.tcpActive.Add(-1)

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
func (e *engine) serveUDP(client *gonet.UDPConn, id stack.TransportEndpointID) {
	defer client.Close()
	e.stats.udpActive.Add(1)
	defer e.stats.udpActive.Add(-1)

	hdr := protocol.NewHeader(protocol.ProtoUDP, ipOf(id.LocalAddress), id.LocalPort)
	remote, err := e.dialTunnel(hdr)
	if err != nil {
		e.stats.failures.Add(1)
		e.logf("UDP %s 建流失败: %v", hdr.String(), err)
		return
	}
	defer remote.Close()

	buf := make([]byte, 65535)

	// 上行：手机 → 隧道。结束时关闭隧道写端，让下行循环随之退出。
	go func() {
		for {
			_ = client.SetReadDeadline(time.Now().Add(udpIdleTimeout))
			n, err := client.Read(buf)
			if err != nil {
				remote.Close()
				return
			}
			if err := protocol.WriteFrame(remote, buf[:n]); err != nil {
				remote.Close()
				return
			}
			e.stats.bytesUp.Add(int64(n))
		}
	}()

	// 下行：隧道 → 手机。
	for {
		_ = remote.SetReadDeadline(time.Now().Add(udpIdleTimeout))
		payload, err := protocol.ReadFrame(remote, buf)
		if err != nil {
			return
		}
		if _, err := client.Write(payload); err != nil {
			e.logf("UDP 回写手机失败: %v", err)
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
