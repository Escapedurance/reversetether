package relay

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Escapedurance/reversetether/internal/protocol"
)

// isProbeClose 判断握手失败是否只是对端连上就断开（端口探活）。
func isProbeClose(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "reset") || strings.Contains(msg, "中止")
}

func (s *Server) handle(conn net.Conn) {
	s.handleConn(conn, false)
}

func (s *Server) handleConn(conn net.Conn, preAuth bool) {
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

	authKey, authAEAD, requireAuth := s.authConfig()
	var hdr *protocol.Header
	streamConn := conn

	switch string(magic[:]) {
	case protocol.MuxMagic:
		// 强制认证模式下禁止未加密的外层 RVTM 主干，防未授权帧注入与资源耗尽；
		// 已在外层完成 RVTS 加密升级的连接通过 ProtoMux 路径进入。
		if requireAuth && !preAuth {
			s.logAuthReject("拒绝未认证的明文复用连接", conn.RemoteAddr(), protocol.ErrPlainBlocked)
			return
		}
		_ = conn.SetDeadline(time.Time{})
		sess, err := protocol.NewServerMux(conn)
		if err != nil {
			if s.verbose && !isProbeClose(err) {
				s.logf("复用通道握手失败 %s: %v", conn.RemoteAddr(), err)
			}
			return
		}
		defer func() { _ = sess.Close() }()
		for {
			st, err := sess.AcceptStream()
			if err != nil {
				return
			}
			go s.handleConn(st, preAuth)
		}
	case protocol.SecureMagic:
		if len(authKey) != protocol.KeySize {
			if s.verbose {
				s.logf("拒绝未配置密钥的加密隧道连接 %s", conn.RemoteAddr())
			}
			return
		}
		var accept func(status uint8) (net.Conn, error)
		var err error
		hdr, accept, err = protocol.ServerSecureHandshakeWithAEAD(conn, authKey, authAEAD)
		if err != nil {
			if !isProbeClose(err) {
				s.logAuthReject("拒绝未授权隧道连接", conn.RemoteAddr(), err)
			}
			return
		}
		// RVTS 外层升级为加密多路复用主干：整条主干一次认证并加密，
		// 内层逻辑流继承 preAuth=true，无需逐流重复 AEAD 握手。
		if hdr.Proto == protocol.ProtoMux {
			secConn, err := accept(protocol.StatusOK)
			if err != nil {
				return
			}
			_ = secConn.SetDeadline(time.Time{})
			var muxMagic [4]byte
			if _, err := io.ReadFull(secConn, muxMagic[:]); err != nil {
				return
			}
			if string(muxMagic[:]) != protocol.MuxMagic {
				if s.verbose {
					s.logf("加密复用通道魔数异常 %s", conn.RemoteAddr())
				}
				return
			}
			sess, err := protocol.NewServerMux(secConn)
			if err != nil {
				if s.verbose && !isProbeClose(err) {
					s.logf("加密复用通道握手失败 %s: %v", conn.RemoteAddr(), err)
				}
				return
			}
			defer func() { _ = sess.Close() }()
			for {
				st, err := sess.AcceptStream()
				if err != nil {
					return
				}
				go s.handleConn(st, true)
			}
		}
		streamConn = &handshakeStatusConn{Conn: conn, accept: accept}
	case protocol.Magic:
		if requireAuth && !preAuth {
			s.logAuthReject("拒绝明文未认证连接", conn.RemoteAddr(), protocol.ErrPlainBlocked)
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
		if hdr.Proto == protocol.ProtoMux {
			return
		}
	default:
		if s.verbose {
			s.logf("丢弃非法连接 %s: %v", conn.RemoteAddr(), protocol.ErrBadMagic)
		}
		return
	}
	_ = conn.SetDeadline(time.Time{})

	// 并发流硬上限，防止异常连接风暴耗尽宿主机 FD 与内存。
	if s.streamSem != nil {
		select {
		case s.streamSem <- struct{}{}:
			defer func() { <-s.streamSem }()
		default:
			_, _ = streamConn.Write([]byte{protocol.StatusRefused})
			s.failures.Add(1)
			if s.verbose {
				s.warnf("活跃流已达上限（%d），拒绝新流 %s", cap(s.streamSem), hdr.String())
			}
			return
		}
	}

	s.totalStreams.Add(1)
	s.activeStreams.Add(1)
	defer s.activeStreams.Add(-1)

	switch hdr.Proto {
	case protocol.ProtoTCP:
		s.tcpActive.Add(1)
		defer s.tcpActive.Add(-1)
		s.proxyTCP(streamConn, hdr)
	case protocol.ProtoUDP:
		s.udpActive.Add(1)
		defer s.udpActive.Add(-1)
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
	return c.Close()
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

	bp := udpBufPool.Get().(*[]byte)
	defer udpBufPool.Put(bp)
	req, err := protocol.ReadFrame(client, *bp)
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

	if s.isLoopbackBlocked(hdr.IP()) {
		_, _ = client.Write([]byte{protocol.StatusRefused})
		s.failures.Add(1)
		return
	}

	s.proxyTCPTo(client, targetAddr(hdr))
}

// proxyTCPTo 直连目标并做全双工转发。
func (s *Server) proxyTCPTo(client net.Conn, addr string) {
	// 直连模式使用 6 秒拨号超时（而非默认 15 秒），避免不可达节点或 P2P 探测长时间占用流槽位。
	quick := s.dialer
	quick.Timeout = 6 * time.Second
	remote, err := quick.Dial("tcp", addr)
	if err != nil {
		_, _ = client.Write([]byte{protocol.StatusRefused})
		s.failures.Add(1)
		s.logTCPDialFailure(addr, err)
		return
	}
	tuneConn(remote)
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

	sniffBp := sniffBufPool.Get().(*[]byte)
	prefix := sniffPrefixInto(client, *sniffBp)
	host := hdr.IP().String()
	named := false
	if name := sniffHost(prefix); name != "" {
		host = name
		named = true
	}
	if s.isBlockedHostPort(host, hdr.Port) {
		sniffBufPool.Put(sniffBp)
		s.failures.Add(1)
		return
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
	useProxy := (named && s.shouldProxyHost(host)) || (!named && s.routeMode == "proxy")
	if s.trace.Load() {
		route := "直连"
		if useProxy {
			route = "代理"
		}
		s.logf("[trace] TCP %s (ip %s) → %s", target, hdr.IP(), route)
	}
	if useProxy {
		remote, err = s.dial(target)
		if err != nil {
			// 上游代理拒绝或节点异常时尝试短超时直连兜底，避免未命中白名单的
			// 国内域名/CDN 被代理拒连后直接失败。
			quick := s.dialer
			quick.Timeout = 4 * time.Second
			if directConn, directErr := quick.Dial("tcp", target); directErr == nil {
				tuneConn(directConn)
				remote, err = directConn, nil
			}
		}
	} else {
		// 裸 TCP 直连给短超时：目标是黑洞时不必让手机干等 15 秒，
		// 快速失败后还有回退代理的机会。
		quick := s.dialer
		quick.Timeout = 5 * time.Second
		remote, err = quick.Dial("tcp", target)
		if err == nil {
			tuneConn(remote)
		} else if s.Upstream() != "" {
			// 直连失败就试代理，不区分「嗅不到域名」还是「国内域名」：
			// 国内名单是后缀启发式，误判（自建、跨境 CDN、被墙的国内域名）
			// 时如果不回退，用户看到的就是「这个 App 不走代理」。
			remote, err = s.dial(target)
		}
	}
	if err != nil {
		sniffBufPool.Put(sniffBp)
		// 已经回过 OK，无法再改状态字节，只能断开让手机侧感知失败。
		s.failures.Add(1)
		s.logTCPDialFailure(target, err)
		return
	}
	defer remote.Close()

	// 嗅探读到的首包必须原样转给目标，不能丢；写完立即归还池化缓冲。
	if len(prefix) > 0 {
		n, writeErr := remote.Write(prefix)
		sniffBufPool.Put(sniffBp)
		s.bytesUp.Add(int64(n))
		if writeErr != nil {
			return
		}
	} else {
		sniffBufPool.Put(sniffBp)
	}

	s.pipeStreams(client, remote)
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
	if !s.allowQUIC && hdr.Port == 443 {
		// 禁用 QUIC（UDP 443），促使 Google Play / Cronet 立即回退 TCP HTTPS 走 SNI 域名分流。
		if s.trace.Load() {
			s.logf("[trace] UDP %s → 拒绝(禁用QUIC)", target)
		}
		_, _ = client.Write([]byte{protocol.StatusRefused})
		return
	}
	if (hdr.Port != 53 || !s.shouldRewriteDNS(hdr)) && s.isLoopbackBlocked(hdr.IP()) {
		_, _ = client.Write([]byte{protocol.StatusRefused})
		s.failures.Add(1)
		return
	}

	remote, route := s.dialUDP(target)
	if s.trace.Load() && hdr.Port != 53 {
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

	done := make(chan struct{})

	// 手机 → 目标（当前 goroutine 承担下行，少开 1 个空闲等待 goroutine）
	go func() {
		defer close(done)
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
	for {
		_ = remote.SetReadDeadline(time.Now().Add(2 * time.Minute))
		n, err := remote.Read(downBuf)
		if err != nil {
			client.Close()
			break
		}
		if err := protocol.WriteFrame(client, downBuf[:n]); err != nil {
			break
		}
		s.bytesDown.Add(int64(n))
	}

	<-done
}

// proxyDNSUDP 把一条手机 UDP DNS 会话翻译成 DoT 查询。
func (s *Server) proxyDNSUDP(client net.Conn) {
	bp := udpBufPool.Get().(*[]byte)
	defer udpBufPool.Put(bp)
	buf := *bp
	for {
		_ = client.SetReadDeadline(time.Now().Add(2 * time.Minute))
		query, err := protocol.ReadFrame(client, buf)
		if err != nil {
			return
		}
		_ = client.SetReadDeadline(time.Time{})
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

// isLoopbackBlocked 判断是否因开启本机回环防护而拦截目标 IP（防本机 SSRF）。
func (s *Server) isLoopbackBlocked(ip net.IP) bool {
	return s.blockLoopback.Load() && ip != nil && ip.IsLoopback()
}

// isBlockedHostPort 在嗅探到 Host/SNI 后做二次本机回环防护，避免通过伪造域名回连管理端口、中继自身或本机服务。
func (s *Server) isBlockedHostPort(host string, port uint16) bool {
	isLoop := isLoopbackHostName(host)
	var ip net.IP
	if !isLoop {
		ip = net.ParseIP(host)
		isLoop = ip != nil && ip.IsLoopback()
	}
	if !isLoop {
		return false
	}
	if s.blockLoopback.Load() {
		return true
	}
	if bp := int(s.blockedPort.Load()); bp > 0 && port == uint16(bp) {
		return true
	}
	if tcpAddr := s.listenAddr.Load(); tcpAddr != nil && port == uint16(tcpAddr.Port) {
		return true
	}
	return false
}

// isSelfTarget 判断目标是否就是中继自己或被禁止回连的本机管理端口，避免回环与越权访问。
func (s *Server) isSelfTarget(hdr *protocol.Header) bool {
	ip := hdr.IP()
	if bp := int(s.blockedPort.Load()); bp > 0 && hdr.Port == uint16(bp) && ip.IsLoopback() {
		return true
	}
	tcpAddr := s.listenAddr.Load()
	if tcpAddr == nil {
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
	var (
		armOnce     sync.Once
		timerMu     sync.Mutex
		graceTimer  *time.Timer
		streamsDone bool
	)
	armGrace := func() {
		armOnce.Do(func() {
			timerMu.Lock()
			if !streamsDone {
				graceTimer = time.AfterFunc(s.grace(), func() {
					_ = client.Close()
					_ = remote.Close()
				})
			}
			timerMu.Unlock()
		})
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		bp := copyBufPool.Get().(*[]byte)
		defer copyBufPool.Put(bp)
		_, _ = io.CopyBuffer(countingWriter{remote, &s.bytesUp}, client, *bp)
		closeWrite(remote)
		armGrace()
	}()

	// 当前 goroutine 直接执行下行拷贝，每条 TCP 流省去 1 个空闲等待 goroutine。
	downBp := copyBufPool.Get().(*[]byte)
	_, _ = io.CopyBuffer(countingWriter{client, &s.bytesDown}, remote, *downBp)
	copyBufPool.Put(downBp)
	closeWrite(client)
	armGrace()

	<-done
	timerMu.Lock()
	streamsDone = true
	if graceTimer != nil {
		graceTimer.Stop()
	}
	timerMu.Unlock()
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
