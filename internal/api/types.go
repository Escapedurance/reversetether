// Package api 定义桌面界面与后端之间的数据契约。
//
// 前端通过 HTTP + SSE 访问这些结构，字段名保持稳定，
// 避免前后端各改一半导致界面静默失效。
package api

import "time"

// Mode 是共享模式（仅保留 App 模式）。
type Mode string

const (
	// ModeAPK 是 App 全隧道模式：手机端运行 VpnService App 建立 tun，免 root、飞行模式可用。
	ModeAPK Mode = "apk"
)

// RouteMode 控制手机流量的分流策略。
type RouteMode string

const (
	// RouteSmart 智能分流（默认）：国内白名单直连、其余走上游代理。
	RouteSmart RouteMode = "smart"
	// RouteProxy 全局代理：所有流量（含国内游戏/应用）统一走上游代理，用于绕过公司/校园网封锁。
	RouteProxy RouteMode = "proxy"
	// RouteDirect 纯直连：不接本机代理，所有流量经电脑网卡直连。
	RouteDirect RouteMode = "direct"
)

type ModeInfo struct {
	ID          Mode   `json:"id"`
	Name        string `json:"name"`
	Summary     string `json:"summary"`
	Available   bool   `json:"available"`
	Unavailable string `json:"unavailable"`
}

type DeviceInfo struct {
	Serial  string `json:"serial"`
	State   string `json:"state"`
	Model   string `json:"model"`
	Android string `json:"android"`
	ABI     string `json:"abi"`
	Ready   bool   `json:"ready"`
	Running bool   `json:"running,omitempty"`
	Port    int    `json:"port,omitempty"`
}

// Stats 是流量与会话统计。
type Stats struct {
	Active    int64 `json:"active"`
	Total     int64 `json:"total"`
	BytesUp   int64 `json:"bytesUp"`
	BytesDown int64 `json:"bytesDown"`
	Failures  int64 `json:"failures"`
	UpSpeed   int64 `json:"upSpeed"`
	DownSpeed int64 `json:"downSpeed"`
	TCPConns  int64 `json:"tcpConns"`
	TCPActive int64 `json:"tcpActive"`
	UDPActive int64 `json:"udpActive"`
}

// Config 是用户可调的运行参数。
type Config struct {
	Mode          Mode      `json:"mode"`
	Port          int       `json:"port"`
	DNS           string    `json:"dns"`
	WaitSec       int       `json:"waitSec"`
	Serial        string    `json:"serial"`
	RouteMode     RouteMode `json:"routeMode,omitempty"`
	ProxyAddr     string    `json:"proxyAddr,omitempty"`
	UDPDirect     bool      `json:"udpDirect,omitempty"`
	AllowQUIC     bool      `json:"allowQUIC,omitempty"`
	EnableIPv6    bool      `json:"enableIPv6,omitempty"`
	BypassApps    string    `json:"bypassApps,omitempty"`
	DirectDomains string    `json:"directDomains,omitempty"`
	ProxyDomains  string    `json:"proxyDomains,omitempty"`
	AutoConnect   bool      `json:"autoConnect,omitempty"`
	Trace         bool      `json:"trace,omitempty"`
}

// RelayStatus 反映当前运行中继的实际出口与分流状态。
type RelayStatus struct {
	RouteMode  RouteMode `json:"routeMode"`
	Upstream   string    `json:"upstream"`
	UDPMode    string    `json:"udpMode"`
	DoTEnabled bool      `json:"dotEnabled"`
	DoTAddr    string    `json:"dotAddr,omitempty"`
	AllowQUIC  bool      `json:"allowQUIC"`
	EnableIPv6 bool      `json:"enableIPv6,omitempty"`
	Trace      bool      `json:"trace"`
}

// DiagnoseItem 是单一项链路体检的结果。
type DiagnoseItem struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"` // ok | warn | error
	LatencyMs int64  `json:"latencyMs,omitempty"`
	Detail    string `json:"detail"`
}

// DiagnoseReport 是一键网络链路诊断的完整报告。
type DiagnoseReport struct {
	CheckedAt time.Time      `json:"checkedAt"`
	Upstream  string         `json:"upstream,omitempty"`
	Items     []DiagnoseItem `json:"items"`
}

