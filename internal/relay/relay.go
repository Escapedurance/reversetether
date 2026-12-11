// Package relay 是电脑端隧道中继服务。
//
// 它监听一个本地端口，接受手机通过 adb reverse 送过来的隧道连接：
// 每条连接开头是握手（目标地址 + 端口 + 协议），之后就是裸字节流。
// 中继据此在电脑上建立到目标的真实连接，双向搬运数据。
//
// 两种模式都用它：
//   - root 全隧道模式：手机端独立程序在设备上建立 tun，把 IP 包交给这里
//   - 传统 APK 模式：手机端 App 建立 tun 后连到这里
package relay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Escapedurance/reversetether/internal/logs"
	"github.com/Escapedurance/reversetether/internal/protocol"
)

// Server 是隧道中继服务。
type Server struct {
	dialer      net.Dialer
	upstreamDNS string
	dnsPort     string
	tunIP       string
	// rewriteDNS 让所有 53 端口流量都改发上游 DNS。
	//
	// root 模式下手机的 DNS 服务器由物理网络下发（运营商或路由器地址），
	// 电脑侧访问不到，原样转发必然超时。打开后不管手机把 DNS 指向哪里，
	// 中继都按上游 DNS 查询。App 模式下 DNS 本来就是我们下发的公网地址，
	// 不需要打开。
	rewriteDNS atomic.Bool
	verbose    bool
	// trace 打开逐流路由日志（环境变量 RVT_TRACE=1）。排查「某个 App 走隧道
	// 后不正常」时用：能看到每条 TCP 流嗅到的域名、走代理还是直连、每个 DNS 查询。
	// 默认关闭，否则日志会被正常流量淹没。
	trace bool
	hub   *logs.Hub

	// upstream 是上游 HTTP 代理（如 127.0.0.1:7890），空表示直连。
	//
	// 全隧道模式下手机的所有流量都由中继代为访问。电脑本身通常靠本地
	// 代理软件翻墙，中继不接上游的话，境外站点会一路超时——手机侧看到
	// 的就是"连上了但打不开网页"。
	//
	// mu 保护下面这几个会被运行期改写的字段（upstream / dotAddr / dotName）。
	//
	// 启动时写一次、之后 watchUpstream 还可能改，而每条隧道连接都在并发地读，
	// 没有锁就是数据竞争。
	mu       sync.RWMutex
	upstream string

	// authKey 是 32 字节隧道预共享会话密钥；requireAuth 为 true 时拒绝未认证的明文连接。
	authKey     []byte
	requireAuth bool

	// upstreamProbe 是「再找一个可用代理」的回调，由调用方注入（app.DetectUpstream）。
	//
	// 放在回调里而不是直接 import，是为了不让 relay 反向依赖 app：
	// 中继只管用代理，怎么探测是调用方的事。
	upstreamProbe func() string

	// upstreamAttached 在运行期动态接上代理后调用一次。
	//
	// 调用方借它把 DoT 一起打开：没有代理时 DoT 连不上（8.8.8.8:853 直连被墙），
	// 代理一到位就该切过去，否则 DNS 仍然走明文、境外域名继续被污染，
	// 表现就是「代理接上了但网站还是打不开」。
	upstreamAttached func(addr string)

	// upstreamChecker 判断某个代理此刻是否还能用（注入 app 的 CONNECT 探测）。
	//
	// 连续失败达到阈值时先复核一次：代理只是被瞬时打满、错误地判定成「已死」
	// 会让整条隧道白白退回直连，境外站点跟着全挂。
	upstreamChecker func(addr string) bool

	// proxyFailStreak 是「连代理本身」连续失败的次数，成功一次就清零。
	proxyFailStreak atomic.Int64

	// dotAddr/dotName 把手机的明文 DNS 改走 DNS over TLS。
	//
	// 本地 DNS 对境外域名普遍返回污染/屏蔽结果（例如把 instagram 指到
	// 127.0.0.1）。中继直接代答又只能看到 IP，所以这里做一次真正加密
	// 的递归查询，再把干净的结果交回手机。
	//
	// 同样受 mu 保护：运行期接上代理后会被改写。
	dotAddr string
	dotName string

	// dotPool 是 DoT 长连接的复用池。
	//
	// 每次查询都新建 TLS 连接的话，经代理握手要 1 秒以上；游戏登录阶段
	// 会并发解析十几个域名，串行 + 反复握手会把页面卡成"一直转圈"。
	dotPool chan net.Conn

	// dnsCache 缓存应答，避免同一域名被反复解析。
	dnsCache *dnsCache

	// halfClose 是半关闭的宽限时间，零值用 defaultHalfCloseGrace。
	// 只有测试会改它，避免为验证回收逻辑真等 30 秒。
	halfClose time.Duration

	// lnMu 保护 ln。Addr / Close / isSelfTarget 都可能从 Serve 之外的
	// goroutine 访问它（停止会话、界面查地址）。
	lnMu        sync.Mutex
	ln          net.Listener
	blockedPort atomic.Int32

	activeStreams atomic.Int64
	totalStreams  atomic.Int64
	bytesUp       atomic.Int64
	bytesDown     atomic.Int64
	failures      atomic.Int64
}

// NewServer 创建中继。upstreamDNS 为空时自动探测系统 DNS；
// tunIP 是手机侧虚拟网卡的地址，发往它的 53 端口会被改写为上游 DNS。
func NewServer(upstreamDNS, tunIP string, verbose bool, hub *logs.Hub) *Server {
	return &Server{
		dialer: net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		},
		upstreamDNS: upstreamDNS,
		dnsPort:     "53",
		tunIP:       tunIP,
		verbose:     verbose,
		trace:       os.Getenv("RVT_TRACE") != "",
		hub:         hub,
		dotPool:     make(chan net.Conn, 4),
		dnsCache:    newDNSCache(),
	}
}

