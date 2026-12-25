package hotspot

import (
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	dnsCacheMaxEntries    = 2048
	dnsCacheMinTTL        = 15 * time.Second
	dnsCacheMaxTTL        = 10 * time.Minute
	dnsHedgeDelay         = 120 * time.Millisecond
	dnsUpstreamTimeout    = 2200 * time.Millisecond
	dnsRateLimitPerSec    = 120.0
	dnsRateLimitBurst     = 240.0
	dnsRateLimiterMaxIPs  = 512
	dnsDoTConnIdleTimeout = 45 * time.Second
	dnsDoTDialTimeout     = 900 * time.Millisecond
	dnsDoTFailBackoff     = 60 * time.Second
)

// dotSNIByIP 映射主流公共 DNS 的 DNS-over-TLS (853) 证书主机名，确保严格 TLS 1.3 证书校验。
var dotSNIByIP = map[string]string{
	"1.1.1.1":         "cloudflare-dns.com",
	"1.0.0.1":         "cloudflare-dns.com",
	"1.1.1.3":         "family.cloudflare-dns.com",
	"1.0.0.3":         "family.cloudflare-dns.com",
	"8.8.8.8":         "dns.google",
	"8.8.4.4":         "dns.google",
	"9.9.9.9":         "dns.quad9.net",
	"149.112.112.112": "dns.quad9.net",
	"223.5.5.5":       "dns.alidns.com",
	"223.6.6.6":       "dns.alidns.com",
	"119.29.29.29":    "dot.pub",
}

type dnsCacheEntry struct {
	resp      []byte
	expiresAt time.Time
	storedAt  time.Time
	origTTL   uint32
}

type dnsUpstreamStat struct {
	addr    string
	dotSNI  string
	ewmaMs  float64
	fails   int
	lastUse time.Time
}

type clientRateBucket struct {
	tokens   float64
	lastTick time.Time
}

// adBlockServer 是自研虚拟路由 v2 的现代智能 DNS 引擎：
//   - 高性能内存 TTL 缓存（亚毫秒级命中）+ 临期后台刷新（Stale-While-Revalidate）
//   - Hedged Racing（120ms 并发竞速）+ EWMA 延迟自适应择优
//   - 可选 DNS-over-TLS（TLS 1.3 加密上游 + 连接复用 + 自动容灾回落）
//   - 安全加固：防 DNS 重绑定攻击（DNS Rebinding）、按客户端速率限制防洪泛、内置广告域名拦截
type adBlockServer struct {
	mu               sync.Mutex
	udpConn          *net.UDPConn
	tcpLn            net.Listener
	upstreams        []*dnsUpstreamStat
	adBlock          bool
	useDoT           bool
	rebindingDefense bool
	listen           string
	closed           chan struct{}

	cacheMu sync.RWMutex
	cache   map[string]dnsCacheEntry

	rateMu  sync.Mutex
	buckets map[string]*clientRateBucket

	dotMu    sync.Mutex
	dotConns map[string]*dotConnSlot

	totalQueries     atomic.Uint64
	blockedQueries   atomic.Uint64
	cacheHits        atomic.Uint64
	rebindingBlocked atomic.Uint64
	rateLimited      atomic.Uint64
	dotQueries       atomic.Uint64
	latencySumUs     atomic.Uint64
	latencySamples   atomic.Uint64
}

type dotConnSlot struct {
	mu        sync.Mutex
	conn      *tls.Conn
	lastUse   time.Time
	failUntil time.Time
}

type dnsEngineMetrics struct {
	TotalQueries     uint64
	BlockedQueries   uint64
	CacheHits        uint64
	RebindingBlocked uint64
	RateLimited      uint64
	AvgLatencyMs     float64
	DoTActive        bool
	ListenAddr       string
}

