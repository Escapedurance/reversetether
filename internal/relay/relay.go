// Package relay 是电脑端隧道中继服务。
//
// 它监听一个本地端口，接受手机端 App（VpnService）通过 adb reverse 送过来的隧道连接：
// 每条连接开头是握手（支持 RVTS 加密、RVTM 多路复用与 RVTP 兼容协议），
// 之后按目标地址与分流策略在电脑上建立真实连接，双向搬运数据。
package relay

import (
	"context"
	"crypto/cipher"
	"errors"
	"net"
	"os"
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
	tunIPParsed net.IP
	// rewriteDNS 让所有 53 端口流量都改发上游 DNS。
	//
	// root 模式下手机的 DNS 服务器由物理网络下发（运营商或路由器地址），
	// 电脑侧访问不到，原样转发必然超时。打开后不管手机把 DNS 指向哪里，
	// 中继都按上游 DNS 查询。App 模式下 DNS 本来就是我们下发的公网地址，
	// 不需要打开。
	rewriteDNS atomic.Bool
	verbose    bool
	// trace 打开逐流路由日志（环境变量 RVT_TRACE=1 或界面开关）。排查「某个 App 走隧道
	// 后不正常」时用：能看到每条 TCP 流嗅到的域名、走代理还是直连、每个 DNS 查询。
	// 默认关闭，否则日志会被正常流量淹没。
	trace         atomic.Bool
	udpDirect     bool
	allowQUIC     bool
	enableIPv6    bool
	routeMode     string // "smart" | "proxy" | "direct"
	directDomains map[string]struct{}
	proxyDomains  map[string]struct{}
	hub           *logs.Hub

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
	authAEAD    cipher.AEAD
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

	// dotPool 是 DoT 长连接的复用池（带空闲时间淘汰，避免复用已断连的死 socket）。
	dotPool chan pooledDoTConn

	// plainDNSServers / plainDNSTargets 在启动时预计算，避免每次明文 DNS 查询分配 map/slice。
	plainDNSServers []string
	plainDNSTargets []string

	// dnsCache 缓存应答，避免同一域名被反复解析。
	dnsCache *dnsCache

	// dnsFlightMu/dnsInFlight 对并发中的同域名 DNS 查询做 singleflight 去重，
	// 避免 App 同时发起多条连接时重复触发慢速 DoT 查询。
	dnsFlightMu sync.Mutex
	dnsInFlight map[string]*dnsFlight

	// domesticIPMu/domesticIPs 记录国内白名单域名解析出的 IPv4 地址（10 分钟 TTL），
	// 让后续按裸 IP 发起的 UDP 流（如国内游戏 KCP、语音）直接走本机直连。
	domesticIPMu sync.RWMutex
	domesticIPs  map[[4]byte]time.Time

	// udpProbeMu 缓存上游 SOCKS5 代理是否真正可转发 UDP（避免代理接受 UDP ASSOCIATE
	// 后静默丢包形成黑洞，导致游戏 KCP/UDP 全挂）。
	udpProbeMu       sync.Mutex
	udpProbeUpstream string
	udpProbeOK       bool
	udpProbeAt       time.Time

	// halfClose 是半关闭的宽限时间，零值用 defaultHalfCloseGrace。
	// 只有测试会改它，避免为验证回收逻辑真等 30 秒。
	halfClose time.Duration

	// lnMu 保护 ln。Addr / Close 都可能从 Serve 之外的 goroutine 访问它。
	// listenAddr 缓存在原子指针中，让热路径 isSelfTarget 无锁读取。
	lnMu          sync.Mutex
	ln            net.Listener
	listenAddr    atomic.Pointer[net.TCPAddr]
	blockedPort   atomic.Int32
	blockLoopback atomic.Bool
	streamSem     chan struct{}

	activeStreams atomic.Int64
	tcpActive     atomic.Int64
	udpActive     atomic.Int64
	totalStreams  atomic.Int64
	bytesUp       atomic.Int64
	bytesDown     atomic.Int64
	failures      atomic.Int64

	// failLogMu 保护高频 TCP 拨号失败日志的窗口限流状态，避免手机端 P2P/PCDN 探测刷爆日志。
	failLogMu          sync.Mutex
	failLogWindowStart time.Time
	failLogWindowCount int
	failLogSuppressed  int

	// authLogMu 保护未认证/明文连接拒绝日志的窗口限流状态，避免手机端无密钥重连时刷爆日志。
	authLogMu          sync.Mutex
	authLogWindowStart time.Time
	authLogWindowCount int
	authLogSuppressed  int
}

type dnsFlight struct {
	done chan struct{}
	resp []byte
}

