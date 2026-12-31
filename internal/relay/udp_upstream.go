package relay

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 本文件把手机的 UDP 流交给上游 SOCKS5 代理转发（SOCKS5 UDP ASSOCIATE）。
//
// 为什么必须做这件事：手机上的 QUIC/HTTP3、语音、游戏、直播等流量全是 UDP。
// 早期实现里 UDP 一律 net.Dial 直连，等于这部分流量完全绕过本机代理：
// 境外目标被丢包、App 表现为「能连但打不开」。TCP 走了代理、UDP 不走，
// 用户看到的就是「同一个应用一半能用一半不能用」。
//
// 协议要点：
//   - 先建一条 TCP 控制连接，握手后发 UDP ASSOCIATE，代理回一个中继地址；
//   - 之后所有数据报发到这个中继地址，每个报文前面加一个 SOCKS5 UDP 头
//     （RSV(2) FRAG(1) ATYP ADDR PORT）；
//   - 控制连接必须保持打开，关掉它代理就撤销中继地址。

// udpUpstreamWarnAt 记录上次「上游不支持 UDP」告警的时间戳，避免每条流刷屏。
var udpUpstreamWarnAt atomic.Int64

// socks5 UDP 命令与地址类型。
const (
	socksCmdUDPAssociate = 0x03
	socksAtypIPv4        = 0x01
	socksAtypDomain      = 0x03
	socksAtypIPv6        = 0x04
)

// udpAssociateTimeout 是建立 SOCKS5 UDP 关联的总超时。
const udpAssociateTimeout = 10 * time.Second

var errUDPAssociate = errors.New("上游代理不支持 UDP 转发")

// socksUDPConn 是「把一条固定目标的 UDP 流包进 SOCKS5 数据报」的 net.Conn。
//
// 手机端每条 UDP 流对应一个目标地址，因此报文头可以预先算好，转发路径上
// 只需拼接与剥离，不做地址解析。
type socksUDPConn struct {
	ctrl net.Conn
	udp  net.Conn
	head []byte

	mu     sync.Mutex
	left   []byte // 上次读多出来的字节（Read 的 n 可能小于数据报长度）
	closed bool
}

// socks5Handshake 执行 SOCKS5 协商与可选 RFC 1929 用户名密码认证。
func socks5Handshake(conn net.Conn, spec UpstreamSpec) error {
	var methods []byte
	if spec.HasAuth() {
		methods = []byte{0x05, 0x02, 0x00, 0x02} // 支持无认证 + 用户名密码认证
	} else {
		methods = []byte{0x05, 0x01, 0x00}
	}
	if _, err := conn.Write(methods); err != nil {
		return err
	}
	var greet [2]byte
	if _, err := io.ReadFull(conn, greet[:]); err != nil {
		return fmt.Errorf("上游 SOCKS5 握手失败: %w", err)
	}
	if greet[0] != 0x05 {
		return fmt.Errorf("上游 SOCKS5 版本异常（ver=%d）", greet[0])
	}
	switch greet[1] {
	case 0x00:
		return nil
	case 0x02:
		if !spec.HasAuth() {
			return fmt.Errorf("上游 SOCKS5 要求用户名密码认证，请在代理地址中配置 user:pass@host:port")
		}
		authReq := make([]byte, 0, 3+len(spec.Username)+len(spec.Password))
		authReq = append(authReq, 0x01, byte(len(spec.Username)))
		authReq = append(authReq, spec.Username...)
		authReq = append(authReq, byte(len(spec.Password)))
		authReq = append(authReq, spec.Password...)
		if _, err := conn.Write(authReq); err != nil {
			return fmt.Errorf("发送 SOCKS5 认证失败: %w", err)
		}
		var authResp [2]byte
		if _, err := io.ReadFull(conn, authResp[:]); err != nil {
			return fmt.Errorf("读取 SOCKS5 认证响应失败: %w", err)
		}
		if authResp[1] != 0x00 {
			return fmt.Errorf("上游 SOCKS5 用户名或密码认证失败（status=%d）", authResp[1])
		}
		return nil
	default:
		return fmt.Errorf("上游 SOCKS5 不支持所提供的认证方式（method=%d）", greet[1])
	}
}