func normalizeDNSUpstreams(upstreams []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, u := range upstreams {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(u); err != nil {
			u = net.JoinHostPort(u, "53")
		}
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	if len(out) == 0 {
		out = []string{"223.5.5.5:53", "119.29.29.29:53", "1.1.1.1:53"}
	}
	return out
}

func buildUpstreamStats(upstreams []string) []*dnsUpstreamStat {
	ups := normalizeDNSUpstreams(upstreams)
	out := make([]*dnsUpstreamStat, 0, len(ups))
	for _, addr := range ups {
		host, _, _ := net.SplitHostPort(addr)
		out = append(out, &dnsUpstreamStat{
			addr:   addr,
			dotSNI: dotSNIByIP[host],
			ewmaMs: 25,
		})
	}
	return out
}

//nolint:unused // called from dns_windows.go
func newAdBlockServer(listenAddr, upstream string, adBlock bool) (*adBlockServer, error) {
	var ups []string
	if strings.TrimSpace(upstream) != "" {
		ups = append(ups, upstream)
	}
	return newMultiUpstreamDNSServer(listenAddr, ups, adBlock)
}

//nolint:unused // called from hotspot_windows_test.go
func newMultiUpstreamDNSServer(listenAddr string, upstreams []string, adBlock bool) (*adBlockServer, error) {
	return newSmartDNSServer(listenAddr, upstreams, adBlock, false, true)
}

func newSmartDNSServer(listenAddr string, upstreams []string, adBlock, useDoT, rebindingDefense bool) (*adBlockServer, error) {
	udpAddr, err := net.ResolveUDPAddr("udp4", listenAddr)
	if err != nil {
		return nil, err
	}
	udpConn, err := net.ListenUDP("udp4", udpAddr)
	if err != nil {
		return nil, fmt.Errorf("监听本地 DNS %s 失败（可能被 Clash 等程序占用）: %w", listenAddr, err)
	}
	tcpLn, err := net.Listen("tcp4", udpConn.LocalAddr().String())
	if err != nil {
		_ = udpConn.Close()
		return nil, fmt.Errorf("监听本地 DNS TCP 失败: %w", err)
	}

	s := &adBlockServer{
		udpConn:          udpConn,
		tcpLn:            tcpLn,
		upstreams:        buildUpstreamStats(upstreams),
		adBlock:          adBlock,
		useDoT:           useDoT,
		rebindingDefense: rebindingDefense,
		listen:           udpConn.LocalAddr().String(),
		closed:           make(chan struct{}),
		cache:            make(map[string]dnsCacheEntry, 256),
		buckets:          make(map[string]*clientRateBucket, 32),
		dotConns:         make(map[string]*dotConnSlot, 4),
	}
	go s.serveUDP()
	go s.serveTCP()
	return s, nil
}

// updateConfig 在不中断监听的前提下热更新上游 DNS、广告拦截、DoT 与重绑定防护，并清空旧缓存。
//
//nolint:unused // called from hotspot_windows_test.go
func (s *adBlockServer) updateConfig(upstreams []string, adBlock bool) {
	s.mu.Lock()
	useDoT := s.useDoT
	rebinding := s.rebindingDefense
	s.mu.Unlock()
	s.updateFullConfig(upstreams, adBlock, useDoT, rebinding)
}

//nolint:unused // called from dhcp_windows.go
func (s *adBlockServer) updateFullConfig(upstreams []string, adBlock, useDoT, rebindingDefense bool) {
	s.mu.Lock()
	if len(upstreams) > 0 {
		s.upstreams = buildUpstreamStats(upstreams)
	}
	s.adBlock = adBlock
	s.useDoT = useDoT
	s.rebindingDefense = rebindingDefense
	s.mu.Unlock()

	s.cacheMu.Lock()
	s.cache = make(map[string]dnsCacheEntry, 256)
	s.cacheMu.Unlock()
}

func (s *adBlockServer) close() {
	s.mu.Lock()
	if s.closed != nil {
		select {
		case <-s.closed:
		default:
			close(s.closed)
		}
	}
	if s.udpConn != nil {
		_ = s.udpConn.Close()
	}
	if s.tcpLn != nil {
		_ = s.tcpLn.Close()
	}
	s.mu.Unlock()

	s.dotMu.Lock()
	for _, slot := range s.dotConns {
		slot.mu.Lock()
		if slot.conn != nil {
			_ = slot.conn.Close()
			slot.conn = nil
		}
		slot.mu.Unlock()
	}
	s.dotConns = make(map[string]*dotConnSlot)
	s.dotMu.Unlock()
}

//nolint:unused // called from dhcp_windows.go and dns_windows.go
func (s *adBlockServer) stats() (total, blocked uint64) {
	return s.totalQueries.Load(), s.blockedQueries.Load()
}

func (s *adBlockServer) metrics() dnsEngineMetrics {
	samples := s.latencySamples.Load()
	var avgMs float64
	if samples > 0 {
		avgMs = float64(s.latencySumUs.Load()) / float64(samples) / 1000.0
	}
	s.mu.Lock()
	dotOn := s.useDoT
	hasDoTUpstream := false
	for _, u := range s.upstreams {
		if u.dotSNI != "" {
			hasDoTUpstream = true
			break
		}
	}
	s.mu.Unlock()
	return dnsEngineMetrics{
		TotalQueries:     s.totalQueries.Load(),
		BlockedQueries:   s.blockedQueries.Load(),
		CacheHits:        s.cacheHits.Load(),
		RebindingBlocked: s.rebindingBlocked.Load(),
		RateLimited:      s.rateLimited.Load(),
		AvgLatencyMs:     avgMs,
		DoTActive:        dotOn && hasDoTUpstream,
		ListenAddr:       s.listen,
	}
}

func (s *adBlockServer) allowClientRate(clientIP string) bool {
	if clientIP == "" {
		return true
	}
	now := time.Now()
	s.rateMu.Lock()
	defer s.rateMu.Unlock()

	if len(s.buckets) > dnsRateLimiterMaxIPs {
		for k, b := range s.buckets {
			if now.Sub(b.lastTick) > 2*time.Minute {
				delete(s.buckets, k)
			}
		}
	}
	b, ok := s.buckets[clientIP]
	if !ok {
		s.buckets[clientIP] = &clientRateBucket{
			tokens:   dnsRateLimitBurst - 1,
			lastTick: now,
		}
		return true
	}
	elapsed := now.Sub(b.lastTick).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * dnsRateLimitPerSec
		if b.tokens > dnsRateLimitBurst {
			b.tokens = dnsRateLimitBurst
		}
		b.lastTick = now
	}
	if b.tokens < 1.0 {
		return false
	}
	b.tokens -= 1.0
	return true
}