// SetRewriteAllDNS 让所有 53 端口流量都改发上游 DNS（root 模式用）。
func (s *Server) SetRewriteAllDNS(on bool) {
	s.rewriteDNS.Store(on)
}

// shouldRewriteDNS 判断一条 53 端口流量是否要改发上游 DNS。
//
// 没有配置上游就谈不上改写：直接返回 false，交给下面按原目标转发，
// 至少不会把一个已经指向公网 DNS 的查询改坏。
func (s *Server) shouldRewriteDNS(hdr *protocol.Header) bool {
	if s.upstreamDNS == "" {
		return false
	}
	if s.rewriteDNS.Load() {
		return true
	}
	return s.tunIP != "" && hdr.IP().Equal(net.ParseIP(s.tunIP))
}

// SetAuthKey 配置隧道预共享密钥与是否强制加密认证。
// key 长度必须为 protocol.KeySize (32)；传 nil 表示关闭加密认证。
func (s *Server) SetAuthKey(key []byte, require bool) {
	s.mu.Lock()
	if len(key) == protocol.KeySize {
		cp := make([]byte, protocol.KeySize)
		copy(cp, key)
		s.authKey = cp
		s.requireAuth = require
	} else {
		s.authKey = nil
		s.requireAuth = false
	}
	s.mu.Unlock()
}

func (s *Server) authConfig() (key []byte, require bool) {
	s.mu.RLock()
	key = s.authKey
	require = s.requireAuth
	s.mu.RUnlock()
	return key, require
}

// SetBlockedPort 禁止手机通过隧道回连电脑本机的指定端口（如 WebAPI 管理端口）。
func (s *Server) SetBlockedPort(port int) {
	if port > 0 && port <= 65535 {
		s.blockedPort.Store(int32(port))
	}
}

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
	s.proxyFailStreak.Store(0)

	s.warnf("连续 %d 次连不上上游代理 %s（%v），已临时退回直连：国内站点恢复，境外站点要等代理恢复"+
		"（每 30 秒复查，起来了会自动接上）", proxyFailLimit, addr, cause)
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

// dial 建立到目标的连接；配置了上游代理就穿过它。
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

	conn, err := s.dialer.Dial("tcp", up)
	if err != nil {
		// 代理进程没了：这是「代理挂了」最干净的信号。
		s.noteProxyFailure(err)
		return nil, fmt.Errorf("连接上游代理 %s 失败: %w", up, err)
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))

	if _, err := io.WriteString(conn, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\n"); err != nil {
		conn.Close()
		s.noteProxyFailure(err)
		return nil, err
	}

	// 手写 CONNECT 响应解析：标准库会把无 Content-Length 的响应当成
	// 「读到 EOF」的正文，一读就把隧道数据吃掉。
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil {
		conn.Close()
		s.noteProxyFailure(err)
		return nil, fmt.Errorf("读取上游响应失败: %w", err)
	}
	for i := 0; ; i++ {
		if i >= 64 {
			conn.Close()
			return nil, fmt.Errorf("上游代理响应头过多")
		}
		line, err := br.ReadString('\n')
		if err != nil {
			conn.Close()
			s.noteProxyFailure(err)
			return nil, fmt.Errorf("读取上游响应头失败: %w", err)
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	if !isHTTP200Status(status) {
		conn.Close()
		// 代理活着、只是拒绝这个目标，不算代理故障，不能累计。
		s.noteProxySuccess()
		return nil, fmt.Errorf("上游代理拒绝 %s: %s", target, strings.TrimSpace(status))
	}
	s.noteProxySuccess()

	_ = conn.SetDeadline(time.Time{})
	tuneConn(conn)
	return &bufferedConn{Conn: conn, r: br}, nil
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

// bufferedConn 让已被 bufio 预读的连接继续可读。
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// CloseWrite 透传给底层连接。
//
// 不实现这个方法的话，closeWrite 会退回整体 Close，把还在送数据的
// 反方向也一起掐掉；实现了才能既发 FIN 又保持半关闭。
func (c *bufferedConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Conn.Close()
}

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
	s.lnMu.Lock()
	s.ln = ln
	s.lnMu.Unlock()
	go func() {
		<-ctx.Done()
		ln.Close()
	}()

	// 代理可能比本程序晚起来：运行期复查，缺了就补上。
	go s.watchUpstream(ctx, upstreamCheckInterval)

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
		// adb reverse 上来的连接承载着手机侧全部内层 TCP，
		// 缓冲太小会直接把吞吐钉在几十 KB/s。
		tuneConn(conn)
		go s.handle(conn)
	}
}

// Addr 返回实际监听地址。
func (s *Server) Addr() string {
	s.lnMu.Lock()
	ln := s.ln
	s.lnMu.Unlock()
	if ln == nil {
		return ""
	}
	return ln.Addr().String()
}

// Close 立即关闭监听端口。
//
// Serve 里「ctx 取消 → ln.Close()」是异步的（在独立 goroutine 中），
// 会话 Stop() 返回时端口可能还占着几毫秒。用户「停止后立刻再启动」
// 就会撞上「端口被占用」，看起来像程序没退干净。
//
// 这里提供同步关闭：Stop 调它，返回时端口已经可以复用。
func (s *Server) Close() error {
	s.lnMu.Lock()
	ln := s.ln
	s.lnMu.Unlock()
	if ln == nil {
		return nil
	}
	if err := ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}

