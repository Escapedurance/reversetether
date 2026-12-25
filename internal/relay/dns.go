package relay

import (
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

// dnsEntry 是一条缓存下来的 DNS 应答。
type dnsEntry struct {
	resp    []byte
	expires time.Time
}

// dnsCache 缓存 DNS 应答。
//
// 游戏和 App 在登录阶段会对同一批域名反复查询（重试、多个 SDK 各自解析），
// 没有缓存时每次都要走一遍上游，几十毫秒的开销会被放大成秒级等待。
type dnsCache struct {
	mu sync.RWMutex
	m  map[string]dnsEntry
}

func newDNSCache() *dnsCache {
	return &dnsCache{m: make(map[string]dnsEntry)}
}

// get 返回缓存命中且未过期的应答；返回值只读，调用方不得修改。
//
// 缓存按「域名 + 类型」存，命中时拿到的是首次查询的那份报文，它的事务 ID
// 属于那一次查询。解析器（Android netd、glibc、musl）只接受 ID 与本次查询
// 一致的应答，不一致就直接丢弃并当作超时——表现就是同一个域名「第一次能
// 解析、之后全失败」，应用侧看起来就是连不上、下载停住。所以命中时必须把
// ID 换成当前查询的 ID。
func (c *dnsCache) get(query []byte) []byte {
	var keyBuf [272]byte
	keyBytes, ok := dnsCacheKey(query, keyBuf[:0])
	if !ok {
		return nil
	}
	return c.getByKeyBytes(query, keyBytes)
}

func (c *dnsCache) getByKeyBytes(query, keyBytes []byte) []byte {
	c.mu.RLock()
	e, hit := c.m[string(keyBytes)]
	c.mu.RUnlock()
	if !hit || time.Now().After(e.expires) {
		return nil
	}
	return matchID(query, e.resp)
}

// matchID 把应答的事务 ID 改成与查询一致；一致时直接返回原切片。
// 不一致时复制一份再改，避免污染缓存里的原始报文。
func matchID(query, resp []byte) []byte {
	if len(query) < 2 || len(resp) < 2 {
		return resp
	}
	if resp[0] == query[0] && resp[1] == query[1] {
		return resp
	}
	out := make([]byte, len(resp))
	copy(out, resp)
	out[0], out[1] = query[0], query[1]
	return out
}

// reset 清空缓存。
//
// 从「直连 + 明文 DNS」切到「经代理 + DoT」时必须清一次：之前那些应答
// 可能是被本地 DNS 污染过的，留着它们会让境外域名继续解析到 127.0.0.1，
// 看起来就像代理没接上。
func (c *dnsCache) reset() {
	c.mu.Lock()
	c.m = make(map[string]dnsEntry)
	c.mu.Unlock()
}

func (c *dnsCache) len() int {
	c.mu.RLock()
	n := len(c.m)
	c.mu.RUnlock()
	return n
}

// put 写入一条应答。成功应答缓存 5 分钟，失败应答只缓存 5 秒，
// 避免把一次临时故障固化成一小时的不可用。
//
// 成功应答的 TTL 从 60 秒提到 300 秒：隧道里的解析要走 DoT + 境外代理，
// 单次 1～4 秒。手机下载漫画/图片时会连续建连，缓存一过期就得重等一次
// 解析，应用侧的超时往往等不及，看起来就是「下一会儿就停」。
func (c *dnsCache) put(query, resp []byte) {
	var keyBuf [272]byte
	keyBytes, ok := dnsCacheKey(query, keyBuf[:0])
	if !ok || len(resp) < 12 {
		return
	}
	// 响应头里的 rcode 非 0 表示失败（SERVFAIL/NXDOMAIN 等）。
	failed := resp[3]&0x0f != 0 || binary.BigEndian.Uint16(resp[6:8]) == 0
	ttl := 300 * time.Second
	if failed {
		ttl = 5 * time.Second
	}
	key := string(keyBytes)

	c.mu.Lock()
	defer c.mu.Unlock()
	// 简单的容量控制：超过 2048 条就把过期项清掉，仍然超就整体重置。
	if len(c.m) > 2048 {
		now := time.Now()
		for k, e := range c.m {
			if now.After(e.expires) {
				delete(c.m, k)
			}
		}
		if len(c.m) > 4096 {
			c.m = make(map[string]dnsEntry)
		}
	}
	c.m[key] = dnsEntry{resp: resp, expires: time.Now().Add(ttl)}
}

// dnsCacheKey 把查询里的「小写域名/qtype」写入 dst，避免 strings.Builder 和 fmt.Sprintf 分配。
func dnsCacheKey(q []byte, dst []byte) ([]byte, bool) {
	if len(q) < 12 {
		return nil, false
	}
	p := 12
	for {
		if p >= len(q) {
			return nil, false
		}
		l := int(q[p])
		p++
		if l == 0 {
			break
		}
		if l&0xc0 != 0 || p+l > len(q) {
			return nil, false
		}
		if len(dst) > 0 {
			dst = append(dst, '.')
		}
		for _, b := range q[p : p+l] {
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			dst = append(dst, b)
		}
		p += l
	}
	if p+4 > len(q) {
		return nil, false
	}
	qtype := binary.BigEndian.Uint16(q[p : p+2])
	dst = append(dst, '/')
	dst = strconv.AppendUint(dst, uint64(qtype), 10)
	return dst, true
}

// qname 解析查询里的域名（小写）与查询类型。压缩指针不合法，
// 因为查询段的域名必须完整展开。
func qname(q []byte) (string, uint16, bool) {
	if len(q) < 12 {
		return "", 0, false
	}
	p := 12
	var sb strings.Builder
	for {
		if p >= len(q) {
			return "", 0, false
		}
		l := int(q[p])
		p++
		if l == 0 {
			break
		}
		if l&0xc0 != 0 || p+l > len(q) {
			return "", 0, false
		}
		if sb.Len() > 0 {
			sb.WriteByte('.')
		}
		for _, b := range q[p : p+l] {
			// 域名不区分大小写，统一成小写做缓存键。
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			sb.WriteByte(b)
		}
		p += l
	}
	if p+4 > len(q) {
		return "", 0, false
	}
	return sb.String(), binary.BigEndian.Uint16(q[p : p+2]), true
}

// dnsSuspicious 判断一条明文应答是否不可信，需要改用加密 DNS 重查。
//
// 触发条件：
//   - rcode 非 0（SERVFAIL / NXDOMAIN 等，可能只是被中间设备伪造）
//   - A 查询没有任何答案
//   - 答案里出现保留地址（0.0.0.0、127.0.0.0/8、私有网段），这是
//     劫持与污染最典型的表现
func dnsSuspicious(q, resp []byte) bool {
	if len(resp) < 12 || len(q) < 12 {
		return true
	}
	if resp[3]&0x0f != 0 {
		return true
	}
	if binary.BigEndian.Uint16(resp[6:8]) == 0 {
		return true
	}
	_, qtype, ok := qname(q)
	if !ok || qtype != 1 {
		return false
	}

	// 遍历答案，看 A 记录是不是保留地址。
	an := int(binary.BigEndian.Uint16(resp[6:8]))
	p := skipQuestion(resp)
	for i := 0; i < an; i++ {
		// 每条记录先是一个域名（可能是 2 字节压缩指针），再是
		// type(2) class(2) ttl(4) rdlen(2)。
		p = skipName(resp, p)
		if p+10 > len(resp) {
			break
		}
		typ := binary.BigEndian.Uint16(resp[p : p+2])
		rdlen := int(binary.BigEndian.Uint16(resp[p+8 : p+10]))
		p += 10
		if p+rdlen > len(resp) {
			break
		}
		if typ == 1 && rdlen == 4 {
			ip := net.IP(resp[p : p+4])
			if ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
				return true
			}
		}
		p += rdlen
	}
	return false
}