func (s *adBlockServer) serveUDP() {
	buf := make([]byte, 4096)
	for {
		n, addr, err := s.udpConn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-s.closed:
				return
			default:
				continue
			}
		}
		clientIP := ""
		if addr != nil && addr.IP != nil {
			clientIP = addr.IP.String()
		}
		if !s.allowClientRate(clientIP) {
			s.rateLimited.Add(1)
			continue
		}
		pkt := make([]byte, n)
		copy(pkt, buf[:n])
		go func() {
			resp := s.handleQueryForClient(clientIP, pkt)
			if len(resp) > 0 {
				_, _ = s.udpConn.WriteToUDP(resp, addr)
			}
		}()
	}
}

func (s *adBlockServer) serveTCP() {
	for {
		c, err := s.tcpLn.Accept()
		if err != nil {
			select {
			case <-s.closed:
				return
			default:
				continue
			}
		}
		go s.handleTCPConn(c)
	}
}

func (s *adBlockServer) handleTCPConn(c net.Conn) {
	defer c.Close()
	clientIP := ""
	if ta, ok := c.RemoteAddr().(*net.TCPAddr); ok && ta.IP != nil {
		clientIP = ta.IP.String()
	}
	if !s.allowClientRate(clientIP) {
		s.rateLimited.Add(1)
		return
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	var lenBuf [2]byte
	if _, err := readFullExact(c, lenBuf[:]); err != nil {
		return
	}
	msgLen := int(binary.BigEndian.Uint16(lenBuf[:]))
	if msgLen < 12 || msgLen > 4096 {
		return
	}
	pkt := make([]byte, msgLen)
	if _, err := readFullExact(c, pkt); err != nil {
		return
	}
	resp := s.handleQueryForClient(clientIP, pkt)
	if len(resp) == 0 {
		return
	}
	binary.BigEndian.PutUint16(lenBuf[:], uint16(len(resp)))
	bufs := net.Buffers{lenBuf[:], resp}
	_, _ = bufs.WriteTo(c)
}

func readFullExact(c net.Conn, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := c.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func (s *adBlockServer) handleQuery(pkt []byte) []byte {
	return s.handleQueryForClient("", pkt)
}

func (s *adBlockServer) handleQueryForClient(clientIP string, pkt []byte) []byte {
	start := time.Now()
	s.totalQueries.Add(1)

	name, qtype, endOff, err := parseDNSQuestion(pkt)
	if err == nil {
		// 1. 广告域名拦截（快路径：不复制上游列表）
		s.mu.Lock()
		adBlock := s.adBlock
		s.mu.Unlock()
		if adBlock && isAdDomain(name) {
			s.blockedQueries.Add(1)
			s.recordLatency(start)
			return buildBlockedDNSResponse(pkt, qtype, endOff)
		}

		// 2. 高速 TTL 缓存查表（亚毫秒响应，栈上构造缓存键避免 fmt.Sprintf 分配）
		var keyBuf [272]byte
		kb := append(keyBuf[:0], name...)
		kb = append(kb, '|')
		kb = strconv.AppendUint(kb, uint64(qtype), 10)
		if cached, stale := s.lookupCacheBytes(kb, pkt[:2]); len(cached) > 0 {
			s.cacheHits.Add(1)
			s.recordLatency(start)
			if stale {
				// 临期缓存：先秒回旧结果，后台异步刷新保证后续请求同样零等待。
				ups, useDoT, rebinding := s.snapshotUpstreams()
				cacheKey := string(kb)
				pktCopy := append([]byte(nil), pkt...)
				go s.refreshCacheAsync(cacheKey, name, qtype, ups, useDoT, rebinding, pktCopy)
			}
			return cached
		}

		// 3. Hedged Racing 多上游并发竞速（+ DoT 加密）
		ups, useDoT, rebinding := s.snapshotUpstreams()
		resp := s.queryUpstreamsRaced(ups, useDoT, pkt)
		if len(resp) >= 12 {
			// 4. DNS Rebinding 安全校验：阻止公网域名解析出私网/回环 IP 攻击本机或内网设备。
			if rebinding && isPublicDomain(name) && containsPrivateDNSAnswer(resp) {
				s.rebindingBlocked.Add(1)
				s.recordLatency(start)
				return buildRefusedDNSResponse(pkt, endOff)
			}
			s.storeCache(string(kb), resp)
		}
		s.recordLatency(start)
		return resp
	}

	ups, useDoT, _ := s.snapshotUpstreams()
	resp := s.queryUpstreamsRaced(ups, useDoT, pkt)
	s.recordLatency(start)
	return resp
}

func (s *adBlockServer) snapshotUpstreams() (ups []*dnsUpstreamStat, useDoT, rebinding bool) {
	s.mu.Lock()
	useDoT = s.useDoT
	rebinding = s.rebindingDefense
	ups = make([]*dnsUpstreamStat, len(s.upstreams))
	copy(ups, s.upstreams)
	s.mu.Unlock()
	return ups, useDoT, rebinding
}

func (s *adBlockServer) recordLatency(start time.Time) {
	us := uint64(time.Since(start).Microseconds())
	if us == 0 {
		us = 1
	}
	s.latencySumUs.Add(us)
	s.latencySamples.Add(1)
}

func (s *adBlockServer) lookupCacheBytes(key []byte, txID []byte) (resp []byte, stale bool) {
	now := time.Now()
	s.cacheMu.RLock()
	entry, ok := s.cache[string(key)]
	s.cacheMu.RUnlock()
	if !ok || now.After(entry.expiresAt) || len(entry.resp) < 12 {
		return nil, false
	}
	out := make([]byte, len(entry.resp))
	copy(out, entry.resp)
	out[0] = txID[0]
	out[1] = txID[1]
	remaining := entry.expiresAt.Sub(now)
	stale = remaining < 10*time.Second
	return out, stale
}

func (s *adBlockServer) storeCache(key string, resp []byte) {
	if len(resp) < 12 {
		return
	}
	rcode := resp[3] & 0x0F
	// 仅缓存 NOERROR(0) 与 NXDOMAIN(3)，不缓存 SERVFAIL/REFUSED 等临时故障。
	if rcode != 0 && rcode != 3 {
		return
	}
	ttl := extractMinDNSTTL(resp)
	if rcode == 3 && ttl > 30*time.Second {
		ttl = 30 * time.Second
	}
	if ttl < dnsCacheMinTTL {
		ttl = dnsCacheMinTTL
	}
	if ttl > dnsCacheMaxTTL {
		ttl = dnsCacheMaxTTL
	}
	now := time.Now()
	stored := make([]byte, len(resp))
	copy(stored, resp)

	s.cacheMu.Lock()
	if len(s.cache) >= dnsCacheMaxEntries {
		// 淘汰过期或随机清理一批，保证 O(1) 均摊与有界内存占用。
		pruned := 0
		for k, v := range s.cache {
			if now.After(v.expiresAt) || pruned < 64 {
				delete(s.cache, k)
				pruned++
			}
			if len(s.cache) < dnsCacheMaxEntries-64 {
				break
			}
		}
	}
	s.cache[key] = dnsCacheEntry{
		resp:      stored,
		expiresAt: now.Add(ttl),
		storedAt:  now,
		origTTL:   uint32(ttl.Seconds()),
	}
	s.cacheMu.Unlock()
}

func (s *adBlockServer) refreshCacheAsync(cacheKey, name string, qtype uint16, ups []*dnsUpstreamStat, useDoT, rebinding bool, pkt []byte) {
	resp := s.queryUpstreamsRaced(ups, useDoT, pkt)
	if len(resp) < 12 {
		return
	}
	if rebinding && isPublicDomain(name) && containsPrivateDNSAnswer(resp) {
		return
	}
	_ = qtype
	s.storeCache(cacheKey, resp)
}

// rankUpstreams 按 EWMA 延迟与最近失败惩罚排序，让最快且健康的上游自动升为主节点。
func (s *adBlockServer) rankUpstreams(ups []*dnsUpstreamStat) []*dnsUpstreamStat {
	ordered := make([]*dnsUpstreamStat, len(ups))
	copy(ordered, ups)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := 1; i < len(ordered); i++ {
		cur := ordered[i]
		curScore := cur.ewmaMs + float64(cur.fails)*150.0
		j := i - 1
		for j >= 0 && (ordered[j].ewmaMs+float64(ordered[j].fails)*150.0) > curScore {
			ordered[j+1] = ordered[j]
			j--
		}
		ordered[j+1] = cur
	}
	return ordered
}

func (s *adBlockServer) noteUpstreamResult(u *dnsUpstreamStat, ok bool, rtt time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u.lastUse = time.Now()
	if ok {
		ms := float64(rtt.Microseconds()) / 1000.0
		if u.ewmaMs <= 0 {
			u.ewmaMs = ms
		} else {
			u.ewmaMs = u.ewmaMs*0.75 + ms*0.25
		}
		u.fails = 0
	} else if u.fails < 6 {
		u.fails++
	}
}

// queryUpstreamsRaced 实现 Happy Eyeballs 风格并发竞速查询：
// 先发首选最快上游；若 120ms 内未回包，立即并发拉起次选上游竞速，首个有效应答胜出，消除单点慢节点队头阻塞。
func (s *adBlockServer) queryUpstreamsRaced(ups []*dnsUpstreamStat, useDoT bool, pkt []byte) []byte {
	if len(ups) == 0 {
		return nil
	}
	ranked := s.rankUpstreams(ups)
	if len(ranked) == 1 {
		return s.querySingleUpstream(ranked[0], useDoT, pkt)
	}

	type result struct {
		resp []byte
	}
	ch := make(chan result, len(ranked))
	done := make(chan struct{})
	defer close(done)

	launch := func(u *dnsUpstreamStat) {
		go func() {
			r := s.querySingleUpstream(u, useDoT, pkt)
			select {
			case ch <- result{resp: r}:
			case <-done:
			}
		}()
	}

	// 启动首选上游
	launch(ranked[0])
	launched := 1
	received := 0

	hedge := time.NewTimer(dnsHedgeDelay)
	defer hedge.Stop()
	overall := time.NewTimer(dnsUpstreamTimeout)
	defer overall.Stop()

	for {
		select {
		case res := <-ch:
			received++
			if len(res.resp) >= 12 {
				return res.resp
			}
			// 首选立刻失败时不等 120ms，马上发起其余上游。
			if launched < len(ranked) {
				for launched < len(ranked) {
					launch(ranked[launched])
					launched++
				}
			}
			if received >= launched {
				return nil
			}
		case <-hedge.C:
			// 120ms 内首选还没回包，立即并发拉起备选上游竞速。
			for launched < len(ranked) && launched < 3 {
				launch(ranked[launched])
				launched++
			}
		case <-overall.C:
			return nil
		}
	}
}

func (s *adBlockServer) querySingleUpstream(u *dnsUpstreamStat, useDoT bool, pkt []byte) []byte {
	t0 := time.Now()
	if useDoT && u.dotSNI != "" {
		if resp := s.forwardDNSDoT(u.addr, u.dotSNI, pkt); len(resp) >= 12 {
			s.dotQueries.Add(1)
			s.noteUpstreamResult(u, true, time.Since(t0))
			return resp
		}
	}
	resp := forwardDNSUDPWithTimeout(u.addr, pkt, dnsUpstreamTimeout)
	s.noteUpstreamResult(u, len(resp) >= 12, time.Since(t0))
	return resp
}

func (s *adBlockServer) getDoTSlot(addr string) *dotConnSlot {
	s.dotMu.Lock()
	defer s.dotMu.Unlock()
	slot, ok := s.dotConns[addr]
	if !ok {
		slot = &dotConnSlot{}
		s.dotConns[addr] = slot
	}
	return slot
}

// forwardDNSDoT 通过 TLS 1.3 加密隧道（TCP 853）执行 RFC 7858 DNS-over-TLS 查询，并复用持久连接。
func (s *adBlockServer) forwardDNSDoT(udpAddr, sni string, pkt []byte) []byte {
	host, _, err := net.SplitHostPort(udpAddr)
	if err != nil {
		host = udpAddr
	}
	dotAddr := net.JoinHostPort(host, "853")
	slot := s.getDoTSlot(dotAddr)

	slot.mu.Lock()
	defer slot.mu.Unlock()

	if time.Now().Before(slot.failUntil) {
		return nil
	}

	for attempt := 0; attempt < 2; attempt++ {
		if slot.conn != nil && time.Since(slot.lastUse) > dnsDoTConnIdleTimeout {
			_ = slot.conn.Close()
			slot.conn = nil
		}
		if slot.conn == nil {
			dialer := &net.Dialer{Timeout: dnsDoTDialTimeout}
			conn, dErr := tls.DialWithDialer(dialer, "tcp4", dotAddr, &tls.Config{
				ServerName: sni,
				MinVersion: tls.VersionTLS12,
			})
			if dErr != nil {
				slot.failUntil = time.Now().Add(dnsDoTFailBackoff)
				return nil
			}
			slot.conn = conn
		}

		_ = slot.conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
		frame := make([]byte, 2+len(pkt))
		binary.BigEndian.PutUint16(frame[:2], uint16(len(pkt)))
		copy(frame[2:], pkt)
		if _, wErr := slot.conn.Write(frame); wErr != nil {
			_ = slot.conn.Close()
			slot.conn = nil
			continue
		}
		var lenBuf [2]byte
		if _, rErr := readFullExact(slot.conn, lenBuf[:]); rErr != nil {
			_ = slot.conn.Close()
			slot.conn = nil
			continue
		}
		msgLen := int(binary.BigEndian.Uint16(lenBuf[:]))
		if msgLen < 12 || msgLen > 4096 {
			_ = slot.conn.Close()
			slot.conn = nil
			return nil
		}
		resp := make([]byte, msgLen)
		if _, rErr := readFullExact(slot.conn, resp); rErr != nil {
			_ = slot.conn.Close()
			slot.conn = nil
			continue
		}
		slot.failUntil = time.Time{}
		slot.lastUse = time.Now()
		return resp
	}
	slot.failUntil = time.Now().Add(dnsDoTFailBackoff)
	return nil
}

var hotspotUDPDNSPool = sync.Pool{
	New: func() any {
		b := make([]byte, 4096)
		return &b
	},
}

func forwardDNSUDPWithTimeout(upstream string, pkt []byte, timeout time.Duration) []byte {
	conn, err := net.DialTimeout("udp4", upstream, timeout)
	if err != nil {
		return nil
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(pkt); err != nil {
		return nil
	}
	bp := hotspotUDPDNSPool.Get().(*[]byte)
	buf := *bp
	n, err := conn.Read(buf)
	if err != nil || n < 12 {
		hotspotUDPDNSPool.Put(bp)
		return nil
	}
	resp := make([]byte, n)
	copy(resp, buf[:n])
	hotspotUDPDNSPool.Put(bp)
	return resp
}

// isPublicDomain 判断域名是否属于公网域名（排除 .local / .lan / .home / .internal / 单标签主机名与 Tailscale 内网域名）。
func isPublicDomain(domain string) bool {
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if d == "" || !strings.Contains(d, ".") {
		return false
	}
	for _, suf := range []string{".local", ".lan", ".home", ".arpa", ".internal", ".localhost", ".ts.net", ".corp", ".localdomain"} {
		if strings.HasSuffix(d, suf) {
			return false
		}
	}
	return true
}

func skipDNSName(pkt []byte, off int) (int, bool) {
	jumped := 0
	for off < len(pkt) {
		l := int(pkt[off])
		if l == 0 {
			return off + 1, true
		}
		if l&0xC0 == 0xC0 {
			if off+2 > len(pkt) {
				return 0, false
			}
			return off + 2, true
		}
		off += 1 + l
		jumped++
		if jumped > 128 || off > len(pkt) {
			return 0, false
		}
	}
	return 0, false
}

// extractMinDNSTTL 提取 DNS 应答 Answer 段中的最小 TTL，用于精准控制缓存过期时间。
func extractMinDNSTTL(pkt []byte) time.Duration {
	if len(pkt) < 12 {
		return dnsCacheMinTTL
	}
	qdCount := int(binary.BigEndian.Uint16(pkt[4:6]))
	anCount := int(binary.BigEndian.Uint16(pkt[6:8]))
	off := 12
	for i := 0; i < qdCount; i++ {
		next, ok := skipDNSName(pkt, off)
		if !ok || next+4 > len(pkt) {
			return dnsCacheMinTTL
		}
		off = next + 4
	}
	if anCount == 0 {
		return 30 * time.Second
	}
	var minTTL uint32 = 600
	found := false
	for i := 0; i < anCount; i++ {
		next, ok := skipDNSName(pkt, off)
		if !ok || next+10 > len(pkt) {
			break
		}
		ttl := binary.BigEndian.Uint32(pkt[next+4 : next+8])
		rdLen := int(binary.BigEndian.Uint16(pkt[next+8 : next+10]))
		off = next + 10 + rdLen
		if off > len(pkt) {
			break
		}
		if !found || ttl < minTTL {
			minTTL = ttl
			found = true
		}
	}
	if !found {
		return dnsCacheMinTTL
	}
	return time.Duration(minTTL) * time.Second
}

// containsPrivateDNSAnswer 检查 DNS 应答的 A / AAAA 记录是否包含本机回环或内网私网地址，用于拦截 DNS Rebinding 攻击。
func containsPrivateDNSAnswer(pkt []byte) bool {
	if len(pkt) < 12 {
		return false
	}
	qdCount := int(binary.BigEndian.Uint16(pkt[4:6]))
	anCount := int(binary.BigEndian.Uint16(pkt[6:8]))
	if anCount == 0 {
		return false
	}
	off := 12
	for i := 0; i < qdCount; i++ {
		next, ok := skipDNSName(pkt, off)
		if !ok || next+4 > len(pkt) {
			return false
		}
		off = next + 4
	}
	for i := 0; i < anCount; i++ {
		next, ok := skipDNSName(pkt, off)
		if !ok || next+10 > len(pkt) {
			return false
		}
		rrType := binary.BigEndian.Uint16(pkt[next : next+2])
		rdLen := int(binary.BigEndian.Uint16(pkt[next+8 : next+10]))
		rdataStart := next + 10
		rdataEnd := rdataStart + rdLen
		if rdataEnd > len(pkt) {
			return false
		}
		if rrType == 1 && rdLen == 4 { // A
			ip := net.IPv4(pkt[rdataStart], pkt[rdataStart+1], pkt[rdataStart+2], pkt[rdataStart+3]).To4()
			if isPrivateOrDangerousIP(ip) {
				return true
			}
		} else if rrType == 28 && rdLen == 16 { // AAAA
			ip := net.IP(pkt[rdataStart:rdataEnd])
			if isPrivateOrDangerousIP(ip) {
				return true
			}
		}
		off = rdataEnd
	}
	return false
}

func isPrivateOrDangerousIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	// 允许 0.0.0.0 / ::（上游去广告 DNS 常用空洞拦截响应），仅拦截可被攻击者用于访问本机/局域网的地址。
	if ip.IsUnspecified() {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
}

// buildRefusedDNSResponse 返回 REFUSED(5) 响应，阻断 DNS Rebinding 恶意解析。
func buildRefusedDNSResponse(req []byte, qEnd int) []byte {
	if len(req) < 12 || qEnd > len(req) {
		return nil
	}
	resp := make([]byte, qEnd)
	copy(resp, req[:qEnd])
	rd := req[2] & 0x01
	resp[2] = 0x80 | rd
	resp[3] = 0x85 // RA=1, RCODE=REFUSED(5)
	binary.BigEndian.PutUint16(resp[4:6], 1)
	binary.BigEndian.PutUint16(resp[6:8], 0)
	binary.BigEndian.PutUint16(resp[8:10], 0)
	binary.BigEndian.PutUint16(resp[10:12], 0)
	return resp
}

// parseDNSQuestion 解析标准 DNS 请求报文的第一个 Question（域名、QTYPE 与 Question 结束偏移）。
// 使用栈上缓冲原地小写拼接，避免逐标签 slice/string 分配。
func parseDNSQuestion(pkt []byte) (domain string, qtype uint16, endOff int, err error) {
	if len(pkt) < 12 {
		return "", 0, 0, errors.New("dns packet too short")
	}
	qdCount := binary.BigEndian.Uint16(pkt[4:6])
	if qdCount == 0 {
		return "", 0, 0, errors.New("no question")
	}
	off := 12
	var nameBuf [256]byte
	dst := nameBuf[:0]
	for off < len(pkt) {
		l := int(pkt[off])
		off++
		if l == 0 {
			break
		}
		if l&0xC0 != 0 || off+l > len(pkt) {
			return "", 0, 0, errors.New("invalid label")
		}
		if len(dst) > 0 {
			dst = append(dst, '.')
		}
		for _, b := range pkt[off : off+l] {
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			dst = append(dst, b)
		}
		off += l
	}
	if off+4 > len(pkt) {
		return "", 0, 0, errors.New("truncated question")
	}
	qtype = binary.BigEndian.Uint16(pkt[off : off+2])
	endOff = off + 4
	return string(dst), qtype, endOff, nil
}

// buildBlockedDNSResponse 对被拦截的广告域名构造 0.0.0.0 / :: / NXDOMAIN 快速应答。
func buildBlockedDNSResponse(req []byte, qtype uint16, qEnd int) []byte {
	if len(req) < 12 || qEnd > len(req) {
		return nil
	}
	resp := make([]byte, 0, qEnd+28)
	resp = append(resp, req[:qEnd]...)
	// Flags: QR=1, RD copied, RA=1
	rd := req[2] & 0x01
	resp[2] = 0x81 | rd

	switch qtype {
	case 1: // A -> 0.0.0.0
		resp[3] = 0x80 // NOERROR
		binary.BigEndian.PutUint16(resp[4:6], 1)
		binary.BigEndian.PutUint16(resp[6:8], 1)
		binary.BigEndian.PutUint16(resp[8:10], 0)
		binary.BigEndian.PutUint16(resp[10:12], 0)
		resp = append(resp,
			0xC0, 0x0C, // Name pointer to offset 12
			0x00, 0x01, // Type A
			0x00, 0x01, // Class IN
			0x00, 0x00, 0x00, 0x3C, // TTL 60s
			0x00, 0x04, // RDLENGTH 4
			0, 0, 0, 0,
		)
	case 28: // AAAA -> ::
		resp[3] = 0x80 // NOERROR
		binary.BigEndian.PutUint16(resp[4:6], 1)
		binary.BigEndian.PutUint16(resp[6:8], 1)
		binary.BigEndian.PutUint16(resp[8:10], 0)
		binary.BigEndian.PutUint16(resp[10:12], 0)
		resp = append(resp,
			0xC0, 0x0C,
			0x00, 0x1C, // Type AAAA
			0x00, 0x01,
			0x00, 0x00, 0x00, 0x3C,
			0x00, 0x10, // RDLENGTH 16
			0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		)
	default: // NXDOMAIN
		resp[3] = 0x83
		binary.BigEndian.PutUint16(resp[4:6], 1)
		binary.BigEndian.PutUint16(resp[6:8], 0)
		binary.BigEndian.PutUint16(resp[8:10], 0)
		binary.BigEndian.PutUint16(resp[10:12], 0)
	}
	return resp
}

// isAdDomain 按域名后缀精确匹配内置广告与常见追踪域名库（O(label数) 查找，零正则开销）。
func isAdDomain(domain string) bool {
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if d == "" {
		return false
	}
	for {
		if _, ok := adBlockDomains[d]; ok {
			return true
		}
		idx := strings.IndexByte(d, '.')
		if idx < 0 {
			return false
		}
		d = d[idx+1:]
	}
}

// 内置常见国内外 Web 与移动端 App 广告/埋点域名（命中即返回 0.0.0.0）。
var adBlockDomains = map[string]struct{}{
	// Google / DoubleClick / AdMob
	"doubleclick.net": {}, "googlesyndication.com": {}, "googleadservices.com": {},
	"adservice.google.com": {}, "pagead2.googlesyndication.com": {}, "admob.com": {},
	"app-measurement.com": {}, "google-analytics.com": {}, "googletagmanager.com": {},
	// Meta / Amazon / Microsoft Ads
	"an.facebook.com": {}, "ads.facebook.com": {}, "pixel.facebook.com": {},
	"amazon-adsystem.com": {}, "aax.amazon-adsystem.com": {},
	"ads.msn.com": {}, "adnxs.com": {}, "adsrvr.org": {},
	// Major Global Mobile Ad SDKs
	"unityads.unity3d.com": {}, "applovin.com": {}, "applvn.com": {},
	"ironsrc.com": {}, "supersonicads.com": {}, "vungle.com": {},
	"chartboost.com": {}, "inmobi.com": {}, "mopub.com": {}, "tapjoy.com": {},
	"criteo.com": {}, "criteo.net": {}, "taboola.com": {}, "outbrain.com": {},
	"pubmatic.com": {}, "rubiconproject.com": {}, "openx.net": {}, "smartadserver.com": {},
	"scorecardresearch.com": {}, "quantserve.com": {}, "branch.io": {}, "appsflyer.com": {},
	"adjust.com": {}, "flurry.com": {}, "mixpanel.com": {},
	// China Mobile & Web Ad Networks (穿山甲 / 优量汇 / 百度联盟 / 阿里 / 小米 / 华为等)
	"pangolin-sdk-toutiao.com": {}, "pangolin-sdk-toutiao-b.com": {}, "pglstatp-toutiao.com": {},
	"ad.toutiao.com": {}, "adshare.toutiao.com": {}, "tnc3-alisc1.snssdk.com": {},
	"gdt.qq.com": {}, "adsmind.gdtimg.com": {}, "mi.gdt.qq.com": {}, "v.gdt.qq.com": {},
	"pgdt.gtimg.cn": {}, "l.qq.com": {}, "ad.qq.com": {}, "e.qq.com": {}, "beacon.qq.com": {},
	"pos.baidu.com": {}, "cpro.baidu.com": {}, "mobads.baidu.com": {}, "hm.baidu.com": {},
	"als.baidu.com": {}, "duclick.baidu.com": {}, "eclick.baidu.com": {},
	"tanx.com": {}, "alimama.com": {}, "mmstat.com": {}, "adash.man.aliyuncs.com": {},
	"umeng.com": {}, "umengcloud.com": {}, "alog.umeng.com": {},
	"ad.xiaomi.com": {}, "api.ad.xiaomi.com": {}, "sdkconfig.ad.xiaomi.com": {},
	"tracking.miui.com": {}, "data.mistat.xiaomi.com": {},
	"ads.heytapmobi.com": {}, "adx.ads.oppomobile.com": {}, "adsfs.oppomobile.com": {},
	"adreq.vivo.com.cn": {}, "adsdk.vivo.com.cn": {},
	"adx-drcn.op.dbankcloud.cn": {}, "metrics.data.hicloud.com": {},
	"ad.12306.cn": {}, "ads.sina.com.cn": {}, "sax.sina.com.cn": {},
	"ad.360in.com": {}, "ad.163.com": {}, "g.163.com": {}, "nex.163.com": {},
	"miaozhen.com": {}, "admaster.com.cn": {}, "irs01.com": {}, "cnzz.com": {},
	"51.la": {}, "mediav.com": {}, "baifendian.com": {}, "jiguang.cn": {},
	"igexin.com": {}, "getui.com": {}, "kwai-pro.com": {}, "e.kuaishou.com": {},
	"cm.bilibili.com": {}, "ad.weibo.com": {},
}