// Stats 返回当前统计。
func (s *Server) Stats() (active, total, up, down, fail int64) {
	return s.activeStreams.Load(), s.totalStreams.Load(),
		s.bytesUp.Load(), s.bytesDown.Load(), s.failures.Load()
}

// isProbeClose 判断握手失败是否只是对端连上就断开（端口探活）。
func isProbeClose(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "reset") || strings.Contains(msg, "中止")
}

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}

	// 握手阶段加超时，避免半开连接堆积。
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	var magic [4]byte
	if _, err := io.ReadFull(conn, magic[:]); err != nil {
		// 连上就断开属于正常现象：手机端每 3 秒探一次中继是否还活着
		// （断链检测），这类连接读不到握手头。都记日志会把环形缓冲刷满，
		// 真正有用的错误反而被挤掉。
		if s.verbose && !isProbeClose(err) {
			s.logf("丢弃非法连接 %s: %v", conn.RemoteAddr(), err)
		}
		return
	}

	authKey, requireAuth := s.authConfig()
	var hdr *protocol.Header
	var streamConn net.Conn = conn

	switch string(magic[:]) {
	case protocol.SecureMagic:
		if len(authKey) != protocol.KeySize {
			if s.verbose {
				s.logf("拒绝未配置密钥的加密隧道连接 %s", conn.RemoteAddr())
			}
			return
		}
		var accept func(status uint8) (net.Conn, error)
		var err error
		hdr, accept, err = protocol.ServerSecureHandshake(conn, authKey)
		if err != nil {
			if s.verbose && !isProbeClose(err) {
				s.logf("拒绝未授权隧道连接 %s: %v", conn.RemoteAddr(), err)
			}
			return
		}
		streamConn = &handshakeStatusConn{Conn: conn, accept: accept}
	case protocol.Magic:
		if requireAuth {
			if s.verbose {
				s.logf("拒绝明文未认证连接 %s: %v", conn.RemoteAddr(), protocol.ErrPlainBlocked)
			}
			return
		}
		var err error
		hdr, err = protocol.ReadHeader(io.MultiReader(bytes.NewReader(magic[:]), conn))
		if err != nil {
			if s.verbose && !isProbeClose(err) {
				s.logf("丢弃非法连接 %s: %v", conn.RemoteAddr(), err)
			}
			return
		}
	default:
		if s.verbose {
			s.logf("丢弃非法连接 %s: %v", conn.RemoteAddr(), protocol.ErrBadMagic)
		}
		return
	}
	_ = conn.SetDeadline(time.Time{})

	s.totalStreams.Add(1)
	s.activeStreams.Add(1)
	defer s.activeStreams.Add(-1)

	switch hdr.Proto {
	case protocol.ProtoTCP:
		s.proxyTCP(streamConn, hdr)
	case protocol.ProtoUDP:
		s.proxyUDP(streamConn, hdr)
	case protocol.ProtoICMP:
		s.proxyICMP(streamConn, hdr)
	}
}

// handshakeStatusConn 在首次写入 1 字节状态码时自动完成加密握手并升级为 SecureConn。
type handshakeStatusConn struct {
	net.Conn
	accept   func(status uint8) (net.Conn, error)
	upgraded bool
}

func (c *handshakeStatusConn) Write(p []byte) (int, error) {
	if !c.upgraded {
		if len(p) != 1 {
			return 0, protocol.ErrAuthFailed
		}
		upgraded, err := c.accept(p[0])
		if err != nil {
			return 0, err
		}
		c.Conn = upgraded
		c.upgraded = true
		return 1, nil
	}
	return c.Conn.Write(p)
}

func (c *handshakeStatusConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Conn.Close()
}

// proxyICMP 处理一条 ICMP 回显请求。
//
// 握手顺序与 UDP 一致（先回状态字节、再收载荷），但一次握手只处理一个请求：
// 手机送来回显请求 → 中继用电脑的 IP 真的发一次回显 → 应答回传手机。
//
// 没有应答时回一个空帧，手机侧直接放弃，ping 自然表现为超时。
func (s *Server) proxyICMP(client net.Conn, hdr *protocol.Header) {
	if _, err := client.Write([]byte{protocol.StatusOK}); err != nil {
		return
	}
	if hdr.AddrType != protocol.AddrIPv4 {
		s.failures.Add(1)
		_ = protocol.WriteFrame(client, nil)
		return
	}

	buf := make([]byte, 65535)
	req, err := protocol.ReadFrame(client, buf)
	if err != nil {
		return
	}

	reply, err := echoRequest(hdr.IP(), req, icmpEchoTimeout)
	if err != nil {
		s.failures.Add(1)
		if s.verbose {
			s.logf("ICMP %s 失败: %v", hdr.IP(), err)
		}
		_ = protocol.WriteFrame(client, nil)
		return
	}

	if err := protocol.WriteFrame(client, reply); err != nil {
		return
	}
	s.bytesUp.Add(int64(len(req)))
	s.bytesDown.Add(int64(len(reply)))
}

