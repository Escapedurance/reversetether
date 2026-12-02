package app

import (
	"bufio"
	"net"
	"strings"
	"time"
)

// commonProxyPorts 是常见的本地代理监听端口。
//
// Clash / Clash Verge 7890 / 7897，V2RayN 10809（HTTP）/10808（SOCKS），
// 通用 SOCKS/HTTP 1080，部分客户端用 2080 / 8889。
var commonProxyPorts = []string{
	"127.0.0.1:7890",
	"127.0.0.1:7897",
	"127.0.0.1:7891",
	"127.0.0.1:10809",
	"127.0.0.1:10808",
	"127.0.0.1:2080",
	"127.0.0.1:1080",
	"127.0.0.1:8889",
}

// DetectUpstream 找一个可用的本机 HTTP 代理，作为手机流量的出口。
//
// 手机借电脑上网时，电脑本身通常靠本地代理软件翻墙。不接上游的话，
// 代理会把手机流量直接丢给运营商出口：国内站点正常，Google / Play
// 全部超时，用户看到的现象就是"手机没网"。
//
// 只认能成功完成一次 CONNECT 的地址：端口在监听不代表它是代理，
// 把流量转给一个非代理服务会让手机比直连还糟。
func DetectUpstream() string {
	// 代理软件启动或切换配置的瞬间，端口可能刚在监听但还没准备好转发。
	// 只探测一次会漏掉，导致整条隧道退化成直连、境外站点全部超时。
	for attempt := 0; attempt < 3; attempt++ {
		for _, addr := range upstreamCandidates() {
			if verifyHTTPProxy(addr) {
				return addr
			}
		}
		if attempt < 2 {
			time.Sleep(250 * time.Millisecond)
		}
	}
	return ""
}

// upstreamCandidates 按优先级返回候选上游地址。
//
// 只认已知的代理软件端口，**刻意不读 HTTP_PROXY 环境变量**：
// 那类变量常常是 IDE、沙箱或某个桌面软件的内部代理，只放行少数域名，
// 拿它当手机出口会得到大量 "502 Bad Gateway"，比直连还差。
func upstreamCandidates() []string {
	var out []string
	seen := map[string]bool{}

	add := func(addr string) {
		addr = strings.TrimSpace(addr)
		if addr == "" || seen[addr] {
			return
		}
		// 排除本程序自己的端口，否则会形成回环，手机直接断网。
		if strings.HasSuffix(addr, ":31418") || strings.HasSuffix(addr, ":31419") {
			return
		}
		seen[addr] = true
		out = append(out, addr)
	}

	for _, a := range commonProxyPorts {
		add(a)
	}
	return out
}

// verifyHTTPProxy 确认 addr 确实是一个可用的 HTTP 代理。
//
// 判据：能完成一次到 www.baidu.com:443 的 CONNECT 并拿到 200。
func verifyHTTPProxy(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))

	if _, err := conn.Write([]byte(
		"CONNECT www.baidu.com:443 HTTP/1.1\r\nHost: www.baidu.com:443\r\n\r\n")); err != nil {
		return false
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return false
	}
	return strings.Contains(line, " 200")
}
