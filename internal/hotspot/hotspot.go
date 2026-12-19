// Package hotspot 提供类似 Connectify Hotspot 的网络共享能力：
//   - 原生 WinRT 移动热点：支持共享源选择、2.4/5/6 GHz 频段切换、扫码密码读取、已连设备列表与实时流量统计
//   - 管理员进阶能力：单设备禁网/放行（Windows Firewall COM）、有线网口共享（ICS COM）、
//     局域网代理桥接（含 PAC）、自定义 DNS 预设与全网广告拦截
package hotspot

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"unicode/utf8"
)

const (
	BandAuto = "auto"
	Band24   = "2.4"
	Band5    = "5"
	Band6    = "6"
)

const (
	DNSPresetSystem           = "system"
	DNSPresetCloudflare       = "cloudflare"
	DNSPresetCloudflareFamily = "cloudflare_family"
	DNSPresetGoogle           = "google"
	DNSPresetAliDNS           = "alidns"
	DNSPresetQuad9            = "quad9"
	DNSPresetCustom           = "custom"
)

// ShareProfile 描述一个可供热点共享的网络连接源（对标 Connectify "Internet to Share"）。
type ShareProfile struct {
	ID          string `json:"id"`          // 网卡 GUID
	Name        string `json:"name"`        // 配置文件名称（Wi-Fi SSID 或连接名）
	AdapterName string `json:"adapterName"` // 网卡友好名（如「以太网」「WLAN」「Meta」）
	Type        string `json:"type"`        // wifi / ethernet / cellular / vpn / other
	Connected   bool   `json:"connected"`   // 是否已联网
	Default     bool   `json:"default"`     // 是否为当前默认上网连接
	Sharable    bool   `json:"sharable"`    // 系统是否允许共享该连接
}

// WiredAdapter 描述可供有线网口共享（Wired Router / ICS）使用的网卡。
type WiredAdapter struct {
	GUID           string `json:"guid"`
	Name           string `json:"name"`
	DeviceName     string `json:"deviceName"`
	MediaType      string `json:"mediaType"` // ethernet / wifi / other
	Connected      bool   `json:"connected"`
	SharingEnabled bool   `json:"sharingEnabled"`
	SharingRole    string `json:"sharingRole"` // public / private / ""
}

// Client 描述当前连接到热点的一台客户端设备。
type Client struct {
	MAC      string `json:"mac"`
	IP       string `json:"ip"`
	HostName string `json:"hostName"`
	Vendor   string `json:"vendor"`
	Blocked  bool   `json:"blocked"`
}

// TrafficStats 是热点虚拟网卡的累计流量与实时速率（字节 / 字节每秒）。
type TrafficStats struct {
	BytesSent uint64 `json:"bytesSent"`
	BytesRecv uint64 `json:"bytesRecv"`
	UpSpeed   uint64 `json:"upSpeed"`
	DownSpeed uint64 `json:"downSpeed"`
}

// ProxyBridgeStatus 描述局域网代理桥接状态（将本机代理共享给热点设备）。
type ProxyBridgeStatus struct {
	Enabled    bool   `json:"enabled"`
	Running    bool   `json:"running"`
	Port       int    `json:"port"`
	ListenAddr string `json:"listenAddr"`
	Upstream   string `json:"upstream"`
	PacURL     string `json:"pacUrl"`
	FirewallOK bool   `json:"firewallOk"`
	Error      string `json:"error,omitempty"`
}

// WiredRouterStatus 描述有线网口共享（ICS）状态。
type WiredRouterStatus struct {
	Supported   bool   `json:"supported"`
	Running     bool   `json:"running"`
	PublicGUID  string `json:"publicGuid,omitempty"`
	PublicName  string `json:"publicName,omitempty"`
	PrivateGUID string `json:"privateGuid,omitempty"`
	PrivateName string `json:"privateName,omitempty"`
	Error       string `json:"error,omitempty"`
}

// DNSProtectionStatus 描述自定义 DNS 与全网广告拦截状态。
type DNSProtectionStatus struct {
	Enabled        bool   `json:"enabled"`
	Active         bool   `json:"active"`
	Preset         string `json:"preset"`
	CustomDNS      string `json:"customDns,omitempty"`
	Upstream       string `json:"upstream,omitempty"`
	AdBlock        bool   `json:"adBlock"`
	BlockedQueries uint64 `json:"blockedQueries"`
	TotalQueries   uint64 `json:"totalQueries"`
	ListenAddr     string `json:"listenAddr,omitempty"`
	Error          string `json:"error,omitempty"`
}