type Options struct {
	UpstreamDNS   string
	TunIP         string
	Verbose       bool
	Trace         bool
	UDPDirect     bool
	AllowQUIC     bool
	EnableIPv6    bool
	BlockLoopback bool
	MaxStreams    int
	RouteMode     string
	DirectDomains string
	ProxyDomains  string
	Hub           *logs.Hub
}

const defaultMaxStreams = 2048

type InternalState struct {
	Upstream        string
	RouteMode       string
	UDPMode         string
	ProxyFailStreak int64
	DoTAddr         string
	DoTPoolIdle     int
	DNSCacheEntries int
	AllowQUIC       bool
	EnableIPv6      bool
	Trace           bool
	ActiveStreams   int64
	TotalStreams    int64
	Failures        int64
}

func NewServerWithOptions(opt Options) *Server {
	rm := strings.TrimSpace(strings.ToLower(opt.RouteMode))
	if rm != "proxy" && rm != "direct" {
		rm = "smart"
	}
	maxStreams := opt.MaxStreams
	if maxStreams <= 0 {
		maxStreams = defaultMaxStreams
	}
	s := &Server{
		dialer: net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		},
		upstreamDNS:   opt.UpstreamDNS,
		dnsPort:       "53",
		tunIP:         opt.TunIP,
		tunIPParsed:   net.ParseIP(opt.TunIP),
		verbose:       opt.Verbose,
		udpDirect:     opt.UDPDirect,
		allowQUIC:     opt.AllowQUIC,
		enableIPv6:    opt.EnableIPv6,
		routeMode:     rm,
		directDomains: parseDomainSuffixSet(opt.DirectDomains),
		proxyDomains:  parseDomainSuffixSet(opt.ProxyDomains),
		hub:           opt.Hub,
		dotPool:       make(chan pooledDoTConn, 8),
		dnsCache:      newDNSCache(),
		dnsInFlight:   make(map[string]*dnsFlight),
		domesticIPs:   make(map[[4]byte]time.Time),
		streamSem:     make(chan struct{}, maxStreams),
	}
	s.trace.Store(opt.Trace)
	s.blockLoopback.Store(opt.BlockLoopback)
	s.plainDNSServers = buildDNSServers(opt.UpstreamDNS)
	s.plainDNSTargets = make([]string, len(s.plainDNSServers))
	for i, srv := range s.plainDNSServers {
		s.plainDNSTargets[i] = net.JoinHostPort(srv, "53")
	}
	return s
}

// SetTrace 运行期动态开关逐流路由日志。
func (s *Server) SetTrace(on bool) {
	s.trace.Store(on)
}

// shouldProxyHost 按当前分流模式与自定义域名规则判断目标域名是否应走上游代理。
func (s *Server) shouldProxyHost(host string) bool {
	if s.routeMode == "direct" {
		return false
	}
	if matchesSuffixSet(host, s.proxyDomains) {
		return true
	}
	if matchesSuffixSet(host, s.directDomains) {
		return false
	}
	if s.routeMode == "proxy" {
		return true
	}
	return !isDomesticHost(host)
}

func NewServer(upstreamDNS, tunIP string, verbose bool, hub *logs.Hub) *Server {
	return NewServerWithOptions(Options{
		UpstreamDNS: upstreamDNS,
		TunIP:       tunIP,
		Verbose:     verbose,
		Trace:       os.Getenv("RVT_TRACE") != "",
		UDPDirect:   os.Getenv("RVT_UDP_DIRECT") != "",
		AllowQUIC:   os.Getenv("RVT_ALLOW_QUIC") != "",
		Hub:         hub,
	})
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
	return s.tunIPParsed != nil && hdr.IP().Equal(s.tunIPParsed)
}

// SetAuthKey 配置隧道预共享密钥与是否强制加密认证。
// key 长度必须为 protocol.KeySize (32)；传 nil 表示关闭加密认证。
func (s *Server) SetAuthKey(key []byte, require bool) {
	s.mu.Lock()
	if len(key) == protocol.KeySize {
		cp := make([]byte, protocol.KeySize)
		copy(cp, key)
		aead, _ := protocol.NewPSKAEAD(cp)
		s.authKey = cp
		s.authAEAD = aead
		s.requireAuth = require
	} else {
		s.authKey = nil
		s.authAEAD = nil
		s.requireAuth = false
	}
	s.mu.Unlock()
}

func (s *Server) authConfig() (key []byte, aead cipher.AEAD, require bool) {
	s.mu.RLock()
	key = s.authKey
	aead = s.authAEAD
	require = s.requireAuth
	s.mu.RUnlock()
	return key, aead, require
}

// SetBlockedPort 禁止手机通过隧道回连电脑本机的指定端口（如 WebAPI 管理端口）。
func (s *Server) SetBlockedPort(port int) {
	if port > 0 && port <= 65535 {
		s.blockedPort.Store(int32(port))
	}
}

