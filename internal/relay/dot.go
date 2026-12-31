package relay

import (
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"time"
)

const (
	plainAnswerWait = 3 * time.Second
	// 经境外代理的 DoT 查询常态 1-4 秒，留足 10 秒避免把慢响应误判为解析失败。
	dotAnswerWait = 10 * time.Second
	// dotIdleTimeout 是 DoT 池化连接的最大空闲时间，超过则主动丢弃，避免命中已被对端关闭的半死连接。
	dotIdleTimeout = 45 * time.Second

	dnsTypeAAAA  = 28
	dnsTypeSVCB  = 64
	dnsTypeHTTPS = 65
)

type pooledDoTConn struct {
	conn     net.Conn
	lastUsed time.Time
}

// 启用 DoT 时非国内白名单域名优先走 DoT，避免国内明文 DNS 返回污染公网 IP 导致 QUIC 超时。
func shouldPreferDoT(dotOn bool, name string, hasName bool) bool {
	return dotOn && (!hasName || !isDomesticHost(name))
}

func (s *Server) resolveDNS(query []byte) []byte {
	// 单次解析问题段并同时生成缓存键，避免同一查询重复解析 3~4 次。
	var keyBuf [272]byte
	keyBytes, hasKey := dnsCacheKey(query, keyBuf[:0])
	var name string
	var qt uint16
	hasName := false
	if hasKey {
		// keyBytes 格式为 "<lower-domain>/<qtype>"
		if slash := lastIndexByte(keyBytes, '/'); slash >= 0 {
			for i := slash + 1; i < len(keyBytes); i++ {
				qt = qt*10 + uint16(keyBytes[i]-'0')
			}
			// 手机 tun 默认无 IPv6 出路（开启 enableIPv6 时放行 AAAA）；禁用 QUIC 时一并屏蔽 HTTPS(65)/SVCB(64)，避免下发 h3 与 ipv6hint。
			if len(query) >= 12 && binary.BigEndian.Uint16(query[4:6]) == 1 && shouldBlockQType(qt, s.allowQUIC, s.enableIPv6) {
				if s.trace.Load() {
					s.logf("[trace] DNS %s type=%d", string(keyBytes[:slash]), qt)
				}
				return dnsNoData(query)
			}
			if resp := s.dnsCache.getByKeyBytes(query, keyBytes); resp != nil {
				if s.trace.Load() {
					s.logf("[trace] DNS %s type=%d", string(keyBytes[:slash]), qt)
				}
				return resp
			}
			name = string(keyBytes[:slash])
			hasName = true
			if s.trace.Load() {
				s.logf("[trace] DNS %s type=%d", name, qt)
			}
		}
	} else {
		if shouldReturnNoData(query, s.allowQUIC, s.enableIPv6) {
			return dnsNoData(query)
		}
		return s.resolveDNSUncached(query, "", 0, false)
	}

	key := string(keyBytes)
	s.dnsFlightMu.Lock()
	if f, exists := s.dnsInFlight[key]; exists {
		s.dnsFlightMu.Unlock()
		<-f.done
		if len(f.resp) > 0 {
			return matchID(query, f.resp)
		}
		return dnsError(query, 2)
	}
	f := &dnsFlight{done: make(chan struct{})}
	s.dnsInFlight[key] = f
	s.dnsFlightMu.Unlock()

	resp := s.resolveDNSUncached(query, name, qt, hasName)
	f.resp = resp
	close(f.done)

	s.dnsFlightMu.Lock()
	delete(s.dnsInFlight, key)
	s.dnsFlightMu.Unlock()
	return resp
}

func lastIndexByte(b []byte, c byte) int {
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] == c {
			return i
		}
	}
	return -1
}

func shouldBlockQType(qt uint16, allowQUIC, enableIPv6 bool) bool {
	if qt == dnsTypeAAAA {
		return !enableIPv6
	}
	return !allowQUIC && (qt == dnsTypeSVCB || qt == dnsTypeHTTPS)
}

type dnsQueryResult struct {
	resp []byte
	err  error
}

func (s *Server) queryDoTWithTimeout(query []byte) ([]byte, error) {
	ch := make(chan dnsQueryResult, 1)
	go func() {
		r, err := s.dotQuery(query)
		ch <- dnsQueryResult{r, err}
	}()

	timer := time.NewTimer(dotAnswerWait)
	select {
	case r := <-ch:
		timer.Stop()
		if r.err != nil {
			return nil, r.err
		}
		if len(r.resp) < 12 {
			return nil, fmt.Errorf("DoT 响应过短: %d", len(r.resp))
		}
		return r.resp, nil
	case <-timer.C:
		return nil, fmt.Errorf("超过 %s", dotAnswerWait)
	}
}

func (s *Server) queryPlainWithTimeout(query []byte) ([]byte, error) {
	ch := make(chan dnsQueryResult, 1)
	go func() {
		r, err := s.plainQuery(query)
		ch <- dnsQueryResult{r, err}
	}()

	timer := time.NewTimer(plainAnswerWait)
	select {
	case r := <-ch:
		timer.Stop()
		if r.err != nil {
			return nil, r.err
		}
		if len(r.resp) < 12 || dnsSuspicious(query, r.resp) {
			return nil, fmt.Errorf("可疑应答 %s", dnsBrief(r.resp))
		}
		return r.resp, nil
	case <-timer.C:
		return nil, fmt.Errorf("明文 DNS 超时")
	}
}

