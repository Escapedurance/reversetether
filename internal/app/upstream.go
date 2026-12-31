package app

import (
	"bufio"
	"context"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/Escapedurance/reversetether/internal/relay"
)

// commonProxyPorts 覆盖主流代理客户端的默认本地 HTTP/混合代理端口：
// - Clash / Clash Verge / Clash Nyanpasu / Mihomo Party / FlClash / Bowel / Stash: 7890, 7897, 7891-7893, 7898, 7899, 17890, 33210
// - v2rayN / v2rayA / NekoBox / NekoRay / Hiddify / Qv2ray / sing-box: 10809, 10808, 10810, 10811, 2080, 2081, 12334, 20171, 20172, 8889, 2334
// - Shadowsocks / Privoxy / Surge / V2RayU / Netch / 通用: 1080, 1081, 8118, 6152, 4780, 2801, 10800, 15732
var commonProxyPorts = []string{
	"127.0.0.1:7890",
	"127.0.0.1:7897",
	"127.0.0.1:7891",
	"127.0.0.1:7892",
	"127.0.0.1:7893",
	"127.0.0.1:7898",
	"127.0.0.1:7899",
	"127.0.0.1:10809",
	"127.0.0.1:10808",
	"127.0.0.1:10810",
	"127.0.0.1:10811",
	"127.0.0.1:2080",
	"127.0.0.1:2081",
	"127.0.0.1:12334",
	"127.0.0.1:20171",
	"127.0.0.1:20172",
	"127.0.0.1:8889",
	"127.0.0.1:1080",
	"127.0.0.1:1081",
	"127.0.0.1:8118",
	"127.0.0.1:6152",
	"127.0.0.1:4780",
	"127.0.0.1:2801",
	"127.0.0.1:2334",
	"127.0.0.1:10800",
	"127.0.0.1:15732",
	"127.0.0.1:17890",
	"127.0.0.1:33210",
}

// knownProxyProcessKeywords 用于在动态端口扫描中优先识别各类代理软件进程。
var knownProxyProcessKeywords = []string{
	"clash", "mihomo", "sing-box", "singbox", "v2ray", "xray",
	"hiddify", "nekobox", "nekoray", "flclash", "bowel", "verge",
	"nyanpasu", "netch", "shadowsocks", "ss-local", "privoxy",
	"trojan", "hysteria", "naive", "surge", "daed", "dae", //nolint:misspell // daed 为代理程序名
	"karing", "v2box", "loon", "stash", "kitsunebi", "brook",
	"tuic", "juicity", "glider", "gost", "qv2ray", "sparkle",
	"mihomo-party", "proxy",
}

// excludedListenerPorts 排除本程序自身端口、adb 与常见非代理基础服务端口。
var excludedListenerPorts = map[uint16]bool{
	135: true, 139: true, 445: true,
	3306: true, 3389: true, 5037: true, 5432: true, 5900: true, 5985: true, 5986: true,
	6379: true, 8787: true, 9090: true, 27017: true,
	31416: true, 31418: true, 31419: true,
}

const (
	proxyDialTimeout        = 300 * time.Millisecond
	proxyVerifyTimeout      = 2500 * time.Millisecond
	proxyUnknownPortTimeout = 1200 * time.Millisecond
	maxUnknownListenerScan  = 48
)

type localListener struct {
	Addr    string
	Port    uint16
	Process string
}

