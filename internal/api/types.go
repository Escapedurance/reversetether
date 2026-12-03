// Package api 定义桌面界面与后端之间的数据契约。
//
// 前端通过 HTTP + SSE 访问这些结构，字段名保持稳定，
// 避免前后端各改一半导致界面静默失效。
package api

import "time"

// Mode 是共享模式。
type Mode string

const (
	// ModeProxy 是免 root 模式：手机不装任何东西，系统代理指向电脑上的代理。
	ModeProxy Mode = "proxy"
	// ModeTunnel 是 root 全隧道模式：设备端跑独立 ELF，IP 层全量转发。
	ModeTunnel Mode = "tunnel"
)

// ModeInfo 描述一种模式的可用性与说明。
type ModeInfo struct {
	ID          Mode   `json:"id"`
	Name        string `json:"name"`
	Summary     string `json:"summary"`
	Available   bool   `json:"available"`
	Unavailable string `json:"unavailable"`
	NeedsRoot   bool   `json:"needsRoot"`
}

// DeviceInfo 描述一台手机。
type DeviceInfo struct {
	Serial  string `json:"serial"`
	State   string `json:"state"`
	Model   string `json:"model"`
	Android string `json:"android"`
	ABI     string `json:"abi"`
	Rooted  bool   `json:"rooted"`
	Ready   bool   `json:"ready"`
}

// Stats 是流量与会话统计。
type Stats struct {
	Active     int64 `json:"active"`
	Total      int64 `json:"total"`
	BytesUp    int64 `json:"bytesUp"`
	BytesDown  int64 `json:"bytesDown"`
	Failures   int64 `json:"failures"`
	UpSpeed    int64 `json:"upSpeed"`
	DownSpeed  int64 `json:"downSpeed"`
	TCPConns   int64 `json:"tcpConns"`
	SOCKSConns int64 `json:"socksConns"`
	TCPActive  int64 `json:"tcpActive"`
	UDPActive  int64 `json:"udpActive"`
}

// Config 是用户可调的运行参数。
type Config struct {
	Mode    Mode   `json:"mode"`
	Port    int    `json:"port"`
	Proxy   int    `json:"proxyPort"`
	DNS     string `json:"dns"`
	WaitSec int    `json:"waitSec"`
	Serial  string `json:"serial"`
}

// State 是界面渲染所需的全部状态。
type State struct {
	Running    bool         `json:"running"`
	Mode       Mode         `json:"mode"`
	Available  []ModeInfo   `json:"available"`
	Device     *DeviceInfo  `json:"device"`
	Devices    []DeviceInfo `json:"devices"`
	Config     Config       `json:"config"`
	Stats      Stats        `json:"stats"`
	UptimeSecs int64        `json:"uptimeSecs"`
	ProxyAddr  string       `json:"proxyAddr"`
	SOCKSAddr  string       `json:"socksAddr"`
	PhoneProxy string       `json:"phoneProxy"`
	Rooted     bool         `json:"rooted"`
	LastError  string       `json:"lastError"`
	Version    string       `json:"version"`
	ServerTime time.Time    `json:"serverTime"`

	// AutoStart 表示当前用户的开机自启项是否已启用。
	AutoStart bool `json:"autoStart"`
	// AutoStartCmd 是注册表里记录的命令行。用户移动过 exe 之后它会指向旧路径，
	// 界面据此提示「重新勾选一次以更新路径」，而不是继续显示「已启用」骗人。
	AutoStartCmd string `json:"autoStartCmd,omitempty"`
	// AutoStartStale 表示已启用，但指向的不是当前这份 exe。
	AutoStartStale bool `json:"autoStartStale,omitempty"`

	// ADBError 描述最近一次设备枚举失败的原因。
	//
	// 它和「没插手机」是两回事：枚举失败时设备列表可能是空的，
	// 但那是「没问到」而不是「没有」。界面若一律显示「未检测到设备」，
	// 用户会去插拔数据线——而问题其实在电脑上（adb 服务端卡死、adb 找不到）。
	// 为空表示最近一次枚举正常。
	ADBError string `json:"adbError,omitempty"`

	// ADBRestarting 表示程序正在自动重启 adb 服务端以自愈。
	ADBRestarting bool `json:"adbRestarting,omitempty"`

	// LinkStatus 描述手机到电脑这条链路的实时健康状况。
	LinkStatus LinkStatus `json:"linkStatus"`
}

// LinkStatus 描述链路健康状况。
//
// 手机端的系统代理一旦指向一个失效的端口，手机会直接断网且毫无提示，
// 所以界面必须把这条链路的真实状态显式展示出来。
type LinkStatus struct {
	// OK 表示链路完好，手机的流量能到达电脑。
	OK bool `json:"ok"`
	// Message 是给用户看的一句话说明。
	Message string `json:"message"`
	// ReverseAlive 表示 adb 端口反转是否仍然存在。
	ReverseAlive bool `json:"reverseAlive"`
	// DeviceOnline 表示设备当前是否在线。
	DeviceOnline bool `json:"deviceOnline"`
	// ProxyMatches 表示手机上的系统代理是否仍指向我们设置的端口。
	ProxyMatches bool `json:"proxyMatches"`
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
	Mode    Mode   `json:"mode"`
	Port    int    `json:"port"`
	Proxy   int    `json:"proxyPort"`
	DNS     string `json:"dns"`
	WaitSec int    `json:"waitSec"`
	Serial  string `json:"serial"`
}

// StopRequest 是停止请求体。
type StopRequest struct {
	Mode Mode `json:"mode"`
}

// AutoStartRequest 是开机自启开关的请求体。
type AutoStartRequest struct {
	Enabled bool `json:"enabled"`
}

// ConfigRequest 是配置写入请求体。
type ConfigRequest struct {
	Mode    Mode   `json:"mode"`
	Port    int    `json:"port"`
	Proxy   int    `json:"proxyPort"`
	DNS     string `json:"dns"`
	WaitSec int    `json:"waitSec"`
	Serial  string `json:"serial"`
}

// Response 是通用响应包装。
type Response struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}