// SecurityConfig 是自研虚拟路由 v2 的零信任安全加固开关。
type SecurityConfig struct {
	HostShield       bool `json:"hostShield"`       // 阻断热点设备访问本机 SMB/RDP/NetBIOS/WinRM 等高危管理端口
	GuestIsolation   bool `json:"guestIsolation"`   // 访客隔离：阻断热点设备访问本机非必需服务端口
	EncryptedDNS     bool `json:"encryptedDns"`     // 上游 DNS-over-TLS (TLS 1.3) 加密防劫持
	RebindingDefense bool `json:"rebindingDefense"` // 拦截公网域名解析私网/回环 IP 的 DNS Rebinding 攻击
}

// RouterTelemetry 描述自研虚拟路由 v2 的实时稳定性、低延迟与安全遥测指标。
type RouterTelemetry struct {
	Version          string         `json:"version"` // "v2"
	Health           string         `json:"health"`  // healthy / healing / degraded / idle
	UptimeSecs       int64          `json:"uptimeSecs"`
	HealCount        int            `json:"healCount"`
	LastHealNote     string         `json:"lastHealNote,omitempty"`
	MTU              int            `json:"mtu"`
	DNSCacheHits     uint64         `json:"dnsCacheHits"`
	DNSAvgLatencyMs  float64        `json:"dnsAvgLatencyMs"`
	DNSDoTActive     bool           `json:"dnsDoTActive"`
	RebindingBlocked uint64         `json:"rebindingBlocked"`
	Security         SecurityConfig `json:"security"`
}

// Status 是热点及相关共享模块的完整状态快照。
type Status struct {
	Supported      bool                `json:"supported"`
	Running        bool                `json:"running"`
	SSID           string              `json:"ssid"`
	Passphrase     string              `json:"passphrase"`
	Band           string              `json:"band"`
	SupportedBands []string            `json:"supportedBands"`
	Clients        int                 `json:"clients"`
	MaxClients     int                 `json:"maxClients"`
	ClientList     []Client            `json:"clientList"`
	SourceID       string              `json:"sourceId"`
	SourceName     string              `json:"sourceName"`
	Profiles       []ShareProfile      `json:"profiles"`
	Traffic        TrafficStats        `json:"traffic"`
	GatewayIP      string              `json:"gatewayIp"`
	Subnet         string              `json:"subnet,omitempty"`
	Engine         string              `json:"engine,omitempty"`  // "self"（自研虚拟路由） / "system"（系统热点）
	NATMode        string              `json:"natMode,omitempty"` // "winnat" / "system" / "none"
	IsAdmin        bool                `json:"isAdmin"`
	Wired          WiredRouterStatus   `json:"wired"`
	WiredAdapters  []WiredAdapter      `json:"wiredAdapters"`
	ProxyBridge    ProxyBridgeStatus   `json:"proxyBridge"`
	DNS            DNSProtectionStatus `json:"dns"`
	Router         RouterTelemetry     `json:"router"`
	Error          string              `json:"error"`
}

// Config 的 SSID 与 Password 同时为空时，沿用系统里已保存的热点名称与密码。
// Band 与 SourceID 可独立指定。
type Config struct {
	SSID     string
	Password string
	Band     string
	SourceID string
}

// ProxyBridgeConfig 是局域网代理桥接的配置。
type ProxyBridgeConfig struct {
	Enabled  bool
	Port     int
	Upstream string // 留空则自动探测本机代理（Clash 等）
}

// DNSProtectionConfig 是自定义 DNS 与广告拦截的配置。
type DNSProtectionConfig struct {
	Enabled   bool
	Preset    string
	CustomDNS string
	AdBlock   bool
}

var (
	ErrUnsupported   = errors.New("当前平台不支持分享 WiFi")
	ErrAdminRequired = errors.New("此功能需要管理员权限，请点击「以管理员身份重启」后再试")
)