// RulesStatus 描述当前中继生效的中国大陆分流规则库状态（内置或外部在线更新）。
type RulesStatus struct {
	UsingExternal bool      `json:"usingExternal"`
	DomainCount   int       `json:"domainCount"`
	CIDRCount     int       `json:"cidrCount"`
	UpdatedAt     time.Time `json:"updatedAt,omitempty"`
	Source        string    `json:"source"`
}

// State 是界面渲染所需的全部状态。
type State struct {
	Running     bool         `json:"running"`
	ActiveCount int          `json:"activeCount,omitempty"`
	Mode        Mode         `json:"mode"`
	Available   []ModeInfo   `json:"available"`
	Device      *DeviceInfo  `json:"device"`
	Devices     []DeviceInfo `json:"devices"`
	Config      Config       `json:"config"`
	Stats       Stats        `json:"stats"`
	UptimeSecs  int64        `json:"uptimeSecs"`
	LastError   string       `json:"lastError"`
	Version     string       `json:"version"`
	ServerTime  time.Time    `json:"serverTime"`

	// AutoStart 表示当前用户的开机自启项是否已启用。
	AutoStart bool `json:"autoStart"`
	// AutoStartCmd 是注册表里记录的命令行。用户移动过 exe 之后它会指向旧路径，
	// 界面据此提示「重新勾选一次以更新路径」，而不是继续显示「已启用」骗人。
	AutoStartCmd string `json:"autoStartCmd,omitempty"`
	// AutoStartStale 表示已启用，但指向的不是当前这份 exe。
	AutoStartStale bool `json:"autoStartStale,omitempty"`

	// ADBError 描述最近一次设备枚举失败的原因。
	ADBError string `json:"adbError,omitempty"`

	// ADBRestarting 表示程序正在自动重启 adb 服务端以自愈。
	ADBRestarting bool `json:"adbRestarting,omitempty"`

	LinkStatus LinkStatus `json:"linkStatus"`

	RelayStatus *RelayStatus `json:"relayStatus,omitempty"`

	Attachments AttachmentsState `json:"attachments"`
}

type AttachmentStatus string

const (
	AttachmentLatest       AttachmentStatus = "latest"
	AttachmentOutdated     AttachmentStatus = "outdated"
	AttachmentNotInstalled AttachmentStatus = "not_installed"
	AttachmentLocalMissing AttachmentStatus = "local_missing"
	AttachmentNoDevice     AttachmentStatus = "no_device"
	AttachmentUnknown      AttachmentStatus = "unknown"
)

type AttachmentInfo struct {
	ID            string           `json:"id"`
	Name          string           `json:"name"`
	Status        AttachmentStatus `json:"status"`
	UpToDate      bool             `json:"upToDate"`
	CanUpdate     bool             `json:"canUpdate"`
	LocalFile     string           `json:"localFile,omitempty"`
	LocalHash     string           `json:"localHash,omitempty"`
	RemoteHash    string           `json:"remoteHash,omitempty"`
	RemoteVersion string           `json:"remoteVersion,omitempty"`
	Message       string           `json:"message"`
}

type AttachmentsState struct {
	Serial    string           `json:"serial,omitempty"`
	CheckedAt time.Time        `json:"checkedAt,omitempty"`
	AllLatest bool             `json:"allLatest"`
	Items     []AttachmentInfo `json:"items"`
}

type CheckAttachmentsRequest struct {
	Serial string `json:"serial"`
}

type UpdateAttachmentRequest struct {
	Serial string `json:"serial"`
	Target string `json:"target"`
}

// LinkStatus 描述链路健康状况。
type LinkStatus struct {
	// OK 表示链路完好，手机的流量能到达电脑。
	OK bool `json:"ok"`
	// Message 是给用户看的一句话说明。
	Message string `json:"message"`
	// ReverseAlive 表示 adb 端口反转是否仍然存在。
	ReverseAlive bool `json:"reverseAlive"`
	// DeviceOnline 表示设备当前是否在线。
	DeviceOnline bool `json:"deviceOnline"`
	// CheckedAt 是最近一次检查时间。
	CheckedAt time.Time `json:"checkedAt"`
}

