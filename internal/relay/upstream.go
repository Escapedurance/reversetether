package relay

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SetUpstream 设置上游 HTTP 代理（如 127.0.0.1:7890），空表示直连。
//
// 启动后仍可调用：watchUpstream 会在运行中把漏掉的代理补上。
func (s *Server) SetUpstream(addr string) {
	s.mu.Lock()
	s.upstream = strings.TrimSpace(addr)
	s.mu.Unlock()
}

// Upstream 返回当前使用的上游代理，空表示直连。
func (s *Server) Upstream() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.upstream
}

// SetUpstreamProbe 注入「探测可用代理」的回调，配合 watchUpstream 使用。
// 传 nil 则不做运行期复查。
func (s *Server) SetUpstreamProbe(probe func() string) {
	s.upstreamProbe = probe
}

// SetUpstreamAttached 注入「代理被动态接上」的回调，用于顺带打开 DoT。
// 只在运行期接上时调用，启动时就有的上游不会触发。
func (s *Server) SetUpstreamAttached(fn func(addr string)) {
	s.upstreamAttached = fn
}

// SetUpstreamChecker 注入「这个代理还能用吗」的判定，连续失败达到阈值时先复核。
// 传 nil 则达到阈值就直接退回直连。
func (s *Server) SetUpstreamChecker(fn func(addr string) bool) {
	s.upstreamChecker = fn
}

// proxyFailLimit 是连续多少次「连不上代理」才判定它已经挂了。
//
// 只统计「连不到代理本身」（拒绝连接、写不进 CONNECT、读不到应答），
// 代理正常返回 4xx/5xx 不算——那多半是目标站点的问题，代理好得很。
const proxyFailLimit = 3

// noteProxySuccess 在成功建立一条经代理的连接后清零失败计数。
func (s *Server) noteProxySuccess() {
	if s.proxyFailStreak.Load() != 0 {
		s.proxyFailStreak.Store(0)
	}
}

// noteProxyFailure 记一次「连代理本身失败」，达到阈值后退回直连。
//
// 场景：Clash 被关掉 / 崩溃 / 换端口，中继还指着原来的 7890。
// 在修好之前每条连接都在拨一个没人监听的端口，手机侧表现为「隧道开着但全是失败」。
// 退回直连至少能让国内站点先恢复；代理再起来时 watchUpstream 会重新接上。
func (s *Server) noteProxyFailure(cause error) {
	if s.proxyFailStreak.Add(1) < proxyFailLimit {
		return
	}
	addr := s.Upstream()
	if addr == "" {
		s.proxyFailStreak.Store(0)
		return
	}
	// 只有代理进程真的不可用才降级。连续失败可能只是瞬时打满，
	// 复核一次能把误判挡在门外（代价只落在触发阈值的那条连接上）。
	if s.upstreamChecker != nil && s.upstreamChecker(addr) {
		s.proxyFailStreak.Store(0)
		return
	}
	s.dropUpstream(addr, cause)
}

// dropUpstream 退回直连：清上游、关 DoT、清 DNS 缓存。
//
// 一定要关 DoT：它连的是境外的 8.8.8.8:853，没有代理就根本握不上手，
// 留着它会让每次域名解析先卡满 6 秒超时再退化，比直连还慢。
//
// 返回 true 表示这次调用真的把上游摘掉了（并发调用时只有一个能摘）。
func (s *Server) dropUpstream(addr string, cause error) bool {
	s.mu.Lock()
	if s.upstream == "" || s.upstream != addr {
		s.mu.Unlock()
		return false
	}
	s.upstream = ""
	hadDoT := s.dotAddr != ""
	s.dotAddr, s.dotName = "", ""
	s.mu.Unlock()

	s.dnsCache.reset()
	s.drainDoTPool()
	s.proxyFailStreak.Store(0)

	s.warnf("连续 %d 次连不上上游代理 %s（%v），已临时退回直连：国内站点恢复，境外站点要等代理恢复"+
		"（每 30 秒复查，起来了会自动接上）", proxyFailLimit, SanitizeUpstreamAddr(addr), cause)
	if hadDoT {
		s.warnf("DoT 随之关闭（没有代理时连不上 8.8.8.8:853），DNS 暂时走本地")
	}
	return true
}