// skipName 跳过报文里的一段域名，返回其后第一个字节的偏移。
func skipName(msg []byte, p int) int {
	for p < len(msg) {
		l := int(msg[p])
		if l == 0 {
			return p + 1
		}
		if l&0xc0 == 0xc0 {
			return p + 2
		}
		if l&0xc0 != 0 {
			return len(msg)
		}
		p += 1 + l
	}
	return p
}

// skipQuestion 返回响应中问题段之后的偏移。
func skipQuestion(resp []byte) int {
	return skipName(resp, 12) + 4
}

// plainQuery 解析一条查询：TCP 与 UDP 同时发出，谁先回用谁。
//
// 为什么两个都发：部分网络（校园网、企业网、某些运营商）对 UDP 53
// 做限速，实测小红书域名五次查询丢三次；UDP 无重传，丢了只能退回
// DoT，而 DoT 要绕到境外，一次秒级，一屏七八个域名排队解析，页面就
// 一直刷不出来。TCP 有重传和确认，实测同样网络下 9/9 成功、10ms 级。
//
// 但 TCP 在少数网络会被拦，串行等它超时会把每个国内域名都拖慢两秒。
// 所以两路并发，UDP 先到就用 UDP，UDP 丢了 TCP 兜底。
var udpDNSPool = sync.Pool{
	New: func() any {
		b := make([]byte, 65535)
		return &b
	},
}