// LogEntry 是一条日志。
type LogEntry struct {
	Time    time.Time `json:"time"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
}

// StartRequest 是启动请求体。
type StartRequest struct {
	Mode          Mode      `json:"mode"`
	Port          int       `json:"port"`
	DNS           string    `json:"dns"`
	WaitSec       int       `json:"waitSec"`
	Serial        string    `json:"serial"`
	RouteMode     RouteMode `json:"routeMode,omitempty"`
	ProxyAddr     string    `json:"proxyAddr,omitempty"`
	UDPDirect     bool      `json:"udpDirect,omitempty"`
	AllowQUIC     bool      `json:"allowQUIC,omitempty"`
	EnableIPv6    bool      `json:"enableIPv6,omitempty"`
	BypassApps    string    `json:"bypassApps,omitempty"`
	DirectDomains string    `json:"directDomains,omitempty"`
	ProxyDomains  string    `json:"proxyDomains,omitempty"`
	AutoConnect   bool      `json:"autoConnect,omitempty"`
	Trace         bool      `json:"trace,omitempty"`
}

// StopRequest 是停止请求体。Serial 为空时停止全部会话，非空时仅停止指定设备。
type StopRequest struct {
	Mode   Mode   `json:"mode"`
	Serial string `json:"serial,omitempty"`
}

// AutoStartRequest 是开机自启开关的请求体。
type AutoStartRequest struct {
	Enabled bool `json:"enabled"`
}

// ConfigRequest 是配置写入请求体。
type ConfigRequest struct {
	Mode          Mode      `json:"mode"`
	Port          int       `json:"port"`
	DNS           string    `json:"dns"`
	WaitSec       int       `json:"waitSec"`
	Serial        string    `json:"serial"`
	RouteMode     RouteMode `json:"routeMode,omitempty"`
	ProxyAddr     string    `json:"proxyAddr,omitempty"`
	UDPDirect     bool      `json:"udpDirect,omitempty"`
	AllowQUIC     bool      `json:"allowQUIC,omitempty"`
	EnableIPv6    bool      `json:"enableIPv6,omitempty"`
	BypassApps    string    `json:"bypassApps,omitempty"`
	DirectDomains string    `json:"directDomains,omitempty"`
	ProxyDomains  string    `json:"proxyDomains,omitempty"`
	AutoConnect   bool      `json:"autoConnect,omitempty"`
	Trace         bool      `json:"trace,omitempty"`
}

// HotspotStartRequest 的名称与密码同时为空时，沿用系统已保存的热点设置；
// Band 与 SourceID 可独立指定。
type HotspotStartRequest struct {
	SSID     string `json:"ssid"`
	Password string `json:"password"`
	Band     string `json:"band,omitempty"`
	SourceID string `json:"sourceId,omitempty"`
}

// HotspotClientBlockRequest 控制单个热点客户端是否允许上网。
type HotspotClientBlockRequest struct {
	MAC     string `json:"mac"`
	IP      string `json:"ip"`
	Blocked bool   `json:"blocked"`
}

// HotspotWiredStartRequest 开启有线网口共享（Wired Router / ICS）。
type HotspotWiredStartRequest struct {
	PublicGUID  string `json:"publicGuid"`
	PrivateGUID string `json:"privateGuid"`
}

// HotspotProxyRequest 开启或关闭热点局域网代理桥接。
type HotspotProxyRequest struct {
	Enabled  bool   `json:"enabled"`
	Port     int    `json:"port,omitempty"`
	Upstream string `json:"upstream,omitempty"`
}

// HotspotDNSRequest 配置热点自定义 DNS 预设与全网广告拦截。
type HotspotDNSRequest struct {
	Enabled   bool   `json:"enabled"`
	Preset    string `json:"preset"`
	CustomDNS string `json:"customDns,omitempty"`
	AdBlock   bool   `json:"adBlock"`
}

// HotspotSecurityRequest 配置自研路由 v2 的安全加固项（主机防护、访客隔离、DoT 加密与防 DNS 重绑定）。
type HotspotSecurityRequest struct {
	HostShield       bool `json:"hostShield"`
	GuestIsolation   bool `json:"guestIsolation"`
	EncryptedDNS     bool `json:"encryptedDns"`
	RebindingDefense bool `json:"rebindingDefense"`
}

// Response 是通用响应包装。
type Response struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}