// SetBlockLoopback 开启后禁止隧道连接访问宿主机任意回环地址（127.0.0.0/8, ::1），防本机 SSRF。
func (s *Server) SetBlockLoopback(on bool) {
	s.blockLoopback.Store(on)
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

const (
	tcpFailLogWindow = 10 * time.Second
	tcpFailLogBurst  = 3
)

// logTCPDialFailure 记录 TCP 拨号失败，并对非 Trace 模式做 10 秒窗口限流汇总，
// 防止手机端 P2P/PCDN 批量探测不可达节点时把日志刷满。
func (s *Server) logTCPDialFailure(target string, err error) {
	if !s.verbose || s.hub == nil {
		return
	}
	if s.trace.Load() {
		s.logf("TCP %s 连接失败: %v", target, err)
		return
	}

	now := time.Now()
	s.failLogMu.Lock()
	var suppressed int
	if s.failLogWindowStart.IsZero() || now.Sub(s.failLogWindowStart) >= tcpFailLogWindow {
		suppressed = s.failLogSuppressed
		s.failLogWindowStart = now
		s.failLogWindowCount = 0
		s.failLogSuppressed = 0
	}
	emit := s.failLogWindowCount < tcpFailLogBurst
	if emit {
		s.failLogWindowCount++
	} else {
		s.failLogSuppressed++
	}
	s.failLogMu.Unlock()

	if suppressed > 0 {
		s.logf("最近 %s 内另有 %d 次 TCP 连接失败已折叠（多为不可达节点或未接上游代理，开启 Trace 可查看明细）",
			tcpFailLogWindow, suppressed)
	}
	if emit {
		s.logf("TCP %s 连接失败: %v", target, err)
	}
}

// logAuthReject 记录未认证/明文连接被拒日志，并做 10 秒窗口限流折叠，
// 防止手机端以无密钥或旧版明文模式重连时在数秒内刷出数百条重复日志。
func (s *Server) logAuthReject(kind string, remote net.Addr, err error) {
	if !s.verbose || s.hub == nil {
		return
	}
	now := time.Now()
	s.authLogMu.Lock()
	var suppressed int
	if s.authLogWindowStart.IsZero() || now.Sub(s.authLogWindowStart) >= tcpFailLogWindow {
		suppressed = s.authLogSuppressed
		s.authLogWindowStart = now
		s.authLogWindowCount = 0
		s.authLogSuppressed = 0
	}
	emit := s.authLogWindowCount < tcpFailLogBurst
	firstInWindow := s.authLogWindowCount == 0
	if emit {
		s.authLogWindowCount++
	} else {
		s.authLogSuppressed++
	}
	s.authLogMu.Unlock()

	if suppressed > 0 {
		s.warnf("最近 %s 内另有 %d 次未认证隧道连接被拒已折叠", tcpFailLogWindow, suppressed)
	}
	if emit {
		if firstInWindow {
			s.warnf("%s %s: %v（若刚在手机端手动重连，请在电脑端重新点击开启共享，或确认手机端 APK 已更新）", kind, remote, err)
		} else {
			s.logf("%s %s: %v", kind, remote, err)
		}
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
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		s.listenAddr.Store(tcpAddr)
	}
	s.lnMu.Unlock()
	go func() {
		<-ctx.Done()
		ln.Close()
		s.drainDoTPool()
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
	s.drainDoTPool()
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

func (s *Server) Stats() (active, total, up, down, fail int64) {
	return s.activeStreams.Load(), s.totalStreams.Load(),
		s.bytesUp.Load(), s.bytesDown.Load(), s.failures.Load()
}

func (s *Server) ProtocolActive() (tcp, udp int64) {
	return s.tcpActive.Load(), s.udpActive.Load()
}

func (s *Server) SnapshotState() InternalState {
	s.mu.RLock()
	upstream := s.upstream
	dotAddr := s.dotAddr
	s.mu.RUnlock()
	return InternalState{
		Upstream:        SanitizeUpstreamAddr(upstream),
		RouteMode:       s.routeMode,
		UDPMode:         s.UDPMode(),
		ProxyFailStreak: s.proxyFailStreak.Load(),
		DoTAddr:         dotAddr,
		DoTPoolIdle:     len(s.dotPool),
		DNSCacheEntries: s.dnsCache.len(),
		AllowQUIC:       s.allowQUIC,
		EnableIPv6:      s.enableIPv6,
		Trace:           s.trace.Load(),
		ActiveStreams:   s.activeStreams.Load(),
		TotalStreams:    s.totalStreams.Load(),
		Failures:        s.failures.Load(),
	}
}