// tcpFallbackDelay 是 UDP 未能及时回包时补发 TCP 53 的等待时间。
// 正常网络下 UDP 几毫秒即可返回，延迟 150ms 补发 TCP 可省掉绝大部分无效 TCP 握手，
// 同时在 UDP 53 被限速的校园网/企业网下仍能快速由 TCP 兜底。
const tcpFallbackDelay = 150 * time.Millisecond

func (s *Server) plainQuery(query []byte) ([]byte, error) {
	targets := s.plainDNSTargets
	if len(targets) == 0 {
		servers := s.dnsServers()
		if len(servers) == 0 {
			return nil, fmt.Errorf("未配置上游 DNS")
		}
		targets = make([]string, len(servers))
		for i, srv := range servers {
			targets[i] = net.JoinHostPort(srv, "53")
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type result struct {
		resp []byte
		err  error
	}
	ch := make(chan result, len(targets)*2)
	for _, target := range targets {
		go func(addr string) {
			resp, err := queryUDPTarget(ctx, addr, query, 2*time.Second)
			ch <- result{resp, err}
		}(target)
	}

	tcpStarted := false
	startTCP := func() {
		if tcpStarted {
			return
		}
		tcpStarted = true
		for _, target := range targets {
			go func(addr string) {
				resp, err := queryTCPTarget(ctx, addr, query, 2500*time.Millisecond)
				ch <- result{resp, err}
			}(target)
		}
	}

	timer := time.NewTimer(tcpFallbackDelay)
	defer timer.Stop()

	udpDone := 0
	total := len(targets) * 2
	var lastErr error
	for received := 0; received < total; {
		if !tcpStarted {
			select {
			case r := <-ch:
				received++
				udpDone++
				if r.err == nil && len(r.resp) >= 12 {
					return r.resp, nil
				}
				if r.err != nil {
					lastErr = r.err
				}
				// 全部 UDP 都已失败，不必再等 150ms，立刻拉起 TCP。
				if udpDone == len(targets) {
					startTCP()
				}
			case <-timer.C:
				startTCP()
			}
			continue
		}

		r := <-ch
		received++
		if r.err == nil && len(r.resp) >= 12 {
			return r.resp, nil
		}
		if r.err != nil {
			lastErr = r.err
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("DNS 无有效应答")
	}
	return nil, lastErr
}

// buildDNSServers 构造并发查询的上游列表：配置的 DNS 排第一，再补两个公共 DNS 兜底并去重。
func buildDNSServers(upstreamDNS string) []string {
	out := make([]string, 0, 3)
	add := func(addr string) {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			return
		}
		for _, existing := range out {
			if existing == addr {
				return
			}
		}
		out = append(out, addr)
	}
	add(upstreamDNS)
	add("223.5.5.5")
	add("119.29.29.29")
	return out
}

// dnsServers 返回要并发查询的上游列表：配置的 DNS 排第一，
// 再补两个公共 DNS 兜底。排除掉配置里重复的地址。
func (s *Server) dnsServers() []string {
	if len(s.plainDNSServers) > 0 {
		return s.plainDNSServers
	}
	return buildDNSServers(s.upstreamDNS)
}

// queryTCP 通过 TCP 53 查询：报文前加 2 字节长度前缀。
func queryTCP(ctx context.Context, server string, query []byte, timeout time.Duration) ([]byte, error) {
	return queryTCPTarget(ctx, net.JoinHostPort(server, "53"), query, timeout)
}

func queryTCPTarget(ctx context.Context, target string, query []byte, timeout time.Duration) ([]byte, error) {
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", target)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stopWatch := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopWatch()

	_ = conn.SetDeadline(time.Now().Add(timeout))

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
		return nil, fmt.Errorf("DNS TCP 应答长度非法: %d", n)
	}
	resp := make([]byte, n)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return nil, err
	}
	if binary.BigEndian.Uint16(resp[0:2]) != binary.BigEndian.Uint16(query[0:2]) {
		return nil, fmt.Errorf("DNS 事务 ID 不匹配")
	}
	return resp, nil
}

