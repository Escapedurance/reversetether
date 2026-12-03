// Package proxy 实现电脑端的 HTTP 代理与 SOCKS5 代理。
//
// 这是"免 root 免安装"模式的数据通道：手机不需要装任何东西，
// 只需要把系统全局代理指向 adb reverse 过来的端口，
// 遵守系统代理的应用（浏览器、多数基于 OkHttp/HttpURLConnection 的应用）
// 就会把流量交给电脑，由电脑代为访问真实互联网。
//
// 域名解析发生在电脑这一侧：应用把域名原样交给代理，
// 由代理去解析，因此手机端完全不需要 DNS 配置。
package proxy

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Escapedurance/reversetether/internal/logs"
)

// Stats 是代理的运行统计。
type Stats struct {
	Active     int64 `json:"active"`
	Total      int64 `json:"total"`
	BytesUp    int64 `json:"bytesUp"`
	BytesDown  int64 `json:"bytesDown"`
	Failures   int64 `json:"failures"`
	HTTPConns  int64 `json:"httpConns"`
	SOCKSConns int64 `json:"socksConns"`
}

// Server 是 HTTP + SOCKS5 双协议代理服务。
type Server struct {
	hub *logs.Hub

	httpLn  net.Listener
	socksLn net.Listener

	dialer net.Dialer

	// upstream 是上游 HTTP 代理地址（如 "127.0.0.1:7890"），空表示直连。
	//
	// 手机借电脑上网时，电脑本身往往靠本地代理软件（Clash/V2Ray 等）翻墙。
	// 不接上游的话，代理会把手机流量直接丢给运营商出口：国内站点正常，
	// Google / Play 等全部超时，用户看到的就是"手机没网"。
	upstream string

	reverseProxy *httputil.ReverseProxy

	active     atomic.Int64
	total      atomic.Int64
	bytesUp    atomic.Int64
	bytesDown  atomic.Int64
	failures   atomic.Int64
	httpConns  atomic.Int64
	socksConns atomic.Int64

	closeOnce sync.Once
}

// New 创建一个代理服务。hub 用于输出运行日志，可为 nil。
func New(hub *logs.Hub) *Server {
	s := &Server{hub: hub}
	s.dialer = net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	s.initReverseProxy()
	return s
}

// SetUpstream 设置上游 HTTP 代理（形如 "127.0.0.1:7890"），必须在 Listen 之前调用。
//
// 传空串表示直连。
func (s *Server) SetUpstream(addr string) {
	s.upstream = strings.TrimSpace(addr)
	s.initReverseProxy()
}

// Upstream 返回当前上游代理地址，空表示直连。
func (s *Server) Upstream() string { return s.upstream }

func (s *Server) logf(format string, args ...any) {
	if s.hub != nil {
		s.hub.Info(format, args...)
	}
}

func (s *Server) warnf(format string, args ...any) {
	if s.hub != nil {
		s.hub.Warn(format, args...)
	}
}

// initReverseProxy 组装普通 HTTP 请求的转发器。
//
// 用标准库而不是手写转发，因为标准库已经处理了 hop-by-hop 头、
// 分块编码、压缩协商、重定向等一堆细节。
func (s *Server) initReverseProxy() {
	base := &http.Transport{
		DialContext:           s.dialer.DialContext,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	if s.upstream != "" {
		// 普通 HTTP 请求直接交给上游代理转发。
		if u, err := url.Parse("http://" + s.upstream); err == nil {
			base.Proxy = http.ProxyURL(u)
		}
	}

	transport := &countingTransport{
		base:  base,
		up:    &s.bytesUp,
		down:  &s.bytesDown,
		fails: &s.failures,
	}

	s.reverseProxy = &httputil.ReverseProxy{
		Transport: transport,
		Director: func(r *http.Request) {
			// 代理收到的请求是 absolute-URI 形式，转发时需要转回 origin-form。
			r.URL.Scheme = "http"
			if r.URL.Host == "" {
				r.URL.Host = r.Host
			}
			if r.URL.Path == "" {
				r.URL.Path = "/"
			}
			r.RequestURI = ""
			// Hop-by-hop 头不能转发给上游。
			r.Header.Del("Proxy-Connection")
			r.Header.Del("Proxy-Authenticate")
			r.Header.Del("Connection")
		},
	}
}

// ListenHTTP 启动 HTTP 代理监听。
func (s *Server) ListenHTTP(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("HTTP 代理监听 %s 失败: %w", addr, err)
	}
	s.httpLn = ln

	srv := &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 30 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	s.logf("HTTP 代理已监听 %s", ln.Addr())
	return nil
}

// ListenSOCKS 启动 SOCKS5 代理监听。
func (s *Server) ListenSOCKS(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("SOCKS5 代理监听 %s 失败: %w", addr, err)
	}
	s.socksLn = ln
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serveSOCKS(conn)
		}
	}()
	s.logf("SOCKS5 代理已监听 %s", ln.Addr())
	return nil
}