// dialUDPSOCKS5 与上游代理建立 UDP 关联，返回一条可读写的「伪连接」。
//
// target 形如 "1.2.3.4:443"。返回的 net.Conn 每次 Write 发送一个数据报，
// 每次 Read 收到一个数据报（已剥掉 SOCKS5 头）。
func dialUDPSOCKS5(upstream, target string, timeout time.Duration) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("非法目标 %q: %w", target, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return nil, fmt.Errorf("非法目标端口 %q", portStr)
	}

	spec, parseErr := ParseUpstreamAddr(upstream)
	if parseErr != nil || spec.HostPort == "" {
		spec = UpstreamSpec{Scheme: "socks5", HostPort: upstream}
	}

	ctrl, err := net.DialTimeout("tcp", spec.HostPort, timeout)
	if err != nil {
		return nil, fmt.Errorf("连接上游代理 %s 失败: %w", spec.Display(), err)
	}
	deadline := time.Now().Add(timeout)
	_ = ctrl.SetDeadline(deadline)

	if err := socks5Handshake(ctrl, spec); err != nil {
		ctrl.Close()
		return nil, err
	}

	// 请求 UDP ASSOCIATE。BND.ADDR/BND.PORT 用 0.0.0.0:0 占位：
	// 代理会按控制连接的来源地址判断允许的客户端。
	req := []byte{0x05, socksCmdUDPAssociate, 0x00, socksAtypIPv4, 0, 0, 0, 0, 0, 0}
	if _, err := ctrl.Write(req); err != nil {
		ctrl.Close()
		return nil, err
	}

	head, err := readSOCKSReply(ctrl)
	if err != nil {
		ctrl.Close()
		return nil, err
	}
	if head.rep != 0x00 {
		ctrl.Close()
		// 5 = 命令不支持，7 = 命令不支持，都是「这个代理不做 UDP」。
		if head.rep == 0x07 || head.rep == 0x05 {
			return nil, fmt.Errorf("%w（rep=%d）", errUDPAssociate, head.rep)
		}
		return nil, fmt.Errorf("上游 SOCKS5 拒绝 UDP 关联（rep=%d）", head.rep)
	}

	// 中继地址可能是 0.0.0.0:0（部分实现），这时退回用代理自身地址。
	relayHost := head.addr
	if relayHost == "" || relayHost == "0.0.0.0" || relayHost == "::" {
		relayHost, _, _ = net.SplitHostPort(spec.HostPort)
	}
	relayPort := head.port
	if relayPort == 0 {
		_, p, _ := net.SplitHostPort(spec.HostPort)
		relayPort, _ = strconv.Atoi(p)
	}
	if relayPort == 0 {
		ctrl.Close()
		return nil, errUDPAssociate
	}

	udp, err := net.DialTimeout("udp", net.JoinHostPort(relayHost, strconv.Itoa(relayPort)), timeout)
	if err != nil {
		ctrl.Close()
		return nil, fmt.Errorf("连接上游 UDP 中继失败: %w", err)
	}

	_ = ctrl.SetDeadline(time.Time{})
	_ = udp.SetDeadline(time.Time{})

	// 报文头：RSV(2) FRAG(1) ATYP ADDR PORT，目标固定，只算一次。
	hdr := []byte{0x00, 0x00, 0x00}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			hdr = append(hdr, socksAtypIPv4)
			hdr = append(hdr, v4...)
		} else {
			hdr = append(hdr, socksAtypIPv6)
			hdr = append(hdr, ip.To16()...)
		}
	} else {
		// 上游按域名提交（DNS 也由代理解析），避免出现被本地污染的 IP。
		if len(host) > 255 {
			ctrl.Close()
			udp.Close()
			return nil, fmt.Errorf("域名过长: %q", host)
		}
		hdr = append(hdr, socksAtypDomain, byte(len(host)))
		hdr = append(hdr, host...)
	}
	portBuf := make([]byte, 2)
	binary.BigEndian.PutUint16(portBuf, uint16(port))
	hdr = append(hdr, portBuf...)

	return &socksUDPConn{ctrl: ctrl, udp: udp, head: hdr}, nil
}

