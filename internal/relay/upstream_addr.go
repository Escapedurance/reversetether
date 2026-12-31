package relay

import (
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// UpstreamSpec 描述解析后的上游代理配置（支持 HTTP/HTTPS 与 SOCKS5，含可选用户名密码鉴权）。
type UpstreamSpec struct {
	Scheme   string // "http" | "socks5"（默认 "http"）
	HostPort string // "127.0.0.1:7890"
	Username string
	Password string
}

// ParseUpstreamAddr 解析用户输入的代理地址：
//   - "127.0.0.1:7890"（默认 HTTP/混合代理）
//   - "http://user:pass@127.0.0.1:7890"
//   - "socks5://user:pass@127.0.0.1:1080"
func ParseUpstreamAddr(raw string) (UpstreamSpec, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return UpstreamSpec{}, nil
	}

	scheme := "http"
	var username, password, hostPort string

	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return UpstreamSpec{}, fmt.Errorf("上游代理地址格式非法: %w", err)
		}
		sc := strings.ToLower(strings.TrimSpace(u.Scheme))
		switch sc {
		case "http", "https":
			scheme = "http"
		case "socks5", "socks5h":
			scheme = "socks5"
		default:
			return UpstreamSpec{}, fmt.Errorf("不支持的上游代理协议 %q（仅支持 http / socks5）", u.Scheme)
		}
		if u.User != nil {
			username = u.User.Username()
			password, _ = u.User.Password()
		}
		hostPort = u.Host
	} else {
		hostPort = s
	}

	host, portStr, err := net.SplitHostPort(hostPort)
	if err != nil || strings.TrimSpace(host) == "" {
		return UpstreamSpec{}, fmt.Errorf("上游代理地址格式应为 host:port 或 http(s)/socks5://[user:pass@]host:port")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return UpstreamSpec{}, fmt.Errorf("上游代理端口需在 1 至 65535 之间")
	}
	if len(username) > 255 || len(password) > 255 {
		return UpstreamSpec{}, fmt.Errorf("上游代理认证用户名或密码长度不能超过 255 字节")
	}

	return UpstreamSpec{
		Scheme:   scheme,
		HostPort: net.JoinHostPort(strings.TrimSpace(host), portStr),
		Username: username,
		Password: password,
	}, nil
}

// HasAuth 返回是否配置了代理用户名或密码。
func (u UpstreamSpec) HasAuth() bool {
	return u.Username != "" || u.Password != ""
}

// ProxyAuthHeader 返回 HTTP CONNECT 使用的 Proxy-Authorization 头（含尾随 CRLF）；无鉴权时为空串。
func (u UpstreamSpec) ProxyAuthHeader() string {
	if !u.HasAuth() {
		return ""
	}
	cred := base64.StdEncoding.EncodeToString([]byte(u.Username + ":" + u.Password))
	return "Proxy-Authorization: Basic " + cred + "\r\n"
}

// Display 返回脱敏后的展示串（不暴露密码），用于日志和 UI 状态。
func (u UpstreamSpec) Display() string {
	if u.HostPort == "" {
		return ""
	}
	prefix := ""
	if u.Scheme == "socks5" {
		prefix = "socks5://"
	} else if u.HasAuth() {
		prefix = "http://"
	}
	if u.HasAuth() {
		return prefix + u.Username + ":***@" + u.HostPort
	}
	return prefix + u.HostPort
}

// SanitizeUpstreamAddr 对任意上游代理字符串做脱敏，防止日志/UI 泄露明文密码。
func SanitizeUpstreamAddr(raw string) string {
	spec, err := ParseUpstreamAddr(raw)
	if err != nil || spec.HostPort == "" {
		return strings.TrimSpace(raw)
	}
	return spec.Display()
}