// HTTPAddr 返回 HTTP 代理的实际监听地址。
func (s *Server) HTTPAddr() string {
	if s.httpLn == nil {
		return ""
	}
	return s.httpLn.Addr().String()
}

// SOCKSAddr 返回 SOCKS5 代理的实际监听地址。
func (s *Server) SOCKSAddr() string {
	if s.socksLn == nil {
		return ""
	}
	return s.socksLn.Addr().String()
}

// Stats 返回当前统计。
func (s *Server) Stats() Stats {
	return Stats{
		Active:     s.active.Load(),
		Total:      s.total.Load(),
		BytesUp:    s.bytesUp.Load(),
		BytesDown:  s.bytesDown.Load(),
		Failures:   s.failures.Load(),
		HTTPConns:  s.httpConns.Load(),
		SOCKSConns: s.socksConns.Load(),
	}
}

// Close 关闭所有监听。
func (s *Server) Close() {
	s.closeOnce.Do(func() {
		if s.httpLn != nil {
			s.httpLn.Close()
		}
		if s.socksLn != nil {
			s.socksLn.Close()
		}
	})
}

// ServeHTTP 实现 http.Handler：处理代理请求。
//
// CONNECT 请求走隧道；其余请求交给 ReverseProxy 转发。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		s.handleConnect(w, r)
		return
	}

	// 普通 HTTP 请求同样计入连接统计。ReverseProxy 会为每个请求单独
	// 建立到目标的连接，所以这里按请求计数。
	s.active.Add(1)
	s.total.Add(1)
	s.httpConns.Add(1)
	defer s.active.Add(-1)

	s.reverseProxy.ServeHTTP(w, r)
}

// handleConnect 处理 CONNECT 隧道（浏览器访问 HTTPS 走这条）。
func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	target := r.Host
	if target == "" {
		target = r.URL.Host
	}
	if _, _, err := net.SplitHostPort(target); err != nil {
		target = net.JoinHostPort(target, "443")
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "无法建立隧道", http.StatusInternalServerError)
		return
	}

	remote, err := s.dial(target)
	if err != nil {
		s.failures.Add(1)
		s.warnf("CONNECT %s 失败: %v", target, err)
		http.Error(w, "无法连接目标", http.StatusBadGateway)
		return
	}
	defer remote.Close()

	client, _, err := hijacker.Hijack()
	if err != nil {
		s.failures.Add(1)
		return
	}
	defer client.Close()

	if _, err := client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		return
	}

	s.active.Add(1)
	s.total.Add(1)
	s.httpConns.Add(1)
	defer s.active.Add(-1)

	s.pipe(client, remote)
}

// countingTransport 统计代理转发的字节数。
type countingTransport struct {
	base  http.RoundTripper
	up    *atomic.Int64
	down  *atomic.Int64
	fails *atomic.Int64
}

func (t *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(r)
	if err != nil {
		t.fails.Add(1)
		return nil, err
	}
	if r.ContentLength > 0 {
		t.up.Add(r.ContentLength)
	}
	resp.Body = &countingBody{ReadCloser: resp.Body, n: t.down}
	return resp, nil
}

// countingBody 统计响应体字节数。
type countingBody struct {
	io.ReadCloser
	n *atomic.Int64
}

func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.n.Add(int64(n))
	}
	return n, err
}

// halfCloseGrace 是「一侧已结束、另一侧还没结束」时允许的宽限时间。
//
// 目标端收到 FIN 后不一定跟着断开（HTTP keep-alive 最典型），另一方向的
// io.Copy 会一直阻塞，流既不结束也不释放。到期强拆，避免连接堆积。
const halfCloseGrace = 30 * time.Second

// pipe 在两个连接之间做全双工转发并统计流量。
func (s *Server) pipe(client, remote net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	done := make(chan struct{})
	finished := make(chan struct{}, 2)

	go func() {
		defer wg.Done()
		n, _ := io.Copy(remote, client)
		s.bytesUp.Add(n)
		closeWrite(remote)
		finished <- struct{}{}
	}()
	go func() {
		defer wg.Done()
		n, _ := io.Copy(client, remote)
		s.bytesDown.Add(n)
		closeWrite(client)
		finished <- struct{}{}
	}()

	go func() {
		select {
		case <-finished:
			select {
			case <-time.After(halfCloseGrace):
				_ = client.Close()
				_ = remote.Close()
			case <-done:
			}
		case <-done:
		}
	}()

	wg.Wait()
	close(done)
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = c.Close()
}

// dial 建立到目标的连接。配置了上游代理就走上游的 CONNECT 隧道。
func (s *Server) dial(target string) (net.Conn, error) {
	if s.upstream == "" {
		return s.dialer.Dial("tcp", target)
	}
	return s.dialViaUpstream(target)
}