func (c Config) Validate() error {
	if c.Band != "" && c.Band != BandAuto && c.Band != Band24 && c.Band != Band5 && c.Band != Band6 {
		return fmt.Errorf("不支持的无线频段: %s", c.Band)
	}
	if c.SSID == "" && c.Password == "" {
		return nil
	}
	if n := len(c.SSID); n < 1 || n > 32 {
		return fmt.Errorf("网络名称需为 1 至 32 字节，当前 %d 字节", n)
	}
	if n := utf8.RuneCountInString(c.Password); n < 8 || n > 63 {
		return fmt.Errorf("密码需为 8 至 63 个字符，当前 %d 个", n)
	}
	return nil
}

// ResolveDNSPreset 把预设名称解析为上游 IPv4 DNS 地址列表（逗号分隔或切片）。
func ResolveDNSPreset(preset, custom string) ([]string, error) {
	switch strings.TrimSpace(strings.ToLower(preset)) {
	case "", DNSPresetSystem:
		return nil, nil
	case DNSPresetCloudflare:
		return []string{"1.1.1.1", "1.0.0.1"}, nil
	case DNSPresetCloudflareFamily:
		return []string{"1.1.1.3", "1.0.0.3"}, nil
	case DNSPresetGoogle:
		return []string{"8.8.8.8", "8.8.4.4"}, nil
	case DNSPresetAliDNS:
		return []string{"223.5.5.5", "223.6.6.6"}, nil
	case DNSPresetQuad9:
		return []string{"9.9.9.9", "149.112.112.112"}, nil
	case DNSPresetCustom:
		parts := strings.FieldsFunc(custom, func(r rune) bool {
			return r == ',' || r == ';' || r == ' ' || r == '\t'
		})
		if len(parts) == 0 {
			return nil, errors.New("自定义 DNS 不能为空")
		}
		var out []string
		for _, p := range parts {
			ip := net.ParseIP(strings.TrimSpace(p))
			if ip == nil || ip.To4() == nil {
				return nil, fmt.Errorf("无效的 IPv4 DNS 地址: %s", p)
			}
			out = append(out, ip.To4().String())
		}
		return out, nil
	default:
		return nil, fmt.Errorf("未知的 DNS 预设: %s", preset)
	}
}

var (
	randomSSIDPrefixes = []string{
		"AirLink", "NovaNet", "FastWiFi", "MeshNet", "CloudAP", "HomeNet", "DirectAP", "SparkNet",
	}
	ssidAlphaNum     = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	passUpperCharset = "ABCDEFGHJKLMNPQRSTUVWXYZ"
	passLowerCharset = "abcdefghijkmnpqrstuvwxyz"
	passDigitCharset = "23456789"
	passSymCharset   = "!@#$%^&*-_=+?~"
	passAllCharset   = passUpperCharset + passLowerCharset + passDigitCharset + passSymCharset
)

func cryptoRandInt(n int) int {
	if n <= 1 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

// GenerateRandomSSID 使用密码学安全随机数生成随机热点账号（SSID），避免暴露本机主机名。
func GenerateRandomSSID() string {
	prefix := randomSSIDPrefixes[cryptoRandInt(len(randomSSIDPrefixes))]
	var suffix [6]byte
	for i := range suffix {
		suffix[i] = ssidAlphaNum[cryptoRandInt(len(ssidAlphaNum))]
	}
	return prefix + "-" + string(suffix[:])
}

// GenerateStrongPassword 使用 crypto/rand 生成防暴力破解 WPA2-PSK 随机强密码：
// 默认 20 位（约 122 bit 熵），强制包含大写、小写、数字与安全特殊符号并做 Fisher-Yates 随机洗牌。
func GenerateStrongPassword(length int) string {
	if length < 16 {
		length = 20
	}
	if length > 63 {
		length = 63
	}
	buf := make([]byte, length)
	// 强制覆盖四大字符集，抵御 WPA2 字典与规则组合破解。
	buf[0] = passUpperCharset[cryptoRandInt(len(passUpperCharset))]
	buf[1] = passLowerCharset[cryptoRandInt(len(passLowerCharset))]
	buf[2] = passDigitCharset[cryptoRandInt(len(passDigitCharset))]
	buf[3] = passSymCharset[cryptoRandInt(len(passSymCharset))]
	for i := 4; i < length; i++ {
		buf[i] = passAllCharset[cryptoRandInt(len(passAllCharset))]
	}
	for i := length - 1; i > 0; i-- {
		j := cryptoRandInt(i + 1)
		buf[i], buf[j] = buf[j], buf[i]
	}
	return string(buf)
}