type socksReply struct {
	rep  byte
	addr string
	port int
}

// readSOCKSReply 读取 SOCKS5 应答，并耗尽可变长的地址字段。
func readSOCKSReply(r io.Reader) (socksReply, error) {
	var out socksReply
	buf := make([]byte, 4)
	if _, err := io.ReadFull(r, buf); err != nil {
		return out, fmt.Errorf("读取上游 SOCKS5 应答失败: %w", err)
	}
	out.rep = buf[1]
	var addrLen int
	switch buf[3] {
	case socksAtypIPv4:
		addrLen = 4
	case socksAtypIPv6:
		addrLen = 16
	case socksAtypDomain:
		l := make([]byte, 1)
		if _, err := io.ReadFull(r, l); err != nil {
			return out, err
		}
		addrLen = int(l[0])
	default:
		return out, fmt.Errorf("上游 SOCKS5 应答地址类型未知: %d", buf[3])
	}
	addr := make([]byte, addrLen)
	if _, err := io.ReadFull(r, addr); err != nil {
		return out, err
	}
	portBuf := make([]byte, 2)
	if _, err := io.ReadFull(r, portBuf); err != nil {
		return out, err
	}
	if buf[3] == socksAtypIPv4 || buf[3] == socksAtypIPv6 {
		out.addr = net.IP(addr).String()
	} else {
		out.addr = string(addr)
	}
	out.port = int(binary.BigEndian.Uint16(portBuf))
	return out, nil
}

// Read 读取一个数据报并剥掉 SOCKS5 头（复用池化缓冲避免每包 64KiB 分配）。
func (c *socksUDPConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	if len(c.left) > 0 {
		n := copy(p, c.left)
		c.left = c.left[n:]
		c.mu.Unlock()
		return n, nil
	}
	c.mu.Unlock()

	bp := udpBufPool.Get().(*[]byte)
	defer udpBufPool.Put(bp)
	buf := *bp

	n, err := c.udp.Read(buf)
	if err != nil {
		return 0, err
	}
	payload, err := stripSOCKS5UDPHeader(buf[:n])
	if err != nil {
		return 0, err
	}
	if len(payload) <= len(p) {
		return copy(p, payload), nil
	}
	copied := copy(p, payload)
	c.mu.Lock()
	c.left = append([]byte(nil), payload[copied:]...)
	c.mu.Unlock()
	return copied, nil
}

// stripSOCKS5UDPHeader 跳过 RSV/FRAG/ATYP/ADDR/PORT。
func stripSOCKS5UDPHeader(b []byte) ([]byte, error) {
	if len(b) < 4 {
		return nil, errors.New("SOCKS5 数据报过短")
	}
	// FRAG 非 0 表示分片，当前场景不会有代理分片，直接丢弃更安全。
	if b[2] != 0x00 {
		return nil, errors.New("上游代理返回了分片数据报")
	}
	i := 4
	switch b[3] {
	case socksAtypIPv4:
		i += 4
	case socksAtypIPv6:
		i += 16
	case socksAtypDomain:
		if len(b) < 5 {
			return nil, errors.New("SOCKS5 数据报域名长度缺失")
		}
		i += 1 + int(b[4])
	default:
		return nil, errors.New("SOCKS5 数据报地址类型未知")
	}
	i += 2
	if i > len(b) {
		return nil, errors.New("SOCKS5 数据报头被截断")
	}
	return b[i:], nil
}

