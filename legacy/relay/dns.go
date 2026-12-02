package main

import (
	"fmt"
	"os"
	"strings"
)

// logf 是带前缀的简单日志输出。
func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "[rvt] "+format+"\n", args...)
}

// detectDNS 按优先级选择上游 DNS：
// 环境变量 RVT_DNS > 系统配置 > 公共 DNS 兜底。
func detectDNS() string {
	if v := strings.TrimSpace(os.Getenv("RVT_DNS")); v != "" {
		return firstDNS(v)
	}
	if v := systemDNS(); v != "" {
		return v
	}
	return "223.5.5.5"
}

// firstDNS 从 "8.8.8.8, 1.1.1.1" 这类配置里取第一个地址。
func firstDNS(s string) string {
	for _, part := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t'
	}) {
		if part != "" {
			return part
		}
	}
	return ""
}