// dialViaUpstream 通过上游 HTTP 代理建立到 target 的隧道。
//
// 这里手写 CONNECT 而不复用 http.ReadResponse：CONNECT 响应没有
// Content-Length，标准库会把它当成「读到 EOF 为止」的正文，
// 一读就会把隧道里的业务数据吃掉，或者直接阻塞住。
func (s *Server) dialViaUpstream(target string) (net.Conn, error) {
	conn, err := s.dialer.Dial("tcp", s.upstream)
	if err != nil {
		return nil, fmt.Errorf("连接上游代理 %s 失败: %w", s.upstream, err)
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))

	if _, err := io.WriteString(conn, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\n"); err != nil {
		conn.Close()
		return nil, err
	}

	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("读取上游响应失败: %w", err)
	}
	// 读完剩余的响应头，遇到空行结束。
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			conn.Close()
			return nil, fmt.Errorf("读取上游响应头失败: %w", err)
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}

	// 状态行形如 "HTTP/1.1 200 Connection Established"。
	if !strings.Contains(status, " 200") {
		conn.Close()
		return nil, fmt.Errorf("上游代理拒绝 %s: %s", target, strings.TrimSpace(status))
	}

	_ = conn.SetDeadline(time.Time{})
	// ReadString 可能已经把隧道数据读进了缓冲，必须带着缓冲返回。
	return &bufferedConn{Conn: conn, r: br}, nil
}

// bufferedConn 让已被 bufio 预读的连接继续可读。
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// -------------------------------------------------------------- SOCKS5 代理

const (
	socksVersion5   = 0x05
	socksNoAuth     = 0x00
	socksCmdConnect = 0x01
	socksAddrIPv4   = 0x01
	socksAddrDomain = 0x03
	socksAddrIPv6   = 0x04
)

// serveSOCKS 处理一条 SOCKS5 连接。
//
// 只实现 CONNECT：UDP 转发需要 adb 支持 UDP 端口转发，当前 adb reverse 不支持，
// 所以 UDP 场景在免 root 模式下不可用，这里直接以"命令不支持"回应。
func (s *Server) serveSOCKS(client net.Conn) {
	defer client.Close()
	s.active.Add(1)
	s.total.Add(1)
	s.socksConns.Add(1)
	defer s.active.Add(-1)

	_ = client.SetDeadline(time.Now().Add(30 * time.Second))

	// 握手：VER, NMETHODS, METHODS...
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(client, hdr); err != nil {
		return
	}
	if hdr[0] != socksVersion5 {
		return
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(client, methods); err != nil {
		return
	}
	if _, err := client.Write([]byte{socksVersion5, socksNoAuth}); err != nil {
		return
	}

	// 请求：VER, CMD, RSV, ATYP, ADDR, PORT
	req := make([]byte, 4)
	if _, err := io.ReadFull(client, req); err != nil {
		return
	}
	if req[1] != socksCmdConnect {
		_, _ = client.Write([]byte{socksVersion5, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		s.failures.Add(1)
		return
	}

	var host string
	switch req[3] {
	case socksAddrIPv4:
		buf := make([]byte, 4)
		if _, err := io.ReadFull(client, buf); err != nil {
			return
		}
		host = net.IP(buf).String()
	case socksAddrIPv6:
		buf := make([]byte, 16)
		if _, err := io.ReadFull(client, buf); err != nil {
			return
		}
		host = net.IP(buf).String()
	case socksAddrDomain:
		l := make([]byte, 1)
		if _, err := io.ReadFull(client, l); err != nil {
			return
		}
		buf := make([]byte, int(l[0]))
		if _, err := io.ReadFull(client, buf); err != nil {
			return
		}
		host = string(buf)
	default:
		return
	}

	portBuf := make([]byte, 2)
	if _, err := io.ReadFull(client, portBuf); err != nil {
		return
	}
	port := int(portBuf[0])<<8 | int(portBuf[1])
	target := net.JoinHostPort(host, strconv.Itoa(port))

	_ = client.SetDeadline(time.Time{})

	remote, err := s.dial(target)
	if err != nil {
		s.failures.Add(1)
		s.warnf("SOCKS5 连接 %s 失败: %v", target, err)
		_, _ = client.Write([]byte{socksVersion5, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer remote.Close()

	// 成功应答：BND.ADDR/BND.PORT 用 0.0.0.0:0 占位即可。
	if _, err := client.Write([]byte{socksVersion5, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	s.pipe(client, remote)
}

// CheckPortFree 确认端口可用，供上层在启动前给出清晰报错。
func CheckPortFree(port int) error {
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return fmt.Errorf("端口 %d 已被占用", port)
	}
	ln.Close()
	return nil
}

// ErrClosed 表示服务已停止。
var ErrClosed = errors.New("代理已停止")

// Describe 返回一行描述，用于界面展示。
func (s *Server) Describe() string {
	parts := make([]string, 0, 2)
	if a := s.HTTPAddr(); a != "" {
		parts = append(parts, "HTTP "+a)
	}
	if a := s.SOCKSAddr(); a != "" {
		parts = append(parts, "SOCKS5 "+a)
	}
	return strings.Join(parts, " / ")
}