// proxyTCP 为一条 TCP 流建立真实连接并做全双工转发。
func (s *Server) proxyTCP(client net.Conn, hdr *protocol.Header) {
	if s.isSelfTarget(hdr) {
		// 防止手机把包又绕回中继自身，形成无限回环。
		_, _ = client.Write([]byte{protocol.StatusRefused})
		s.failures.Add(1)
		return
	}

	// 手机的明文 DNS（Private DNS 关闭时）由中继加密代答。
	if hdr.Port == 53 && s.dotEnabled() {
		if _, err := client.Write([]byte{protocol.StatusOK}); err != nil {
			return
		}
		s.proxyDNSTCP(client)
		return
	}

	// root 模式下手机的 DNS 服务器是运营商/路由器地址，电脑侧连不上；
	// 没有 DoT 兜底时直接改发上游 DNS，走明文 53。
	if hdr.Port == 53 && s.shouldRewriteDNS(hdr) {
		s.proxyTCPTo(client, net.JoinHostPort(s.upstreamDNS, s.dnsPort))
		return
	}

	if s.Upstream() != "" {
		s.proxyTCPUpstream(client, hdr)
		return
	}

	s.proxyTCPTo(client, targetAddr(hdr))
}

// proxyTCPTo 直连目标并做全双工转发。
func (s *Server) proxyTCPTo(client net.Conn, addr string) {
	remote, err := s.dial(addr)
	if err != nil {
		_, _ = client.Write([]byte{protocol.StatusRefused})
		s.failures.Add(1)
		if s.verbose {
			s.logf("TCP %s 连接失败: %v", addr, err)
		}
		return
	}
	defer remote.Close()

	if _, err := client.Write([]byte{protocol.StatusOK}); err != nil {
		return
	}

	s.pipeStreams(client, remote)
}

// proxyTCPUpstream 在接入本机 HTTP 代理时转发一条 TCP 流。
//
// 手机的 tun 只送来目标 IP；直接拿 IP 去 CONNECT 的话，代理看不到域名，
// 既无法按域名规则分流，也纠正不了被污染的 DNS。这里先回 OK 让手机
// 发首包，从 TLS ClientHello 的 SNI 或 HTTP Host 里取回域名，再用
// 「域名:端口」去连上游。取不到域名（非 TLS/HTTP、服务器先说话）时
// 退回按 IP 连接。
func (s *Server) proxyTCPUpstream(client net.Conn, hdr *protocol.Header) {
	// 手机端收到 OK 之后才会发首包；先回 OK，避免双方互相等待。
	if _, err := client.Write([]byte{protocol.StatusOK}); err != nil {
		return
	}

	prefix := sniffPrefix(client)
	host := hdr.IP().String()
	named := false
	if name := sniffHost(prefix); name != "" {
		host = name
		named = true
	}
	target := net.JoinHostPort(host, strconv.Itoa(int(hdr.Port)))

	// 分流规则：能嗅到域名就按域名走，嗅不到（裸 TCP）就直连。
	//
	// 代理节点的出口通常在境外，有两类流量会因此失败：
	//   1. 国内服务（小红书、B 站等）：对海外 IP 做风控，请求被拒或返回空；
	//   2. 裸 TCP（游戏登录网关、私有二进制协议）：代理看不到域名，只能按
	//      IP 走境外节点，国内游戏服看到境外来源直接不应答，客户端表现为
	//      「网络连接失败」。
	// 后者无法用域名判断，所以取不到域名时一律先直连；直连不通再退回代理，
	// 兼顾确实需要代理的裸 TCP 场景。
	var remote net.Conn
	var err error
	if s.trace {
		route := "直连"
		if named && !isDomesticHost(host) {
			route = "代理"
		}
		s.logf("[trace] TCP %s (ip %s) → %s", target, hdr.IP(), route)
	}
	if named && !isDomesticHost(host) {
		remote, err = s.dial(target)
	} else {
		// 裸 TCP 直连给短超时：目标是黑洞时不必让手机干等 15 秒，
		// 快速失败后还有回退代理的机会。
		quick := s.dialer
		quick.Timeout = 5 * time.Second
		remote, err = quick.Dial("tcp", target)
		if err != nil && s.Upstream() != "" {
			// 直连失败就试代理，不区分「嗅不到域名」还是「国内域名」：
			// 国内名单是后缀启发式，误判（自建、跨境 CDN、被墙的国内域名）
			// 时如果不回退，用户看到的就是「这个 App 不走代理」。
			remote, err = s.dial(target)
		}
	}
	if err != nil {
		// 已经回过 OK，无法再改状态字节，只能断开让手机侧感知失败。
		s.failures.Add(1)
		if s.verbose {
			s.logf("TCP %s 连接失败: %v", target, err)
		}
		return
	}
	defer remote.Close()

	// 嗅探读到的首包必须原样转给目标，不能丢。
	if len(prefix) > 0 {
		n, err := remote.Write(prefix)
		s.bytesUp.Add(int64(n))
		if err != nil {
			return
		}
	}

	s.pipeStreams(client, remote)
}

const (
	sniffLimit = 4096
	// sniffWait 是等客户端首包的上限。手机上一条新流要走完 tun → 协议栈 →
	// adb reverse 才到中继，冷启动时 300ms 经常不够；超时就会拿不到域名，
	// 退化成「按 IP 直连」，境外 CDN 这样连必卡。1 秒足够，代价只落在
	// 「服务器先说话」的裸 TCP 上（最多多等 1 秒，随即直连）。
	sniffWait = 1 * time.Second
)

