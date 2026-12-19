// Package loopback 提供「本机回环网络是否正常工作」的探测。
//
// 背景：部分 Windows 机器上装了安全软件（实测为火绒网络防护）或其它
// 过滤驱动后，127.0.0.1 上的 socket 行为会被改写——
//   - TCP 半关闭（shutdown(SHUT_WR)）之后，反向数据全部丢失，
//     表现为 io.Copy 报 "wsasend: An established connection was aborted"；
//   - UDP 回环完全不通，datagram 一去不回；
//   - 明文 HTTP 会被广告过滤器（实测 AdGuard 的 WFP 驱动）劫持：
//     回环上的回显数据被替换成 "502 Bad Gateway" 的拦截页，
//     对端甚至只收到 1 个字节。
//
// 这三种现象用 Python 裸 socket 同样能复现，与 Go、与本项目代码都无关；
// 真实网卡（非回环地址）上一切正常。
//
// 受影响的用例如果在这种机器上直接失败，会把环境问题误报成代码缺陷。
// 所以它们在开头调用本包的探测函数，环境不支持时跳过并写明原因。
package loopback

import (
	"net"
	"sync"
	"time"
)

// 探测结果缓存。同一进程里环境不会变，测一次就够。
var (
	halfCloseOnce sync.Once
	halfCloseOK   bool

	udpOnce sync.Once
	udpOK   bool

	httpOnce sync.Once
	httpOK   bool
)

// TCPHalfCloseSupported 报告 127.0.0.1 上的 TCP 半关闭是否正常。
//
// 正常语义：一侧 shutdown 写方向后，另一侧仍能继续发数据并被对端收到。
func TCPHalfCloseSupported() bool {
	halfCloseOnce.Do(func() {
		halfCloseOK = probeTCPHalfClose()
	})
	return halfCloseOK
}

// UDPLoopbackSupported 报告 127.0.0.1 上的 UDP 回环是否正常。
func UDPLoopbackSupported() bool {
	udpOnce.Do(func() {
		udpOK = probeUDP()
	})
	return udpOK
}

// HTTPLoopbackIntact 报告 127.0.0.1 上传送的明文 HTTP 是否会被改写。
//
// 广告过滤器（实测 AdGuard 的 WFP 驱动）会拦截回环上的 HTTP：
// 对端只收到 1 个字节，发送方拿回一个 502 拦截页。
// 任何「往回环写 HTTP、再读回来比对」的用例在这种机器上都会误报失败。
func HTTPLoopbackIntact() bool {
	httpOnce.Do(func() {
		httpOK = probeHTTP()
	})
	return httpOK
}

// probeTCPHalfClose 造一对回环 TCP 连接，验证半关闭后反向数据能送达。
func probeTCPHalfClose() bool {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return false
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
		return false
	}
	defer func() { _ = client.Close() }()

	var server net.Conn
	select {
	case server = <-accepted:
		defer server.Close()
	case <-time.After(3 * time.Second):
		return false
	}

	// 客户端写完就关写方向，模拟「没有更多要发的」。
	if _, err := client.Write([]byte("ping")); err != nil {
		return false
	}
	cw, ok := client.(*net.TCPConn)
	if !ok {
		return false
	}
	if err := cw.CloseWrite(); err != nil {
		return false
	}

	// 服务端读到数据后回写；客户端应当还能收到。
	buf := make([]byte, 4)
	_ = server.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := server.Read(buf); err != nil {
		return false
	}
	if _, err := server.Write([]byte("pong")); err != nil {
		return false
	}

	back := make([]byte, 4)
	_ = client.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := client.Read(back); err != nil {
		return false
	}
	return string(back) == "pong"
}

// probeUDP 造一个回环 UDP 回显服务器，验证 datagram 能来回。
func probeUDP() bool {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()

	echoed := make(chan struct{}, 1)
	go func() {
		buf := make([]byte, 64)
		n, addr, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		_, _ = conn.WriteToUDP(buf[:n], addr)
		select {
		case echoed <- struct{}{}:
		default:
		}
	}()

	client, err := net.DialUDP("udp", nil, conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		return false
	}
	defer func() { _ = client.Close() }()

	if _, err := client.Write([]byte("ping")); err != nil {
		return false
	}
	_ = client.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 64)
	if _, err := client.Read(buf); err != nil {
		return false
	}
	return true
}

// probeHTTP 在回环上发一个最小 HTTP 请求，校验对端收到的字节没被改写。
//
// 只用「对端收到的内容是否与发送的一致」判断，不关心应用语义；
// 广告过滤器替换响应体、截断请求都会让这条检查失败。
func probeHTTP() bool {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return false
	}
	defer ln.Close()

	const request = "GET / HTTP/1.1\r\nHost: probe.invalid\r\nConnection: close\r\n\r\n"

	received := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		buf := make([]byte, len(request))
		n, _ := c.Read(buf)
		received <- string(buf[:n])
	}()

	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		return false
	}
	defer func() { _ = client.Close() }()
	if _, err := client.Write([]byte(request)); err != nil {
		return false
	}

	select {
	case got := <-received:
		return got == request
	case <-time.After(3 * time.Second):
		return false
	}
}