func (s *Server) resolveDNSUncached(query []byte, name string, qt uint16, hasName bool) []byte {
	dotOn := s.dotEnabled()
	preferDoT := dotOn && (!hasName || s.shouldProxyHost(name))
	if preferDoT {
		if resp, err := s.queryDoTWithTimeout(query); err == nil {
			s.dnsCache.put(query, resp)
			return matchID(query, resp)
		} else if s.verbose {
			s.logf("DoT 查询 %s 失败(%v)，回退明文 DNS", name, err)
		}

		if r, err := s.plainQuery(query); err == nil && len(r) >= 12 && !dnsSuspicious(query, r) {
			s.dnsCache.put(query, r)
			return matchID(query, r)
		}
		s.failures.Add(1)
		return dnsError(query, 2)
	}

	// 国内白名单/直连域名或未启用 DoT：先查明文，仅在失败/可疑时按需回退 DoT。
	resp, plainErr := s.queryPlainWithTimeout(query)
	if plainErr == nil {
		s.dnsCache.put(query, resp)
		if hasName && !s.shouldProxyHost(name) {
			s.recordDomesticIPs(resp)
		}
		return matchID(query, resp)
	}
	if s.verbose && hasName {
		s.logf("DNS 查 %s type=%d 明文不可用(%v)，改用加密 DNS", name, qt, plainErr)
	}

	if dotOn {
		if dotResp, err := s.queryDoTWithTimeout(query); err == nil {
			s.dnsCache.put(query, dotResp)
			if hasName && !s.shouldProxyHost(name) {
				s.recordDomesticIPs(dotResp)
			}
			return matchID(query, dotResp)
		} else if s.verbose {
			s.logf("DoT 查询失败: %v", err)
		}
	}

	s.failures.Add(1)
	return dnsError(query, 2)
}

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
		// 仅复用连接可能已被对端关闭，新建连接失败不再重试。
		if !reused {
			break
		}
	}
	return nil, lastErr
}

func (s *Server) acquireDoT() (net.Conn, bool, error) {
	now := time.Now()
	for {
		select {
		case pc := <-s.dotPool:
			if pc.conn == nil {
				continue
			}
			if now.Sub(pc.lastUsed) > dotIdleTimeout {
				_ = pc.conn.Close()
				continue
			}
			return pc.conn, true, nil
		default:
			c, err := s.dialDoT()
			return c, false, err
		}
	}
}

func (s *Server) releaseDoT(c net.Conn) {
	_ = c.SetDeadline(time.Time{})
	select {
	case s.dotPool <- pooledDoTConn{conn: c, lastUsed: time.Now()}:
	default:
		c.Close()
	}
}

func (s *Server) drainDoTPool() {
	for {
		select {
		case pc := <-s.dotPool:
			if pc.conn != nil {
				_ = pc.conn.Close()
			}
		default:
			return
		}
	}
}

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
	_ = conn.SetDeadline(time.Now().Add(6 * time.Second))
	if err := conn.Handshake(); err != nil {
		raw.Close()
		return nil, fmt.Errorf("DoT 握手失败: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func dotExchange(conn net.Conn, query []byte) ([]byte, error) {
	if len(query) == 0 || len(query) > 65535 {
		return nil, fmt.Errorf("DNS 查询长度非法: %d", len(query))
	}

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

func queryType(q []byte) (uint16, bool) {
	if len(q) < 12 || binary.BigEndian.Uint16(q[4:6]) != 1 {
		return 0, false
	}

	p := 12
	for p < len(q) {
		l := int(q[p])
		if l == 0 {
			p++
			break
		}
		if l&0xc0 != 0 {
			return 0, false
		}
		p += 1 + l
	}
	if p+4 > len(q) {
		return 0, false
	}
	return binary.BigEndian.Uint16(q[p : p+2]), true
}

func isAAAAQuery(q []byte) bool {
	qt, ok := queryType(q)
	return ok && qt == dnsTypeAAAA
}

func shouldReturnNoData(q []byte, allowQUIC, enableIPv6 bool) bool {
	qt, ok := queryType(q)
	if !ok {
		return false
	}
	return shouldBlockQType(qt, allowQUIC, enableIPv6)
}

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
	p += 4

	resp := make([]byte, p)
	copy(resp, q[:p])
	resp[2] = 0x80 | (q[2] & 0x79)
	resp[3] = 0x80 | byte(rcode&0x0f)
	binary.BigEndian.PutUint16(resp[4:6], 1)
	binary.BigEndian.PutUint16(resp[6:8], 0)
	binary.BigEndian.PutUint16(resp[8:10], 0)
	binary.BigEndian.PutUint16(resp[10:12], 0)
	return resp
}

func dnsNoData(q []byte) []byte           { return dnsReply(q, 0) }
func dnsError(q []byte, rcode int) []byte { return dnsReply(q, rcode) }