// sniffPrefix 读取首包用于识别域名，最多等 sniffWait 或 4 KiB。
// 返回的数据必须原样转给目标，不能丢。
func sniffPrefix(conn net.Conn) []byte {
	buf := make([]byte, 0, sniffLimit)
	tmp := make([]byte, 2048)
	deadline := time.Now().Add(sniffWait)
	for len(buf) < sniffLimit {
		want := len(tmp)
		if remain := sniffLimit - len(buf); remain < want {
			want = remain
		}
		_ = conn.SetReadDeadline(deadline)
		n, err := conn.Read(tmp[:want])
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			if sniffHost(buf) != "" {
				break
			}
		}
		if err != nil || !time.Now().Before(deadline) {
			break
		}
	}
	_ = conn.SetReadDeadline(time.Time{})
	return buf
}

// sniffHost 从首包中识别目标域名：优先 TLS SNI，其次 HTTP Host。
func sniffHost(b []byte) string {
	if h := sniffTLSSNI(b); h != "" {
		return h
	}
	return sniffHTTPHost(b)
}

// sniffTLSSNI 从 TLS ClientHello 里解析 server_name 扩展。
// 数据不完整时返回空串，调用方会继续攒首包。
func sniffTLSSNI(b []byte) string {
	if len(b) < 5 || b[0] != 0x16 || b[1] != 0x03 {
		return ""
	}
	p := 5                            // record header：type(1) + version(2) + length(2)
	if len(b) < p+4 || b[p] != 0x01 { // handshake type：client_hello
		return ""
	}
	p += 4 // handshake header

	if len(b) < p+2+32 { // client_version + random
		return ""
	}
	p += 2 + 32

	if len(b) < p+1 {
		return ""
	}
	p += 1 + int(b[p]) // session id

	if len(b) < p+2 {
		return ""
	}
	csLen := int(binary.BigEndian.Uint16(b[p:]))
	p += 2 + csLen // cipher suites

	if len(b) < p+1 {
		return ""
	}
	p += 1 + int(b[p]) // compression methods

	if len(b) < p+2 {
		return ""
	}
	extLen := int(binary.BigEndian.Uint16(b[p:]))
	p += 2
	end := p + extLen
	if end > len(b) {
		end = len(b)
	}

	for p+4 <= end {
		extType := binary.BigEndian.Uint16(b[p:])
		extSize := int(binary.BigEndian.Uint16(b[p+2:]))
		p += 4
		if p+extSize > end {
			break
		}
		if extType == 0x0000 && extSize >= 5 {
			// server_name: list_len(2) + name_type(1) + name_len(2) + name
			nameLen := int(binary.BigEndian.Uint16(b[p+3:]))
			if p+5+nameLen <= p+extSize {
				if host := normalizeHost(string(b[p+5 : p+5+nameLen])); validHost(host) {
					return host
				}
			}
		}
		p += extSize
	}
	return ""
}

// sniffHTTPHost 从 HTTP 请求头里解析 Host（零切片分配扫描）。
func sniffHTTPHost(b []byte) string {
	idx := bytes.Index(b, []byte("\r\n\r\n"))
	if idx < 0 {
		return ""
	}
	head := b[:idx]
	nl := bytes.Index(head, []byte("\r\n"))
	if nl < 0 || !isHTTPRequestLine(head[:nl]) {
		return ""
	}
	rest := head[nl+2:]
	for len(rest) > 0 {
		var line []byte
		if next := bytes.Index(rest, []byte("\r\n")); next >= 0 {
			line = rest[:next]
			rest = rest[next+2:]
		} else {
			line = rest
			rest = nil
		}
		if len(line) < 5 {
			continue
		}
		if (line[0] == 'H' || line[0] == 'h') &&
			(line[1] == 'O' || line[1] == 'o') &&
			(line[2] == 'S' || line[2] == 's') &&
			(line[3] == 'T' || line[3] == 't') &&
			line[4] == ':' {
			if host := normalizeHost(string(line[5:])); validHost(host) {
				return host
			}
		}
	}
	return ""
}

func isHTTPRequestLine(line []byte) bool {
	for _, m := range []string{
		"GET ", "POST ", "HEAD ", "PUT ", "DELETE ", "PATCH ",
		"OPTIONS ", "CONNECT ", "TRACE ",
	} {
		if bytes.HasPrefix(line, []byte(m)) {
			return true
		}
	}
	return false
}

// normalizeHost 去掉端口和 IPv6 方括号。
func normalizeHost(h string) string {
	h = strings.TrimSpace(h)
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	return h
}

// validHost 只接受可安全写进 CONNECT 请求的域名，IP 交给原路径处理。
func validHost(h string) bool {
	if h == "" || len(h) > 253 || net.ParseIP(h) != nil {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if c <= ' ' || c == '/' || c == '\\' || c == ':' ||
			c == '[' || c == ']' || c == '\r' || c == '\n' {
			return false
		}
	}
	return true
}

