// Package main 是电脑端中继服务。
//
// 它监听一个本地端口，接受手机通过 adb reverse 送过来的隧道连接：
// 每条连接开头是握手（目标地址 + 端口 + 协议），之后就是裸字节流。
// 中继据此在电脑上建立到目标的真实连接，双向搬运数据。
package main

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Escapedurance/reversetether/mobile/protocol"
)

// Server 是隧道中继服务。
type Server struct {
	dialer      net.Dialer
	upstreamDNS string
	dnsPort     string
	tunIP       string
	verbose     bool

	ln net.Listener

	activeStreams atomic.Int64
	totalStreams  atomic.Int64
	bytesUp       atomic.Int64
	bytesDown     atomic.Int64
	failures      atomic.Int64
}

// NewServer 创建中继。upstreamDNS 为空时自动探测系统 DNS；
// tunIP 是手机侧虚拟网卡的地址，发往它的 53 端口会被改写为上游 DNS。
func NewServer(upstreamDNS, tunIP string, verbose bool) *Server {
	return &Server{
		dialer: net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		},
		upstreamDNS: upstreamDNS,
		dnsPort:     "53",
		tunIP:       tunIP,
		verbose:     verbose,
	}
}

// ListenAndServe 在 addr 上监听并处理隧道连接，直到 ctx 结束。
func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return s.Serve(ctx, ln)
}

// Serve 在已有的 listener 上提供服务，便于测试时使用随机端口。
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	s.ln = ln
	go func() {
		<-ctx.Done()
		ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return nil
			default:
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		go s.handle(conn)
	}
}

// Addr 返回实际监听地址。
func (s *Server) Addr() string {
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Stats 返回当前统计。
func (s *Server) Stats() (active, total, up, down, fail int64) {
	return s.activeStreams.Load(), s.totalStreams.Load(),
		s.bytesUp.Load(), s.bytesDown.Load(), s.failures.Load()
}

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}

	// 握手阶段加超时，避免半开连接堆积。
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	hdr, err := protocol.ReadHeader(conn)
	if err != nil {
		if s.verbose {
			logf("丢弃非法连接 %s: %v", conn.RemoteAddr(), err)
		}
		return
	}
	_ = conn.SetDeadline(time.Time{})

	s.totalStreams.Add(1)
	s.activeStreams.Add(1)
	defer s.activeStreams.Add(-1)

	switch hdr.Proto {
	case protocol.ProtoTCP:
		s.proxyTCP(conn, hdr)
	case protocol.ProtoUDP:
		s.proxyUDP(conn, hdr)
	}
}

// proxyTCP 为一条 TCP 流建立真实连接并做全双工转发。
func (s *Server) proxyTCP(client net.Conn, hdr *protocol.Header) {
	target := hdr.String()
	if s.isSelfTarget(hdr) {
		// 防止手机把包又绕回中继自身，形成无限回环。
		_, _ = client.Write([]byte{protocol.StatusRefused})
		s.failures.Add(1)
		return
	}

	remote, err := s.dialer.Dial("tcp", targetAddr(hdr))
	if err != nil {
		_, _ = client.Write([]byte{protocol.StatusRefused})
		s.failures.Add(1)
		if s.verbose {
			logf("TCP %s 连接失败: %v", target, err)
		}
		return
	}
	defer remote.Close()

	if _, err := client.Write([]byte{protocol.StatusOK}); err != nil {
		return
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		n, _ := io.Copy(remote, client)
		s.bytesUp.Add(n)
		closeWrite(remote)
	}()
	go func() {
		defer wg.Done()
		n, _ := io.Copy(client, remote)
		s.bytesDown.Add(n)
		closeWrite(client)
	}()
	wg.Wait()
}

// proxyUDP 为一条 UDP 会话建立真实 socket，按帧搬运数据报。
func (s *Server) proxyUDP(client net.Conn, hdr *protocol.Header) {
	target := targetAddr(hdr)
	if hdr.Port == 53 && s.tunIP != "" && hdr.IP().Equal(net.ParseIP(s.tunIP)) {
		// 手机把 DNS 指到了虚拟网关，这里改写到电脑真正能用的 DNS。
		target = net.JoinHostPort(s.upstreamDNS, s.dnsPort)
	}

	remote, err := net.Dial("udp", target)
	if err != nil {
		_, _ = client.Write([]byte{protocol.StatusFailed})
		s.failures.Add(1)
		return
	}
	defer remote.Close()

	if _, err := client.Write([]byte{protocol.StatusOK}); err != nil {
		return
	}

	buf := make([]byte, 65535)
	var wg sync.WaitGroup
	wg.Add(2)

	// 手机 → 目标
	go func() {
		defer wg.Done()
		for {
			payload, err := protocol.ReadFrame(client, buf)
			if err != nil {
				remote.Close()
				return
			}
			if _, err := remote.Write(payload); err != nil {
				return
			}
			s.bytesUp.Add(int64(len(payload)))
		}
	}()

	// 目标 → 手机
	go func() {
		defer wg.Done()
		for {
			_ = remote.SetReadDeadline(time.Now().Add(2 * time.Minute))
			n, err := remote.Read(buf)
			if err != nil {
				client.Close()
				return
			}
			if err := protocol.WriteFrame(client, buf[:n]); err != nil {
				return
			}
			s.bytesDown.Add(int64(n))
		}
	}()

	wg.Wait()
}

// isSelfTarget 判断目标是否就是中继自己，避免回环。
func (s *Server) isSelfTarget(hdr *protocol.Header) bool {
	if s.ln == nil {
		return false
	}
	tcpAddr, ok := s.ln.Addr().(*net.TCPAddr)
	if !ok {
		return false
	}
	return hdr.Port == uint16(tcpAddr.Port) && hdr.IP().Equal(tcpAddr.IP)
}

func targetAddr(hdr *protocol.Header) string {
	return net.JoinHostPort(hdr.IP().String(), strconv.Itoa(int(hdr.Port)))
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}