// upstreamCheckInterval 是运行期复查代理的间隔。
//
// 启动时只探一次太脆：只要 rvt 比 Clash / Bettbox 早起来几秒，那 5 秒窗口里
// 7890 还没开始监听，中继就会判定「直连」并一路直连下去——国内站点正常，
// 境外站点全超时，用户看到的是「隧道开着但打不开网页」。
// 30 秒复查一次，代理之后起来了也能自动接上，不用重启程序。
const upstreamCheckInterval = 30 * time.Second

// watchUpstream 定期复查：当前没有上游、又探测到可用代理时动态接上。
//
// 只在 upstream 为空时探测，正常接上的情况每 30 秒只是读一个字段，几乎无开销。
func (s *Server) watchUpstream(ctx context.Context, interval time.Duration) {
	if s.upstreamProbe == nil {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.Upstream() != "" {
				continue
			}
			addr := s.upstreamProbe()
			if addr == "" {
				continue
			}
			// 探测最坏要几秒，期间会话可能已经被停掉了，别往死掉的会话上挂配置。
			select {
			case <-ctx.Done():
				return
			default:
			}
			s.SetUpstream(addr)
			// 之前按直连解析出来的应答可能带着本地 DNS 的污染，必须丢掉。
			s.dnsCache.reset()
			s.logf("检测到本机代理 %s，已动态接入：之后新建的连接经它出网（此前按直连处理）", addr)
			if s.upstreamAttached != nil {
				s.upstreamAttached(addr)
			}
		}
	}
}

// SetDoTDNS 让中继用 DNS over TLS 代答手机的 53 端口查询。
//
// addr 是 DoT 服务器地址（如 8.8.8.8:853），serverName 是 TLS 证书上的
// 域名（如 dns.google）。连接会走 SetUpstream 配置的代理，因此境外 DoT
// 服务器也能用。手机侧需要关闭「私人 DNS」，否则 Android 会自己发 DoT，
// 查询不会经过这里。
//
// 运行期也可以调用：watchUpstream 接上代理后会通过回调把它打开。
func (s *Server) SetDoTDNS(addr, serverName string) {
	s.mu.Lock()
	s.dotAddr = strings.TrimSpace(addr)
	s.dotName = strings.TrimSpace(serverName)
	s.mu.Unlock()
}

// dotConfig 返回 DoT 地址与证书域名；未启用时 addr 为空。
func (s *Server) dotConfig() (addr, name string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.dotAddr, s.dotName
}

// dotEnabled 表示是否已启用 DoT 代答。
func (s *Server) dotEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.dotAddr != ""
}