// proxyUDP 为一条 UDP 会话建立真实 socket，按帧搬运数据报。
func (s *Server) proxyUDP(client net.Conn, hdr *protocol.Header) {
	target := targetAddr(hdr)
	if hdr.Port == 53 && s.shouldRewriteDNS(hdr) {
		// 手机把 DNS 指到了虚拟网关（App 模式），或者是物理网络下发的
		// 不可达地址（root 模式），都改写到电脑真正能用的 DNS。
		target = net.JoinHostPort(s.upstreamDNS, s.dnsPort)
	}
	if hdr.Port == 53 && s.dotEnabled() {
		if _, err := client.Write([]byte{protocol.StatusOK}); err != nil {
			return
		}
		s.proxyDNSUDP(client)
		return
	}

	remote, route := s.dialUDP(target)
	if s.trace && hdr.Port != 53 {
		s.logf("[trace] UDP %s → %s", target, route)
	}
	if remote == nil {
		_, _ = client.Write([]byte{protocol.StatusFailed})
		s.failures.Add(1)
		return
	}
	defer remote.Close()

	if _, err := client.Write([]byte{protocol.StatusOK}); err != nil {
		return
	}

	upBp := udpBufPool.Get().(*[]byte)
	downBp := udpBufPool.Get().(*[]byte)
	defer udpBufPool.Put(upBp)
	defer udpBufPool.Put(downBp)
	upBuf := *upBp
	downBuf := *downBp

	var wg sync.WaitGroup
	wg.Add(2)

	// 手机 → 目标（两个方向各自持有独立缓冲，避免并发读写竞争）
	go func() {
		defer wg.Done()
		for {
			payload, err := protocol.ReadFrame(client, upBuf)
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
			n, err := remote.Read(downBuf)
			if err != nil {
				client.Close()
				return
			}
			if err := protocol.WriteFrame(client, downBuf[:n]); err != nil {
				return
			}
			s.bytesDown.Add(int64(n))
		}
	}()

	wg.Wait()
}

// proxyDNSUDP 把一条手机 UDP DNS 会话翻译成 DoT 查询。
func (s *Server) proxyDNSUDP(client net.Conn) {
	buf := make([]byte, 65535)
	for {
		query, err := protocol.ReadFrame(client, buf)
		if err != nil {
			return
		}
		if len(query) < 12 {
			continue
		}
		s.bytesUp.Add(int64(len(query)))

		resp := s.resolveDNS(query)
		if len(resp) == 0 {
			continue
		}
		if err := protocol.WriteFrame(client, resp); err != nil {
			return
		}
		s.bytesDown.Add(int64(len(resp)))
	}
}

// proxyDNSTCP 处理 DNS over TCP：帧格式是 2 字节长度 + DNS 报文。
func (s *Server) proxyDNSTCP(client net.Conn) {
	var hdr [2]byte
	for {
		_ = client.SetReadDeadline(time.Now().Add(30 * time.Second))
		if _, err := io.ReadFull(client, hdr[:]); err != nil {
			return
		}
		n := int(binary.BigEndian.Uint16(hdr[:]))
		if n < 12 {
			return
		}
		query := make([]byte, n)
		if _, err := io.ReadFull(client, query); err != nil {
			return
		}
		_ = client.SetReadDeadline(time.Time{})
		s.bytesUp.Add(int64(n))

		resp := s.resolveDNS(query)
		if len(resp) == 0 {
			return
		}
		out := make([]byte, 2+len(resp))
		binary.BigEndian.PutUint16(out[:2], uint16(len(resp)))
		copy(out[2:], resp)
		if _, err := client.Write(out); err != nil {
			return
		}
		s.bytesDown.Add(int64(len(resp)))
	}
}

// DNS 两路查询的等待上限。
const (
	// plainAnswerWait 是明文侧的最长等待。正常几十毫秒，留 3 秒兜住整网失联。
	plainAnswerWait = 3 * time.Second
	// dotAnswerWait 是加密侧的最长等待。DoT 要经境外代理，单次 1～4 秒。
	dotAnswerWait = 10 * time.Second
)

// shouldPreferDoT 判断启用 DoT 时是否应跳过国内明文 DNS、直接优先查 DoT。
//
// 国内明文 DNS 对境外域名（如 Google Play / gvt1 / YouTube）常在 20ms 内返回
// 被污染的公网 IP 或国内 CDN IP，仅靠「过滤私有/回环地址」拦不住；放行后会把
// 假 IP 缓存 5 分钟。TCP 还能靠 SNI 嗅探绕过，但 QUIC（UDP 443）按 IP 直连会
// 直接超时。因此启用 DoT 时，非国内白名单域名必须优先走 DoT；国内白名单域名
// 仍优先走明文 DNS，保持毫秒级响应与国内最优 CDN。
func shouldPreferDoT(dotOn bool, name string, hasName bool) bool {
	return dotOn && (!hasName || !isDomesticHost(name))
}