// queryUDP 向单个 DNS 服务器发一次查询并等待应答。
func queryUDP(ctx context.Context, server string, query []byte, timeout time.Duration) ([]byte, error) {
	return queryUDPTarget(ctx, net.JoinHostPort(server, "53"), query, timeout)
}

func queryUDPTarget(ctx context.Context, target string, query []byte, timeout time.Duration) ([]byte, error) {
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "udp", target)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stopWatch := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopWatch()

	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(query); err != nil {
		return nil, err
	}
	bp := udpDNSPool.Get().(*[]byte)
	buf := *bp
	n, err := conn.Read(buf)
	if err != nil {
		udpDNSPool.Put(bp)
		return nil, err
	}
	// 来自其它地址的应答不予采信。
	if n >= 12 {
		if binary.BigEndian.Uint16(buf[0:2]) != binary.BigEndian.Uint16(query[0:2]) {
			udpDNSPool.Put(bp)
			return nil, fmt.Errorf("DNS 事务 ID 不匹配")
		}
		resp := make([]byte, n)
		copy(resp, buf[:n])
		udpDNSPool.Put(bp)
		return resp, nil
	}
	udpDNSPool.Put(bp)
	return nil, fmt.Errorf("DNS 应答过短: %d 字节", n)
}

// dnsBrief 把应答摘要成 "rcode=0 1.2.3.4,5.6.7.8" 便于日志观察。
func dnsBrief(resp []byte) string {
	if len(resp) < 12 {
		return "<空>"
	}
	rcode := resp[3] & 0x0f
	an := int(binary.BigEndian.Uint16(resp[6:8]))
	p := skipQuestion(resp)
	var ips []string
	for i := 0; i < an && p < len(resp); i++ {
		p = skipName(resp, p)
		if p+10 > len(resp) {
			break
		}
		typ := binary.BigEndian.Uint16(resp[p : p+2])
		rdlen := int(binary.BigEndian.Uint16(resp[p+8 : p+10]))
		p += 10
		if p+rdlen > len(resp) {
			break
		}
		if typ == 1 && rdlen == 4 {
			ips = append(ips, net.IP(resp[p:p+4]).String())
		}
		p += rdlen
	}
	if len(ips) == 0 {
		return fmt.Sprintf("rcode=%d 无A记录", rcode)
	}
	return fmt.Sprintf("rcode=%d %s", rcode, strings.Join(ips, ","))
}