// dial 建立到目标的连接；配置了上游代理就穿过它（支持 HTTP CONNECT 与 SOCKS5，含可选用户名密码鉴权）。
func (s *Server) dial(target string) (net.Conn, error) {
	// 取一次快照：同一条连接里不能前半程走直连、后半程走代理。
	up := s.Upstream()
	if up == "" {
		conn, err := s.dialer.Dial("tcp", target)
		if err != nil {
			return nil, err
		}
		tuneConn(conn)
		return conn, nil
	}

	spec, err := ParseUpstreamAddr(up)
	if err != nil || spec.HostPort == "" {
		spec = UpstreamSpec{Scheme: "http", HostPort: up}
	}

	if spec.Scheme == "socks5" {
		return s.dialSOCKS5TCP(spec, target)
	}

	conn, err := s.dialer.Dial("tcp", spec.HostPort)
	if err != nil {
		// 代理进程没了：这是「代理挂了」最干净的信号。
		s.noteProxyFailure(err)
		return nil, fmt.Errorf("连接上游代理 %s 失败: %w", spec.Display(), err)
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))

	req := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n" + spec.ProxyAuthHeader() + "\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		conn.Close()
		s.noteProxyFailure(err)
		return nil, err
	}

	// 手写 CONNECT 响应解析：标准库会把无 Content-Length 的响应当成
	// 「读到 EOF」的正文，一读就把隧道数据吃掉。
	// 使用池化的 bufio.Reader，握手完成后立即归还；绝大多数情况 Buffered()==0 直接返回裸 conn，
	// 避免为每条活跃 TCP 连接长期驻留 4 KiB 缓冲。
	br := connectReaderPool.Get().(*bufio.Reader)
	br.Reset(conn)
	releaseReader := func() {
		br.Reset(nil)
		connectReaderPool.Put(br)
	}

	status, err := br.ReadString('\n')
	if err != nil {
		releaseReader()
		conn.Close()
		s.noteProxyFailure(err)
		return nil, fmt.Errorf("读取上游响应失败: %w", err)
	}
	for i := 0; ; i++ {
		if i >= 64 {
			releaseReader()
			conn.Close()
			return nil, fmt.Errorf("上游代理响应头过多")
		}
		line, err := br.ReadString('\n')
		if err != nil {
			releaseReader()
			conn.Close()
			s.noteProxyFailure(err)
			return nil, fmt.Errorf("读取上游响应头失败: %w", err)
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	if !isHTTP200Status(status) {
		releaseReader()
		conn.Close()
		// 代理活着、只是拒绝这个目标，不算代理故障，不能累计。
		s.noteProxySuccess()
		return nil, fmt.Errorf("上游代理拒绝 %s: %s", target, strings.TrimSpace(status))
	}
	s.noteProxySuccess()

	var leftover []byte
	if n := br.Buffered(); n > 0 {
		leftover = make([]byte, n)
		_, _ = io.ReadFull(br, leftover)
	}
	releaseReader()

	_ = conn.SetDeadline(time.Time{})
	tuneConn(conn)
	if len(leftover) == 0 {
		return conn, nil
	}
	return &bufferedConn{Conn: conn, left: leftover}, nil
}

// dialSOCKS5TCP 通过上游 SOCKS5 代理建立 TCP CONNECT 隧道（支持无认证与 RFC 1929 用户名密码认证）。
func (s *Server) dialSOCKS5TCP(spec UpstreamSpec, target string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("非法目标 %q: %w", target, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("非法目标端口 %q", portStr)
	}

	conn, err := s.dialer.Dial("tcp", spec.HostPort)
	if err != nil {
		s.noteProxyFailure(err)
		return nil, fmt.Errorf("连接上游 SOCKS5 代理 %s 失败: %w", spec.Display(), err)
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))

	if err := socks5Handshake(conn, spec); err != nil {
		conn.Close()
		s.noteProxyFailure(err)
		return nil, err
	}

	req := make([]byte, 0, 7+len(host))
	req = append(req, 0x05, 0x01, 0x00) // VER=5, CMD=CONNECT, RSV=0
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			req = append(req, socksAtypIPv4)
			req = append(req, v4...)
		} else {
			req = append(req, socksAtypIPv6)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			conn.Close()
			return nil, fmt.Errorf("目标域名过长: %q", host)
		}
		req = append(req, socksAtypDomain, byte(len(host)))
		req = append(req, host...)
	}
	var portBuf [2]byte
	binary.BigEndian.PutUint16(portBuf[:], uint16(port))
	req = append(req, portBuf[:]...)

	if _, err := conn.Write(req); err != nil {
		conn.Close()
		s.noteProxyFailure(err)
		return nil, err
	}
	rep, err := readSOCKSReply(conn)
	if err != nil {
		conn.Close()
		s.noteProxyFailure(err)
		return nil, err
	}
	if rep.rep != 0x00 {
		conn.Close()
		s.noteProxySuccess()
		return nil, fmt.Errorf("上游 SOCKS5 代理拒绝 %s（rep=%d）", target, rep.rep)
	}
	s.noteProxySuccess()
	_ = conn.SetDeadline(time.Time{})
	tuneConn(conn)
	return conn, nil
}

// isHTTP200Status 严格校验 HTTP CONNECT 响应状态行是否为 200。
func isHTTP200Status(status string) bool {
	if !strings.HasPrefix(status, "HTTP/1.") {
		return false
	}
	sp := strings.IndexByte(status, ' ')
	if sp < 0 || sp+4 > len(status) {
		return false
	}
	code := status[sp+1 : sp+4]
	if code != "200" {
		return false
	}
	if sp+4 == len(status) {
		return true
	}
	next := status[sp+4]
	return next == ' ' || next == '\r' || next == '\n'
}

var connectReaderPool = sync.Pool{
	New: func() any {
		return bufio.NewReaderSize(nil, 4096)
	},
}

// bufferedConn 让握手阶段被预读出少量后续字节的连接继续可读，读空后直通底层 Conn。
type bufferedConn struct {
	net.Conn
	left []byte
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	if len(c.left) > 0 {
		n := copy(p, c.left)
		c.left = c.left[n:]
		if len(c.left) == 0 {
			c.left = nil
		}
		return n, nil
	}
	return c.Conn.Read(p)
}

// CloseWrite 透传给底层连接。
//
// 不实现这个方法的话，closeWrite 会退回整体 Close，把还在送数据的
// 反方向也一起掐掉；实现了才能既发 FIN 又保持半关闭。
func (c *bufferedConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Close()
}