// resolveDNS 解析一条查询。
//
//   - 启用 DoT 且为非国内域名：优先走 DoT（经上游代理查 dns.google），彻底避免
//     国内明文 DNS 返回 GFW 污染公网 IP 或中国大陆 CDN IP 导致 QUIC/UDP 超时；
//     DoT 失败或超时时再回退明文 DNS。
//   - 国内白名单域名或未启用 DoT：明文优先（有 DoT 时并发兜底），保证国内
//     App 毫秒级解析与最优国内 CDN。
//
// AAAA 直接回 NODATA：手机的 tun 没有 IPv6 出路，返回 AAAA 只会让应用
// 先连 IPv6、超时后再回退，表现为"某些 App 转圈很久"。
func (s *Server) resolveDNS(query []byte) []byte {
	name, qt, hasName := qname(query)
	if s.trace && hasName {
		s.logf("[trace] DNS %s type=%d", name, qt)
	}
	if isAAAAQuery(query) {
		return dnsNoData(query)
	}
	if resp := s.dnsCache.get(query); resp != nil {
		return resp
	}

	type dnsResult struct {
		resp []byte
		err  error
	}
	dotOn := s.dotEnabled()
	if shouldPreferDoT(dotOn, name, hasName) {
		dotCh := make(chan dnsResult, 1)
		go func() {
			r, err := s.dotQuery(query)
			dotCh <- dnsResult{r, err}
		}()

		select {
		case r := <-dotCh:
			if r.err == nil && len(r.resp) >= 12 {
				s.dnsCache.put(query, r.resp)
				return matchID(query, r.resp)
			}
			if r.err != nil && s.verbose {
				s.logf("DoT 查询 %s 失败(%v)，回退明文 DNS", name, r.err)
			}
		case <-time.After(dotAnswerWait):
			if s.verbose {
				s.logf("DoT 查询 %s 超过 %s，回退明文 DNS", name, dotAnswerWait)
			}
		}

		if r, err := s.plainQuery(query); err == nil && len(r) >= 12 && !dnsSuspicious(query, r) {
			s.dnsCache.put(query, r)
			return matchID(query, r)
		}
		s.failures.Add(1)
		return dnsError(query, 2) // SERVFAIL
	}

	plainCh := make(chan dnsResult, 1)
	dotCh := make(chan dnsResult, 1)

	go func() {
		r, err := s.plainQuery(query)
		plainCh <- dnsResult{r, err}
	}()
	if dotOn {
		go func() {
			r, err := s.dotQuery(query)
			dotCh <- dnsResult{r, err}
		}()
	}

	var plainErr error
	select {
	case r := <-plainCh:
		if r.err == nil && len(r.resp) >= 12 && !dnsSuspicious(query, r.resp) {
			s.dnsCache.put(query, r.resp)
			return matchID(query, r.resp)
		}
		if r.err != nil {
			plainErr = r.err
		} else {
			plainErr = fmt.Errorf("可疑应答 %s", dnsBrief(r.resp))
		}
	case <-time.After(plainAnswerWait):
		plainErr = fmt.Errorf("明文 DNS 超时")
	}

	if s.verbose && plainErr != nil && hasName {
		s.logf("DNS 查 %s type=%d 明文不可用(%v)，改用加密 DNS", name, qt, plainErr)
	}

	if dotOn {
		select {
		case r := <-dotCh:
			if r.err == nil && len(r.resp) >= 12 {
				s.dnsCache.put(query, r.resp)
				return matchID(query, r.resp)
			}
			if r.err != nil && s.verbose {
				s.logf("DoT 查询失败: %v", r.err)
			}
		case <-time.After(dotAnswerWait):
			if s.verbose {
				s.logf("DoT 查询超过 %s，放弃本次解析", dotAnswerWait)
			}
		}
	}

	s.failures.Add(1)
	return dnsError(query, 2) // SERVFAIL
}

// dotQuery 从连接池取一条 DoT 连接完成查询；连接失效时换新连接重试一次。
func (s *Server) dotQuery(query []byte) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		conn, reused, err := s.acquireDoT()
		if err != nil {
			return nil, err
		}
		resp, err := dotExchange(conn, query)
		if err == nil {
			s.releaseDoT(conn)
			return resp, nil
		}
		conn.Close()
		lastErr = err
		// 池里拿到的连接可能已被服务器关掉，换新连接再试一次；
		// 新建的连接还失败就是真的连不通了，不再重试。
		if !reused {
			break
		}
	}
	return nil, lastErr
}

// acquireDoT 取一条可用的 DoT 连接，池空则新建。第二个返回值表示
// 这条连接是否来自复用池（复用的连接可能已经失效）。
func (s *Server) acquireDoT() (net.Conn, bool, error) {
	select {
	case c := <-s.dotPool:
		return c, true, nil
	default:
	}
	c, err := s.dialDoT()
	return c, false, err
}

// releaseDoT 把连接放回复用池；池满就关掉。
func (s *Server) releaseDoT(c net.Conn) {
	_ = c.SetDeadline(time.Time{})
	select {
	case s.dotPool <- c:
	default:
		c.Close()
	}
}