// Write 发送一个数据报（自动加上预置的 SOCKS5 头，复用池化缓冲减少每包分配）。
func (c *socksUDPConn) Write(p []byte) (int, error) {
	need := len(c.head) + len(p)
	bp := udpBufPool.Get().(*[]byte)
	defer udpBufPool.Put(bp)
	buf := *bp
	var pkt []byte
	if cap(buf) >= need {
		pkt = buf[:need]
	} else {
		pkt = make([]byte, need)
	}
	copy(pkt, c.head)
	copy(pkt[len(c.head):], p)
	if _, err := c.udp.Write(pkt); err != nil {
		return 0, err
	}
	// 与 UDP 语义一致：写成功即整包已交给协议栈。
	return len(p), nil
}

func (c *socksUDPConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()
	_ = c.udp.Close()
	return c.ctrl.Close()
}

func (c *socksUDPConn) LocalAddr() net.Addr  { return c.ctrl.LocalAddr() }
func (c *socksUDPConn) RemoteAddr() net.Addr { return c.ctrl.RemoteAddr() }

func (c *socksUDPConn) SetDeadline(t time.Time) error {
	_ = c.ctrl.SetDeadline(t)
	return c.udp.SetDeadline(t)
}

func (c *socksUDPConn) SetReadDeadline(t time.Time) error {
	return c.udp.SetReadDeadline(t)
}

func (c *socksUDPConn) SetWriteDeadline(t time.Time) error {
	return c.udp.SetWriteDeadline(t)
}

// udpProbeTTL 是上游 SOCKS5 UDP 连通性探测结果的缓存时长。
const (
	udpProbeTTL     = 60 * time.Second
	udpProbeTimeout = 1500 * time.Millisecond
	domesticIPTTL   = 10 * time.Minute
)

// udpProbeDNSQuery 是一个最小化 DNS 查询（A 记录 example.com），用于验证上游
// SOCKS5 UDP 代理不仅接受 UDP ASSOCIATE 握手，而且真的能收到回包（非黑洞）。
var udpProbeDNSQuery = []byte{
	0x12, 0x34, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x07, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 0x03, 'c', 'o', 'm', 0x00,
	0x00, 0x01, 0x00, 0x01,
}

func (s *Server) recordDomesticIPs(resp []byte) {
	if len(resp) < 12 {
		return
	}
	an := int(binary.BigEndian.Uint16(resp[6:8]))
	if an <= 0 {
		return
	}
	p := skipQuestion(resp)
	exp := time.Now().Add(domesticIPTTL)
	var ips [][4]byte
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
			var k [4]byte
			copy(k[:], resp[p:p+4])
			ips = append(ips, k)
		}
		p += rdlen
	}
	if len(ips) == 0 {
		return
	}
	s.domesticIPMu.Lock()
	if s.domesticIPs == nil {
		s.domesticIPs = make(map[[4]byte]time.Time)
	}
	if len(s.domesticIPs) > 4096 {
		now := time.Now()
		for k, t := range s.domesticIPs {
			if now.After(t) {
				delete(s.domesticIPs, k)
			}
		}
	}
	for _, k := range ips {
		s.domesticIPs[k] = exp
	}
	s.domesticIPMu.Unlock()
}

func (s *Server) isDomesticIP(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	if isGeoIPCN(v4) {
		return true
	}
	var k [4]byte
	copy(k[:], v4)
	s.domesticIPMu.RLock()
	exp, ok := s.domesticIPs[k]
	s.domesticIPMu.RUnlock()
	return ok && time.Now().Before(exp)
}

func isLocalOrPrivateIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
}