// DetectUpstream 找一个可用的本机 HTTP/混合代理，作为手机流量的出口。
//
// 采用三层并发探测策略，兼顾速度与全软件兼容：
//  1. 优先探测系统代理（含 TUN 模式下保留的历史 ProxyServer）+ 主流代理常见端口；
//  2. 若未命中，通过系统 TCP 监听表优先探测已知代理进程监听的任意自定义端口；
//  3. 仍未命中时，对本机其余用户态监听端口做短超时兜底探测。
func DetectUpstream() string {
	// 代理软件启动或切换配置的瞬间，端口可能刚在监听但还没准备好转发。
	// 第一层先做最多 2 轮探测，再进入动态监听表发现，避免漏检自定义端口或小众代理客户端。
	for attempt := 0; attempt < 2; attempt++ {
		tier1 := upstreamCandidates()
		if addr := probeFirstProxy(tier1, proxyVerifyTimeout, verifyHTTPProxyCtx); addr != "" {
			return addr
		}
		if attempt == 0 {
			seen := make(map[string]bool, len(tier1))
			for _, a := range tier1 {
				seen[a] = true
			}
			knownProc, otherProc := discoverListenerCandidates(seen)
			if len(knownProc) > 0 {
				if addr := probeFirstProxy(knownProc, proxyVerifyTimeout, verifyHTTPProxyCtx); addr != "" {
					return addr
				}
			}
			if len(otherProc) > 0 {
				if addr := probeFirstProxy(otherProc, proxyUnknownPortTimeout, verifyHTTPProxyCtx); addr != "" {
					return addr
				}
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	return ""
}

// upstreamCandidates 按优先级返回第一层候选上游地址（系统代理 + 常见端口）。
//
// 刻意不读 HTTP_PROXY 环境变量：那类变量常常是 IDE、沙箱或某个桌面软件的内部代理，
// 只放行少数域名，拿它当手机出口会得到大量 "502 Bad Gateway"，比直连还差。
func upstreamCandidates() []string {
	var out []string
	seen := map[string]bool{}

	add := func(addr string) {
		addr = strings.TrimSpace(addr)
		if addr == "" || seen[addr] || isExcludedProxyAddr(addr) {
			return
		}
		seen[addr] = true
		out = append(out, addr)
	}

	activeSys, rememberedSys := detectSystemProxies()
	add(activeSys)
	add(rememberedSys)
	for _, a := range commonProxyPorts {
		add(a)
	}
	return out
}

func discoverListenerCandidates(seen map[string]bool) (knownProc, otherProc []string) {
	listeners := listLocalTCPListeners()
	for _, l := range listeners {
		if l.Port < 1024 || excludedListenerPorts[l.Port] {
			continue
		}
		if l.Addr == "" || seen[l.Addr] || isExcludedProxyAddr(l.Addr) {
			continue
		}
		seen[l.Addr] = true
		if isKnownProxyProcess(l.Process) {
			knownProc = append(knownProc, l.Addr)
		} else if len(otherProc) < maxUnknownListenerScan {
			otherProc = append(otherProc, l.Addr)
		}
	}
	return knownProc, otherProc
}

func isKnownProxyProcess(procName string) bool {
	p := strings.ToLower(strings.TrimSpace(procName))
	if p == "" {
		return false
	}
	for _, kw := range knownProxyProcessKeywords {
		if strings.Contains(p, kw) {
			return true
		}
	}
	return false
}

func isExcludedProxyAddr(addr string) bool {
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return true
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p < 1 || p > 65535 {
		return true
	}
	return excludedListenerPorts[uint16(p)]
}

// probeFirstProxy 并发探测 candidates，按传入顺序返回首个可用代理并在命中后立即取消其余探测。
func probeFirstProxy(
	candidates []string,
	timeout time.Duration,
	verify func(ctx context.Context, addr string, timeout time.Duration) bool,
) string {
	if len(candidates) == 0 {
		return ""
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const maxConcurrency = 16
	sem := make(chan struct{}, maxConcurrency)
	results := make([]chan bool, len(candidates))

	for i, addr := range candidates {
		ch := make(chan bool, 1)
		results[i] = ch
		go func(target string, out chan bool) {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				out <- false
				return
			}
			if ctx.Err() != nil {
				out <- false
				return
			}
			out <- verify(ctx, target, timeout)
		}(addr, ch)
	}

	for i, ch := range results {
		if <-ch {
			cancel()
			return candidates[i]
		}
	}
	return ""
}

// parseSystemProxyAddr 从系统代理配置串中提取本机回环 HTTP 代理地址（host:port）。
// 支持 "127.0.0.1:7890"、"http://127.0.0.1:7890" 及 "http=127.0.0.1:7890;https=..." 格式；
// 仅接受本机回环地址，避免误接入非本机代理。
func parseSystemProxyAddr(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	candidates := []string{raw}
	if strings.Contains(raw, "=") {
		candidates = nil
		var httpsFallback string
		for _, part := range strings.Split(raw, ";") {
			kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
			if len(kv) != 2 {
				continue
			}
			k := strings.ToLower(strings.TrimSpace(kv[0]))
			v := strings.TrimSpace(kv[1])
			switch k {
			case "http":
				candidates = append([]string{v}, candidates...)
			case "https":
				httpsFallback = v
			}
		}
		if httpsFallback != "" {
			candidates = append(candidates, httpsFallback)
		}
	}

	for _, c := range candidates {
		c = strings.TrimSpace(c)
		c = strings.TrimPrefix(c, "http://")
		c = strings.TrimPrefix(c, "https://")
		if idx := strings.IndexByte(c, '/'); idx >= 0 {
			c = c[:idx]
		}
		host, port, err := net.SplitHostPort(c)
		if err != nil || port == "" {
			continue
		}
		h := strings.ToLower(strings.TrimSpace(host))
		if h == "localhost" {
			return net.JoinHostPort("127.0.0.1", port)
		}
		if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
			return net.JoinHostPort(ip.String(), port)
		}
	}
	return ""
}

// verifyHTTPProxy 确认 addr 确实是一个可用的 HTTP 代理。
func verifyHTTPProxy(addr string) bool {
	return verifyHTTPProxyCtx(context.Background(), addr, proxyVerifyTimeout)
}

// verifyHTTPProxyCtx 确认 addr 能正常完成一次 HTTP CONNECT（或 SOCKS5）握手。
func verifyHTTPProxyCtx(ctx context.Context, addr string, timeout time.Duration) bool {
	spec, err := relay.ParseUpstreamAddr(addr)
	if err != nil || spec.HostPort == "" {
		spec = relay.UpstreamSpec{Scheme: "http", HostPort: addr}
	}

	dialCtx, cancel := context.WithTimeout(ctx, proxyDialTimeout)
	defer cancel()

	var d net.Dialer
	conn, err := d.DialContext(dialCtx, "tcp", spec.HostPort)
	if err != nil {
		return false
	}
	defer conn.Close()

	// 若外层 ctx 被取消（其他更高优先级候选已命中），立即关闭连接打断阻塞读。
	stopWatch := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})
	defer stopWatch()

	_ = conn.SetDeadline(time.Now().Add(timeout))
	if spec.Scheme == "socks5" {
		methods := []byte{0x05, 0x01, 0x00}
		if spec.HasAuth() {
			methods = []byte{0x05, 0x02, 0x00, 0x02}
		}
		if _, err := conn.Write(methods); err != nil {
			return false
		}
		var greet [2]byte
		if _, err := io.ReadFull(conn, greet[:]); err != nil || greet[0] != 0x05 {
			return false
		}
		if greet[1] == 0x00 {
			return true
		}
		if greet[1] == 0x02 && spec.HasAuth() {
			authReq := make([]byte, 0, 3+len(spec.Username)+len(spec.Password))
			authReq = append(authReq, 0x01, byte(len(spec.Username)))
			authReq = append(authReq, spec.Username...)
			authReq = append(authReq, byte(len(spec.Password)))
			authReq = append(authReq, spec.Password...)
			if _, err := conn.Write(authReq); err != nil {
				return false
			}
			var authResp [2]byte
			if _, err := io.ReadFull(conn, authResp[:]); err != nil {
				return false
			}
			return authResp[1] == 0x00
		}
		return false
	}

	req := "CONNECT www.baidu.com:443 HTTP/1.1\r\nHost: www.baidu.com:443\r\n" + spec.ProxyAuthHeader() + "\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		return false
	}
	line, err := bufio.NewReaderSize(conn, 256).ReadString('\n')
	if err != nil {
		return false
	}
	return isHTTPConnect200(line)
}

// isHTTPConnect200 严格校验代理响应状态行是否为 HTTP/1.x 200，避免把非 HTTP 服务误判为代理。
func isHTTPConnect200(statusLine string) bool {
	if !strings.HasPrefix(statusLine, "HTTP/1.") {
		return false
	}
	sp := strings.IndexByte(statusLine, ' ')
	if sp < 0 || sp+4 > len(statusLine) {
		return false
	}
	if statusLine[sp+1:sp+4] != "200" {
		return false
	}
	if sp+4 == len(statusLine) {
		return true
	}
	next := statusLine[sp+4]
	return next == ' ' || next == '\r' || next == '\n'
}
