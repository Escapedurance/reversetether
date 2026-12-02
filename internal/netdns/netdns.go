// Package netdns 探测本机可用的上游 DNS。
package netdns

import (
	"os"
	"strings"
)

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