// isUpstreamUDPWorking 检查上游 SOCKS5 代理是否真正能转发 UDP 并收到回包。
//
// 很多本地代理（如部分 Clash / Bettbox 节点）会接受 SOCKS5 UDP ASSOCIATE（返回 rep=0），
// 但随后静默丢弃所有 UDP 数据报。如果不做实测，游戏 KCP/UDP、语音等流量会全部掉进黑洞。
func (s *Server) isUpstreamUDPWorking(up string) bool {
	s.udpProbeMu.Lock()
	defer s.udpProbeMu.Unlock()

	if s.udpProbeUpstream == up && time.Since(s.udpProbeAt) < udpProbeTTL {
		return s.udpProbeOK
	}

	ok, err := ProbeSOCKS5UDP(up, udpProbeTimeout)
	s.udpProbeUpstream = up
	s.udpProbeOK = ok
	s.udpProbeAt = time.Now()
	if !ok && err != nil {
		s.warnUDPUpstream(err, up)
	}
	return ok
}

// ProbeSOCKS5UDP 实测上游 SOCKS5 代理是否真正可转发 UDP 并收到回包（非黑洞）。
func ProbeSOCKS5UDP(upstream string, timeout time.Duration) (bool, error) {
	conn, err := dialUDPSOCKS5(upstream, "1.1.1.1:53", timeout)
	if err != nil {
		return false, err
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(udpProbeDNSQuery); err != nil {
		return false, fmt.Errorf("UDP 探测发送失败: %w", err)
	}
	var buf [512]byte
	n, err := conn.Read(buf[:])
	if err != nil || n == 0 {
		return false, fmt.Errorf("接受了 UDP 关联但丢弃数据报（无回包）")
	}
	return true, nil
}

// UDPMode 返回当前 UDP 出口策略描述，供前端状态胶囊展示。
func (s *Server) UDPMode() string {
	up := s.Upstream()
	if s.udpDirect || up == "" || s.routeMode == "direct" {
		return "direct"
	}
	s.udpProbeMu.Lock()
	probed := s.udpProbeUpstream == up && !s.udpProbeAt.IsZero()
	ok := s.udpProbeOK
	s.udpProbeMu.Unlock()
	if probed && !ok {
		return "blackhole-direct"
	}
	return "proxy"
}

// dialUDP 为一条 UDP 流建立出口连接。
//
//  1. 局域网/组播地址与国内白名单域名解析出的 IP 直接走本机直连，避免国内游戏/语音绕境外。
//  2. 配置了上游代理时先探测其是否真正支持 UDP 转发（防静默黑洞）；可用时走 SOCKS5 UDP，
//     不可用或关联失败时退回直连。
//
// RVT_UDP_DIRECT=1 可强制全部直连，用于对比排查。
func (s *Server) dialUDP(target string) (net.Conn, string) {
	host, _, err := net.SplitHostPort(target)
	var ip net.IP
	if err == nil {
		ip = net.ParseIP(strings.Trim(host, "[]"))
	}
	directOnly := isLocalOrPrivateIP(ip) || (ip != nil && s.isDomesticIP(ip))

	if up := s.Upstream(); up != "" && !s.udpDirect && !directOnly {
		if s.isUpstreamUDPWorking(up) {
			conn, err := dialUDPSOCKS5(up, target, udpAssociateTimeout)
			if err == nil {
				return conn, "代理(" + SanitizeUpstreamAddr(up) + ")"
			}
			s.warnUDPUpstream(err, up)
		}
	}
	conn, err := net.Dial("udp", target)
	if err != nil {
		return nil, ""
	}
	return conn, "直连"
}

// warnUDPUpstream 把「上游不支持 UDP」的告警限制到每分钟一条。
//
// 这是能力缺失而不是代理故障：不能因此丢掉上游（TCP 还要用它），
// 所以和 noteProxyFailure 分开处理。
func (s *Server) warnUDPUpstream(err error, upstream string) {
	now := time.Now().Unix()
	last := udpUpstreamWarnAt.Load()
	if now-last < 60 {
		return
	}
	if !udpUpstreamWarnAt.CompareAndSwap(last, now) {
		return
	}
	s.warnf("上游代理 %s 无法转发 UDP（%v）：QUIC、语音、游戏等 UDP 流量改为直连，"+
		"境外 UDP 目标可能连不上。若代理确实支持 UDP，请检查其 UDP 开关", SanitizeUpstreamAddr(upstream), err)
}
