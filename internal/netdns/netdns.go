// Package netdns 探测本机可用的上游 DNS。
package netdns

import (
	"net"
	"os"
	"strings"
)

// isUsableUpstreamIP 判断探测到的系统 DNS 地址是否适合作为中继上游 DNS。
//
// 过滤掉以下几类会把手机域名解析拖垮或指向死路的地址：
//   - 未指定地址（0.0.0.0 / ::）
//   - 回环地址（127.0.0.0/8 / ::1）：通常是本机代理或失效桩
//   - 链路本地地址（169.254.0.0/16 / fe80::/10）
//   - Clash / Mihomo / V2Ray TUN fake-ip 段（198.18.0.0/15，如 198.18.0.2）：
//     会导致国内 CDN 调度失准甚至 NXDOMAIN
//   - Windows 废弃 site-local 占位 IPv6 DNS（fec0::/10，如 fec0:0:0:ffff::1）
func isUsableUpstreamIP(ip net.IP) bool {
	if ip == nil || ip.IsUnspecified() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		// 198.18.0.0/15 (RFC 2544 benchmark / Clash fake-ip)
		if v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
			return false
		}
		return true
	}
	// IPv6 fec0::/10 (Windows dummy site-local DNS fec0:0:0:ffff::1..3)
	if len(ip) == net.IPv6len && ip[0] == 0xfe && (ip[1]&0xc0) == 0xc0 {
		return false
	}
	return true
}

// pickBestDNS 从候选 DNS 列表中挑出最合适的上游地址：优先 IPv4，跳过无效/fake-ip。
func pickBestDNS(candidates []net.IP) string {
	var fallbackV6 string
	for _, ip := range candidates {
		if !isUsableUpstreamIP(ip) {
			continue
		}
		if v4 := ip.To4(); v4 != nil {
			return v4.String()
		}
		if fallbackV6 == "" {
			fallbackV6 = ip.String()
		}
	}
	return fallbackV6
}

// Detect 按优先级选择上游 DNS：
// 环境变量 RVT_DNS > 系统配置 > 公共 DNS 兜底。
func Detect() string {
	if v := strings.TrimSpace(os.Getenv("RVT_DNS")); v != "" {
		if d := First(v); d != "" {
			return d
		}
	}
	if v := systemDNS(); v != "" {
		return v
	}
	return "223.5.5.5"
}

// First 从 "8.8.8.8, 1.1.1.1" 这类配置里取第一个地址。
func First(s string) string {
	for _, part := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t'
	}) {
		if part != "" {
			return part
		}
	}
	return ""
}