// dialDoT 建立到 DoT 服务器的 TLS 连接；配置了上游代理就走代理。
func (s *Server) dialDoT() (net.Conn, error) {
	dotAddr, dotName := s.dotConfig()
	raw, err := s.dial(dotAddr)
	if err != nil {
		return nil, fmt.Errorf("连接 DoT 服务器 %s 失败: %w", dotAddr, err)
	}

	conn := tls.Client(raw, &tls.Config{
		ServerName: dotName,
		MinVersion: tls.VersionTLS12,
	})
	// 经上游代理连境外 DoT，握手常常超过 3 秒；超时给太紧会把
	// "能解析"变成 "解析失败"，手机侧就是 UnknownHost。
	_ = conn.SetDeadline(time.Now().Add(6 * time.Second))
	if err := conn.Handshake(); err != nil {
		raw.Close()
		return nil, fmt.Errorf("DoT 握手失败: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

// dotExchange 在 DoT 连接上完成一次查询/响应。
func dotExchange(conn net.Conn, query []byte) ([]byte, error) {
	if len(query) == 0 || len(query) > 65535 {
		return nil, fmt.Errorf("DNS 查询长度非法: %d", len(query))
	}

	// 经境外代理，一次查询 1～4 秒是常态，抖一下就到 5 秒。
	// 超时设太紧会把「慢」判成「解析失败」，手机上直接表现为 UnknownHost。
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	defer conn.SetDeadline(time.Time{})

	msg := make([]byte, 2+len(query))
	binary.BigEndian.PutUint16(msg[:2], uint16(len(query)))
	copy(msg[2:], query)
	if _, err := conn.Write(msg); err != nil {
		return nil, err
	}

	var hdr [2]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint16(hdr[:]))
	if n < 12 {
		return nil, fmt.Errorf("DoT 响应长度非法: %d", n)
	}
	resp := make([]byte, n)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return nil, err
	}
	return resp, nil
}

// isAAAAQuery 判断一条 DNS 查询是不是 AAAA。
func isAAAAQuery(q []byte) bool {
	if len(q) < 12 || binary.BigEndian.Uint16(q[4:6]) != 1 {
		return false
	}

	p := 12
	for p < len(q) {
		l := int(q[p])
		if l == 0 {
			p++
			break
		}
		if l&0xc0 != 0 {
			return false
		}
		p += 1 + l
	}
	return p+4 <= len(q) && binary.BigEndian.Uint16(q[p:p+2]) == 28
}

// dnsReply 复制查询的头部与问题段，构造一个没有答案的响应。
func dnsReply(q []byte, rcode int) []byte {
	if len(q) < 12 || binary.BigEndian.Uint16(q[4:6]) != 1 {
		return nil
	}

	p := 12
	for p < len(q) {
		l := int(q[p])
		if l == 0 {
			p++
			break
		}
		if l&0xc0 != 0 {
			return nil
		}
		p += 1 + l
	}
	if p+4 > len(q) {
		return nil
	}
	p += 4 // qtype + qclass

	resp := make([]byte, p)
	copy(resp, q[:p])
	// QR=1，保留 opcode 与 RD；AA/TC 清零。
	resp[2] = 0x80 | (q[2] & 0x79)
	// RA=1，设置 rcode。
	resp[3] = 0x80 | byte(rcode&0x0f)
	binary.BigEndian.PutUint16(resp[4:6], 1)  // QDCOUNT
	binary.BigEndian.PutUint16(resp[6:8], 0)  // ANCOUNT
	binary.BigEndian.PutUint16(resp[8:10], 0) // NSCOUNT
	binary.BigEndian.PutUint16(resp[10:12], 0)
	return resp
}

func dnsNoData(q []byte) []byte           { return dnsReply(q, 0) }
func dnsError(q []byte, rcode int) []byte { return dnsReply(q, rcode) }

// isSelfTarget 判断目标是否就是中继自己或被禁止回连的本机管理端口，避免回环与越权访问。
func (s *Server) isSelfTarget(hdr *protocol.Header) bool {
	ip := hdr.IP()
	if bp := int(s.blockedPort.Load()); bp > 0 && hdr.Port == uint16(bp) && ip.IsLoopback() {
		return true
	}
	s.lnMu.Lock()
	ln := s.ln
	s.lnMu.Unlock()
	if ln == nil {
		return false
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return false
	}
	return hdr.Port == uint16(tcpAddr.Port) && ip.Equal(tcpAddr.IP)
}

func targetAddr(hdr *protocol.Header) string {
	return net.JoinHostPort(hdr.IP().String(), strconv.Itoa(int(hdr.Port)))
}

// defaultHalfCloseGrace 是「一侧已结束、另一侧还没结束」时允许的宽限时间。
//
// 半关闭是正确语义（HTTP 请求发完仍要收响应），但目标端不一定跟着断开：
// HTTP keep-alive、数据库连接池、IM 长连接收到 FIN 后仍会保持连接。
// 没有这个宽限，另一条 io.Copy 会永久阻塞在 read 上，流既不结束也不释放。
const defaultHalfCloseGrace = 30 * time.Second

// grace 返回实际使用的宽限时间。
func (s *Server) grace() time.Duration {
	if s.halfClose > 0 {
		return s.halfClose
	}
	return defaultHalfCloseGrace
}

var (
	copyBufPool = sync.Pool{
		New: func() any {
			b := make([]byte, 64*1024)
			return &b
		},
	}
	udpBufPool = sync.Pool{
		New: func() any {
			b := make([]byte, 65535)
			return &b
		},
	}
)

// pipeStreams 在隧道连接与真实连接之间做全双工转发。
//
// 单侧 EOF 只关对侧写方向，让残留数据继续送达；但一侧结束后启动宽限看门人，
// 到期直接强拆两端。以前只有 wg.Wait()，目标端不断开时这些流会永久占用
// 一个 fd、一条到上游代理的连接和一个 goroutine——手机上反复下载时越积越多，
// 把上游代理的并发额度吃满后，新流排队，表现就是「下一会儿就卡死」。
func (s *Server) pipeStreams(client, remote net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	done := make(chan struct{})
	finished := make(chan struct{}, 2)

	go func() {
		defer wg.Done()
		bp := copyBufPool.Get().(*[]byte)
		_, _ = io.CopyBuffer(countingWriter{remote, &s.bytesUp}, client, *bp)
		copyBufPool.Put(bp)
		closeWrite(remote)
		finished <- struct{}{}
	}()
	go func() {
		defer wg.Done()
		bp := copyBufPool.Get().(*[]byte)
		_, _ = io.CopyBuffer(countingWriter{client, &s.bytesDown}, remote, *bp)
		copyBufPool.Put(bp)
		closeWrite(client)
		finished <- struct{}{}
	}()

	go func() {
		select {
		case <-finished:
			select {
			case <-time.After(s.grace()):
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
	// 不支持半关闭的类型必须整体关闭：以前这里什么都不做，
	// 被 bufio 包装过的连接（bufferedConn）永远收不到 FIN，流直接泄漏。
	_ = c.Close()
}

// countingWriter 在转发的每一块数据上累加统计。
// 不能等 io.Copy 返回后再加：长连接（下载、视频）期间界面会一直显示 0。
type countingWriter struct {
	dst io.Writer
	n   *atomic.Int64
}

func (w countingWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	if n > 0 {
		w.n.Add(int64(n))
	}
	return n, err
}
