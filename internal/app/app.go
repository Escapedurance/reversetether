// Package app 是桌面应用的编排层：把设备检测、两种共享模式、
// 运行状态与统计组织成界面可以直接消费的结构。
//
// 两种模式的差别只在"手机端怎么接入电脑"这一点上：
//
//   - proxy 模式：手机端什么都不装。电脑起 HTTP/SOCKS5 代理，
//     用 adb reverse 把端口转给手机，再把手机系统全局代理指向它。
//   - tunnel 模式：手机需已 root。设备端跑独立 ELF 建立 tun，
//     IP 层全量转发到电脑中继。
package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Escapedurance/reversetether/internal/adb"
	"github.com/Escapedurance/reversetether/internal/api"
	"github.com/Escapedurance/reversetether/internal/logs"
	"github.com/Escapedurance/reversetether/internal/netdns"
	"github.com/Escapedurance/reversetether/internal/proxy"
	"github.com/Escapedurance/reversetether/internal/relay"
)

const (
	// Version 是应用版本号。
	Version = "2.0.0"

	// DefaultTunnelPort 是隧道端口。
	DefaultTunnelPort = 31416
	// DefaultProxyPort 是 HTTP 代理端口。
	DefaultProxyPort = 31418
	// DefaultWaitSec 是等待设备接入的默认秒数。
	DefaultWaitSec = 30

	// tunIPv4 是手机侧虚拟网卡的 IPv4 地址。
	tunIPv4 = "10.66.0.1"
	// tunIPv6 是手机侧虚拟网卡的 IPv6 地址。
	tunIPv6 = "fd66::1"

	// deviceAgentName 是设备端独立程序在设备上的文件名。
	deviceAgentName = "rvtdev"
	// deviceAgentLog 是设备端程序在设备上的日志文件路径。
	deviceAgentLog = "/data/local/tmp/rvtdev.log"

	// apkPackage 是手机端 App 的包名。
	//
	// 它用 VpnService 建 tun，实现不依赖 root 的全量接管：
	// 所有 App、所有协议（含 UDP/QUIC）都走电脑，手机飞行模式也能上网。
	apkPackage = "com.rvt.tether"

	// cleanDoTAddr/cleanDoTName 是境外域名的加密 DNS 出口。
	//
	// 本地 DNS 对境外域名普遍返回污染或屏蔽结果（有的直接把 instagram
	// 指到 127.0.0.1）。中继通过上游代理连到 DoT 服务器，再把干净结果
	// 交回手机；AAAA 由中继过滤，避免应用卡在没有 IPv6 出路的 tun 上。
	cleanDoTAddr = "8.8.8.8:853"
	cleanDoTName = "dns.google"
)

// 残留代理清理里的两处重试间隔。
//
// 提成变量只为让测试把窗口压到 0：真实间隔下「没有设备」和「读不到代理」
// 两条分支要各等 5 秒和 1.5 秒，一个用例就吃掉大半秒。
var (
	cleanupSelectRetry    = 500 * time.Millisecond
	cleanupProxyReadRetry = 300 * time.Millisecond
)

// startAPK 的几处等待节奏。
//
// 同样只为可测：真实取值下「App 没起来」要轮询 15 × 400ms，
// 加上关旧实例的 600ms，一条用例就 6 秒起步。
var (
	apkRelayReady = 300 * time.Millisecond // 等中继开始监听，再拉起 App
	apkPollEvery  = 400 * time.Millisecond // 进程存活轮询间隔
	apkPollTries  = 15                     // 轮询次数（首次授权要等用户点确定）
	apkStopGap    = 600 * time.Millisecond // force-stop 后等旧实例退干净
)

// Manager 管理共享会话的生命周期。
type Manager struct {
	hub *logs.Hub

	mu       sync.Mutex
	cfg      api.Config
	running  bool
	starting bool
	lastErr  string
	started  time.Time
	session  session
	devices  []adb.Device
	selected string

	// detailTries 记录每台设备读取详细信息的失败次数，
	// 避免读不到就无限重试（每次重试都要跑 adb shell）。
	detailTries map[string]int

	// apkInstalled / apkChecked 缓存手机端 App 的安装状态（键为设备序列号）。
	// 每次刷新都跑 pm list packages 太浪费，一台设备只查一次，插拔后重查。
	apkInstalled map[string]bool
	apkChecked   map[string]bool

	// 速率采样用的上一次累计值。
	lastBytesUp   int64
	lastBytesDown int64
	lastSample    time.Time
	lastUpSpeed   int64
	lastDownSpeed int64

	// adbWarnAt 是上一次因「找不到 adb / adb 调用失败」写日志的时间，
	// 用于节流：刷新是每 8 秒一次，不节流会把日志面板刷满。
	adbWarnAt time.Time

	// openDevice 建立设备连接。生产环境是 openRealDevice，
	// 测试里替换成假实现，从而在不插手机的情况下跑通启停流程。
	openDevice deviceOpener

	// ensureADBServer 拉起 adb 服务端。启动时它和残留代理清理是并行的，
	// 服务端没就绪时第一条 adb 命令会拿到 "error: closed"。
	// 单独抽出来是为了让清理逻辑能在没有任何 adb 的测试里跑。
	ensureADBServer func() error

	// restartADB 强制重启 adb 服务端，用于从「服务端卡住、永远列不出设备」
	// 的状态里自愈。抽成字段是为了让自愈逻辑能在测试里被驱动。
	restartADB func() error

	// adb 自愈的状态：连续多少轮一台设备都没看到、连续多少轮 adb 无响应、
	// 上一次重启的时间。由 m.mu 保护。
	emptyPolls     int
	brokenPolls    int
	lastADBRestart time.Time

	// adbErr 记录最近一次设备枚举失败的原因，供界面区分
	// 「adb 出问题了」和「用户没插手机」。空串表示最近一次枚举正常。
	adbErr string

	// adbRestarting 表示正在自动重启 adb 服务端（界面据此提示「正在自愈」）。
	adbRestarting bool

	// portListening 探测本机端口是否有人监听，用于识别「另一个实例还活着」。
	portListening func(addr string) bool
}

// ensureServer 拉起 adb 服务端；未注入时退回真实实现。
func (m *Manager) ensureServer() error {
	if m.ensureADBServer == nil {
		return adb.EnsureServer()
	}
	return m.ensureADBServer()
}

// portAlive 判断本机端口是否在监听；未注入时退回真实探测。
func (m *Manager) portAlive(addr string) bool {
	if m.portListening == nil {
		return probeTCP(addr)
	}
	return m.portListening(addr)
}

// device 按序列号建立设备连接；openDevice 未注入时退回真实 adb。
//
// 单独包一层是为了让零值 Manager 也能工作：测试里偶尔会直接构造
// Manager{} 而不是走 New()。
func (m *Manager) device(serial string) (device, error) {
	if m.openDevice == nil {
		return openRealDevice(serial)
	}
	return m.openDevice(serial)
}

// session 是一次正在运行的共享会话。
type session interface {
	// Stop 停止会话并释放资源。
	Stop() error
	// Stats 返回当前统计。
	Stats() api.Stats
	// Uptime 返回已运行秒数。
	Uptime() int64
	// ProxyAddr 返回 HTTP 代理地址（无则空串）。
	ProxyAddr() string
	// SOCKSAddr 返回 SOCKS5 代理地址（无则空串）。
	SOCKSAddr() string
	// PhoneProxy 返回手机上设置的代理（无则空串）。
	PhoneProxy() string
	// LinkStatus 返回手机到电脑这条链路的健康状况。
	LinkStatus() api.LinkStatus
}

// New 创建一个管理器。
func New() *Manager {
	m := &Manager{
		hub:             logs.New(),
		openDevice:      openRealDevice,
		ensureADBServer: adb.EnsureServer,
		restartADB:      adb.RestartServer,
		portListening:   probeTCP,
		apkInstalled:    map[string]bool{},
		apkChecked:      map[string]bool{},
		cfg: api.Config{
			Mode:    api.ModeProxy,
			Port:    DefaultTunnelPort,
			Proxy:   DefaultProxyPort,
			DNS:     "",
			WaitSec: DefaultWaitSec,
		},
	}
	return m
}

// Hub 返回日志总线。
func (m *Manager) Hub() *logs.Hub { return m.hub }

// Config 返回当前配置。
func (m *Manager) Config() api.Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// SetConfig 更新配置。
func (m *Manager) SetConfig(cfg api.Config) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cfg = cfg
}

// SetSerial 记住用户选择的设备序列号。
func (m *Manager) SetSerial(serial string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.selected = serial
}

// Serial 返回用户选择的设备序列号。
func (m *Manager) Serial() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.selected
}

// RefreshDevices 重新枚举设备列表。
//
// 机型、系统版本、ABI、root 状态这些字段变化极慢，
// 而每查一次都要起 adb 进程——USB 通道不稳定时高频查询会把它压垮。
// 因此只在设备状态发生变化时才重新读取详细信息。
func (m *Manager) RefreshDevices() []adb.Device {
	list, _ := m.refreshDevices()
	return list
}

// refreshDevices 重新枚举设备列表，并返回「枚举本身有没有出错」。
//
// 错误非空意味着 adb 没给出可信答案（服务端卡死、命令超时、adb 不存在）；
// 此时列表可能为空，但那是「没问到」而不是「没有设备」，两者的处理完全不同。
func (m *Manager) refreshDevices() ([]adb.Device, error) {
	client, err := m.device(m.Serial())
	if err != nil {
		// 以前这里是静默返回缓存，界面上只表现为「未检测到设备」，
		// 用户完全看不出真正原因是找不到 adb —— 日志里必须留下依据。
		m.warnADB("设备检测失败: %v", err)
		m.setADBError(fmt.Sprintf("找不到可用的 adb：%v", err))
		return m.Devices(), err
	}
	list, listErr := client.Devices()
	if listErr != nil {
		// adb 服务端卡死时，命令会超时而不是返回空列表。
		// 这时界面该说的是「adb 服务端无响应」，而不是「未检测到设备」——
		// 用户据此去插拔数据线是白费力气。
		m.warnADB("adb 服务端无响应: %v", listErr)
		m.setADBError(fmt.Sprintf("adb 服务端无响应：%v", listErr))
		return m.Devices(), listErr
	}
	m.setADBError("")
	if list == nil {
		list = []adb.Device{}
	}

	// 找出状态或序列号集合是否发生变化。
	changed := m.deviceListChanged(list)

	// 设备列表一变，很可能换机或重插过，App 安装状态要重新查。
	if changed {
		m.mu.Lock()
		m.apkChecked = map[string]bool{}
		m.mu.Unlock()
	}

	// 读设备详情要跑 adb shell（还带一次 su 探测），代价很高。
	// 设备属性是静态的，只在「新设备出现」或「前几次没读成功」时才查，
	// 最多重试 3 次。周期性重查会把脆弱的 ADB 通道压垮——实测小米 15 上
	// 十几秒就会整条 USB 通道失效，表现为「设备突然消失」。
	m.mu.Lock()
	if m.detailTries == nil {
		m.detailTries = map[string]int{}
	}
	m.mu.Unlock()

	for i := range list {
		if !list[i].Ready() {
			continue
		}

		// 顺便把「手机端 App 装没装」查清楚，全隧道模式的可用性依赖它。
		m.ensureAPKChecked(list[i].Serial)

		m.mu.Lock()
		tries := m.detailTries[list[i].Serial]
		cached, cachedOK := m.cachedDetailLocked(list[i].Serial)
		m.mu.Unlock()

		complete := list[i].Model != "" && list[i].Android != "" && list[i].ABI != ""
		if complete {
			continue
		}

		// 已经读到过完整详情、且这次列表没变化时，直接沿用上次的值。
		//
		// adb devices -l 只带回 model，Android 版本、ABI、root 状态都不会带，
		// 所以「新枚举出来的设备」看上去永远是信息不全的；只看 complete 的话，
		// 每 8 秒一轮的刷新都会重跑一次 Snapshot（getprop 加一次 su 探测），
		// 正是注释里说的「把脆弱的 ADB 通道压垮」。
		//
		// 注意不能只是跳过——跳过后返回给界面的仍是没详情的那份列表，
		// 界面上的系统版本和 ABI 会一会有一会没有。必须把缓存值补回去。
		if !changed {
			if cachedOK {
				list[i].Model = cached.Model
				list[i].Android = cached.Android
				list[i].ABI = cached.ABI
				list[i].Rooted = cached.Rooted
				continue
			}
			if tries >= 3 {
				continue
			}
		}

		// 必须用设备自己的序列号建 client。
		// 复用外层那个 client 时它的 serial 可能还是空（首轮刷新尚未选中设备），
		// adb 命令不带 -s 在有多个 transport 时会直接失败，属性就永远是空值。
		dc, derr := m.device(list[i].Serial)
		if derr != nil {
			continue
		}
		info := dc.Snapshot()
		if info.Android == "" || info.ABI == "" {
			m.hub.Warn("读取设备属性失败（serial=%s）：%s", list[i].Serial, info.Err)
		}
		if info.Model != "" {
			list[i].Model = info.Model
		}
		if info.Android != "" {
			list[i].Android = info.Android
		}
		if info.ABI != "" {
			list[i].ABI = info.ABI
		}
		list[i].Rooted = info.Rooted

		m.mu.Lock()
		if list[i].Model != "" && list[i].Android != "" && list[i].ABI != "" {
			delete(m.detailTries, list[i].Serial)
		} else {
			m.detailTries[list[i].Serial] = tries + 1
		}
		m.mu.Unlock()
	}

	m.mu.Lock()
	m.devices = list
	// 设备只有一台时自动选中它。
	// 没有这一步，State.Device 会一直是 nil，界面同时显示
	//「设备列表里有设备」和「未检测到设备」，用户根本没法操作。
	if m.selected == "" || !hasSerial(list, m.selected) {
		m.selected = ""
		for _, d := range list {
			if d.Ready() {
				m.selected = d.Serial
				break
			}
		}
	}
	m.mu.Unlock()
	return list, nil
}

// adb 自愈的节奏与窗口。
//
// 提成变量是为了让测试把窗口压到零：真实取值下一条用例要等 24 秒。
var (
	adbEmptyPollsBeforeRestart = 3
	// adbBrokenPollsBeforeRestart 是「adb 服务端连续无响应」多少轮后动手。
	//
	// 比「没插手机」这一档更急：服务端卡死时每轮都要等 8 秒超时，
	// 三轮就是半分钟，用户干等着；而且这状态不会自己恢复。
	adbBrokenPollsBeforeRestart = 2
	// adbRestartCooldown 是两次自动重启之间的最小间隔。
	//
	// 取 5 分钟而不是更短：重启服务端会掐断这台机器上所有 adb 会话，
	// Android Studio、刷机工具都会被顺带打断。手机没插时列表会一直空，
	// 冷却期太短就变成每分钟杀一次别人的 adb。
	adbRestartCooldown = 5 * time.Minute
	adbRestartSettle   = 1500 * time.Millisecond
)

// PollDevices 刷新设备列表，并在 adb 处于异常状态时重启 adb 服务端。
//
// adb server 会卡在两种状态里：
//   - 进程在、端口在，但不对任何请求作出应答（实测：adb devices /
//     kill-server / start-server 全部超时）。这种情况界面上的正确说法是
//     「adb 服务端无响应」，而且普通的「重启服务端」救不回来——
//     连 kill-server 都得先跟这个卡死的进程通信。
//   - 进程在、端口在，但列不出任何设备（设备管理器里 ADB Interface 明明
//     好好的）。这种情况重启一次几乎总能恢复。
//
// 以前只有点「开始共享」时 WaitForDevice 会顺手重启服务端，界面闲置时
// 就一直显示「未检测到设备」，用户只能自己去敲 adb kill-server。
//
// 只在本机没有共享会话时动手：重启会拆掉正在用的 reverse 隧道。
func (m *Manager) PollDevices() []adb.Device {
	list, listErr := m.refreshDevices()
	if listErr == nil && len(list) > 0 {
		m.mu.Lock()
		m.emptyPolls = 0
		m.brokenPolls = 0
		m.lastADBRestart = time.Time{}
		m.mu.Unlock()
		return list
	}

	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return list
	}

	// 两种异常分开计数：adb 无响应比「没插手机」严重得多，
	// 值得更快地动手（也更容易被误判成没插手机）。
	if listErr != nil {
		m.brokenPolls++
		m.emptyPolls = 0
	} else {
		m.emptyPolls++
		m.brokenPolls = 0
	}

	now := time.Now()
	threshold := adbEmptyPollsBeforeRestart
	reason := "没识别到设备"
	if listErr != nil {
		threshold = adbBrokenPollsBeforeRestart
		reason = "adb 服务端无响应"
	}
	due := (m.emptyPolls >= threshold || m.brokenPolls >= threshold) &&
		(m.lastADBRestart.IsZero() || now.Sub(m.lastADBRestart) >= adbRestartCooldown)
	if !due {
		m.mu.Unlock()
		return list
	}
	m.emptyPolls = 0
	m.brokenPolls = 0
	m.lastADBRestart = now
	m.adbRestarting = true
	restart := m.restartADB
	m.mu.Unlock()

	if restart == nil {
		m.mu.Lock()
		m.adbRestarting = false
		m.mu.Unlock()
		return list
	}
	err := restart()
	m.mu.Lock()
	m.adbRestarting = false
	m.mu.Unlock()
	if err != nil {
		m.hub.Warn("连续多轮%s，重启 adb 服务端失败：%v", reason, err)
		m.setADBError(fmt.Sprintf("重启 adb 服务端失败：%v", err))
		return list
	}
	m.hub.Warn("连续多轮%s，已自动重启 adb 服务端", reason)

	// 服务端起来之后重新枚举要一点时间，实测 1～2 秒；这里等不到就下一轮再说。
	if adbRestartSettle > 0 {
		time.Sleep(adbRestartSettle)
	}
	out, _ := m.refreshDevices()
	return out
}

// cachedDetailLocked 取出缓存里这台设备的详情，机型/系统/ABI 齐全才算有效。
// 调用方必须持有 m.mu。
func (m *Manager) cachedDetailLocked(serial string) (adb.Device, bool) {
	for _, d := range m.devices {
		if d.Serial != serial {
			continue
		}
		if d.Model != "" && d.Android != "" && d.ABI != "" {
			return d, true
		}
		return adb.Device{}, false
	}
	return adb.Device{}, false
}

// setADBError 记录（或清除）最近一次设备枚举失败的原因。
//
// 这个值只给界面用：它回答的是「为什么没检测到设备」，
// 而 lastErr 回答的是「共享为什么失败」，两者的处置动作完全不同。
func (m *Manager) setADBError(msg string) {
	m.mu.Lock()
	m.adbErr = msg
	m.mu.Unlock()
}

// warnADB 把 adb 相关故障写进日志，最多每分钟一条。
//
// 设备刷新每 8 秒执行一次，不节流会把日志面板刷满；
// 完全不记则用户只看到「未检测到设备」，无从判断是 adb 没装、路径不对，
// 还是手机确实没连上。
func (m *Manager) warnADB(format string, args ...any) {
	m.mu.Lock()
	if time.Since(m.adbWarnAt) < time.Minute {
		m.mu.Unlock()
		return
	}
	m.adbWarnAt = time.Now()
	m.mu.Unlock()
	m.hub.Warn(format, args...)
}

// ensureAPKChecked 查一次手机端 App 是否已安装，结果缓存起来。
//
// pm list packages 要起一次 adb shell，而设备刷新是每 8 秒一次，
// 不能每次都查。设备列表变化时缓存会被清空，重新查。
func (m *Manager) ensureAPKChecked(serial string) {
	m.mu.Lock()
	checked := m.apkChecked[serial]
	m.mu.Unlock()
	if checked {
		return
	}

	dc, err := m.device(serial)
	if err != nil {
		return
	}
	installed := dc.HasPackage(apkPackage)

	m.mu.Lock()
	m.apkChecked[serial] = true
	m.apkInstalled[serial] = installed
	m.mu.Unlock()
}

// deviceHasAPK 返回设备上是否装有手机端 App。
func (m *Manager) deviceHasAPK(serial string) bool {
	m.ensureAPKChecked(serial)
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.apkInstalled[serial]
}

// cachedHasAPK 只读缓存、不触发 adb 查询。
//
// State() 每秒被界面拉一次，那里只能用这种零成本的判断。
func (m *Manager) cachedHasAPK(serial string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.apkInstalled[serial]
}

// stopTunnelApp 关闭手机端隧道 App，并确认它真的退出了。
//
// 代理模式和隧道模式不能同时工作：隧道 App 建的 tun 会接管全部路由，
// 手机的 DNS 以及所有不遵守系统代理的流量都会被导进一条已经没有中继的
// 隧道。用户看到的不是"彻底断网"，而是"网速极慢、应用一直转圈"——
// 因为 TCP 建流全部失败、DNS 查询要等到超时。
//
// 这里直接看进程而不是缓存里的"包是否安装"：pm 查询失败时缓存会
// 一直记为未安装，残留的隧道就会被漏掉。
func stopTunnelApp(hub *logs.Hub, client device, why string) bool {
	if client == nil || !client.APKRunning(apkPackage) {
		return false
	}
	for i := 0; i < 5; i++ {
		client.ForceStopPackage(apkPackage)
		time.Sleep(150 * time.Millisecond)
		if !client.APKRunning(apkPackage) {
			if hub != nil {
				hub.Warn("检测到手机端隧道 App 正在运行（%s），已自动关闭；否则它会劫持手机全部流量，表现为网速极慢", why)
			}
			return true
		}
	}
	if hub != nil {
		hub.Warn("手机端隧道 App 正在运行（%s），但自动关闭失败，请在手机上手动断开", why)
	}
	return true
}

// hasSerial 判断设备列表里是否还有这台设备。
func hasSerial(list []adb.Device, serial string) bool {
	for _, d := range list {
		if d.Serial == serial {
			return true
		}
	}
	return false
}

// deviceListChanged 判断设备列表相对上次是否发生了变化。
func (m *Manager) deviceListChanged(list []adb.Device) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(list) != len(m.devices) {
		return true
	}
	for i := range list {
		if list[i].Serial != m.devices[i].Serial ||
			list[i].State != m.devices[i].State {
			return true
		}
	}
	return false
}

// Devices 返回最近一次枚举到的设备。
func (m *Manager) Devices() []adb.Device {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.devices
}

// AvailableModes 返回两种模式在当前环境下的可用性与原因。
func (m *Manager) AvailableModes() []api.ModeInfo {
	infos := []api.ModeInfo{
		{
			ID:        api.ModeProxy,
			Name:      "代理模式（免 root）",
			Summary:   "手机端无需安装任何东西。电脑起 HTTP/SOCKS5 代理，手机系统全局代理指向它。只有遵守系统代理的应用会走电脑网络。",
			Available: true,
			NeedsRoot: false,
		},
		{
			ID:        api.ModeTunnel,
			Name:      "全隧道模式（全量接管）",
			Summary:   "手机端建 tun，所有 App、所有协议（含 UDP/QUIC）全部走电脑，手机可以处于飞行模式。需要设备已 root，或已安装手机端 App。",
			Available: true,
			NeedsRoot: false,
		},
	}

	// 免 root 模式唯一的前置条件是 adb 可用。
	if _, err := adb.FindAdb(); err != nil {
		infos[0].Available = false
		infos[0].Unavailable = err.Error()
	}

	// 全隧道模式需要能建 tun：已 root 的设备，或装了手机端 App 的设备。
	// root 状态与 App 安装状态都来自缓存，不再重复执行 adb shell——
	// State() 每秒都会被界面拉取一次，这里必须是廉价的。
	infos[1].Available = false
	devices := m.Devices()
	readyCount := 0
	for _, d := range devices {
		if !d.Ready() {
			continue
		}
		readyCount++
		if d.Rooted {
			infos[1].Available = true
			infos[1].Unavailable = ""
			break
		}
		// 没 root 也行：手机端 App 用 VpnService 建 tun，效果相同。
		if m.cachedHasAPK(d.Serial) {
			infos[1].Available = true
			infos[1].Unavailable = ""
			break
		}
		infos[1].Unavailable = "设备未 root，也没有安装手机端 App，无法使用全隧道模式"
	}
	if !infos[1].Available && infos[1].Unavailable == "" {
		switch {
		case len(devices) == 0:
			infos[1].Unavailable = "未检测到设备，请先用 USB 连接手机并开启 USB 调试"
		case readyCount == 0:
			infos[1].Unavailable = "设备尚未就绪（未授权或 offline），请在手机上允许 USB 调试"
		default:
			infos[1].Unavailable = "没有可用的已 root 设备"
		}
	}

	return infos
}

// normalizeStartRequest 把请求补齐成一份可直接执行的配置。
//
// 端口和等待时间允许调用方留空（0 表示用默认值），负数一律视为 0：
// 界面上把「等待设备」拖到最左边时可能传出负值，直接拿去 sleep 会 panic。
func normalizeStartRequest(req api.StartRequest) api.Config {
	cfg := api.Config{
		Mode:    req.Mode,
		Port:    req.Port,
		Proxy:   req.Proxy,
		DNS:     req.DNS,
		WaitSec: req.WaitSec,
		Serial:  req.Serial,
	}
	if cfg.Port <= 0 {
		cfg.Port = DefaultTunnelPort
	}
	if cfg.Proxy <= 0 {
		cfg.Proxy = DefaultProxyPort
	}
	if cfg.WaitSec < 0 {
		cfg.WaitSec = 0
	}
	return cfg
}

// Start 按指定模式启动共享。
func (m *Manager) Start(req api.StartRequest) error {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return errors.New("共享已经在运行中")
	}
	// 启动过程要跑 adb（等待设备、建端口反转、写系统代理），耗时可达数十秒。
	// 不拦住并发启动的话，两次 Start 会各自建会话：后一次把前一次的会话
	// 覆盖掉，前一次拉起的隧道 App / 端口反转就变成没人回收的残留，
	// 手机上会留下一个指向死端口的 VPN，表现为网速极慢。
	if m.starting {
		m.mu.Unlock()
		return errors.New("正在启动中，请稍候")
	}
	m.starting = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.starting = false
		m.mu.Unlock()
	}()

	cfg := normalizeStartRequest(req)

	var (
		sess session
		err  error
	)
	switch cfg.Mode {
	case api.ModeTunnel:
		sess, err = m.startTunnel(cfg)
	case api.ModeProxy:
		sess, err = m.startProxy(cfg)
	default:
		err = fmt.Errorf("未知模式 %q", cfg.Mode)
	}
	if err != nil {
		m.mu.Lock()
		m.lastErr = err.Error()
		m.mu.Unlock()
		m.hub.Error("启动失败: %v", err)
		return err
	}

	m.mu.Lock()
	m.cfg = cfg
	m.running = true
	m.lastErr = ""
	m.started = time.Now()
	m.session = sess
	m.lastBytesUp = 0
	m.lastBytesDown = 0
	m.lastUpSpeed = 0
	m.lastDownSpeed = 0
	m.lastSample = time.Now()
	m.mu.Unlock()

	m.hub.Info("共享已启动（%s）", modeName(cfg.Mode))
	return nil
}

// Stop 停止当前会话。
func (m *Manager) Stop() error {
	m.mu.Lock()
	sess := m.session
	m.session = nil
	m.running = false
	m.mu.Unlock()

	if sess == nil {
		return nil
	}
	err := sess.Stop()
	m.hub.Info("共享已停止")
	return err
}

// CleanupStaleProxy 清理上次异常退出时残留在手机上的系统代理。
//
// 免 root 模式靠 settings put global http_proxy 把手机流量引到电脑，这是个
// 持久化设置：程序被强杀、或窗口直接关掉（没走停止流程）时，进程内的清理
// 逻辑不会执行，手机就会一直指向一个已经不存在的中转端口，表现为
// 「所有应用都无法联网」，而且重启手机也不会恢复（这个值存在 settings 库里）。
//
// 因此每次启动都做一次兜底清理。只清精确匹配本程序端口的残留值，
// 用户在手机上手设的其他代理不受影响。
func (m *Manager) CleanupStaleProxy() (string, error) {
	m.mu.Lock()
	cfg := m.cfg
	running := m.running
	m.mu.Unlock()

	if running {
		return "", nil
	}

	client, err := m.device(m.Serial())
	if err != nil {
		// 没有 adb，静默跳过：这不是错误。
		return "", nil
	}

	// 这一步不能省。启动时这个函数和 adb 服务端的拉起是并行的，
	// 服务端还没就绪时第一条 adb 命令常拿到 "error: closed"，
	// 以前它被当成「手机上没代理」直接返回 —— 残留代理永远清不掉，
	// 手机就一直挂在死端口上断网。
	_ = m.ensureServer()
	// 服务端刚拉起时设备枚举还没完成，只试一次很容易扑空，
	// 于是整个清理被静默跳过。给足 5 秒窗口。
	var selErr error
	for i := 0; i < 10; i++ {
		if selErr = client.Select(); selErr == nil {
			break
		}
		time.Sleep(cleanupSelectRetry)
	}
	if selErr != nil {
		// 没有可用设备，静默跳过。
		m.hub.Info("未检测到设备，跳过残留系统代理检查")
		return "", nil
	}
	m.mu.Lock()
	m.selected = client.Serial()
	m.mu.Unlock()

	// 上次如果停在隧道模式，手机上的 VpnService 会一直存活并接管全部流量，
	// 而电脑端的中继已经随进程退出。先关掉它，再做后面的代理检查；
	// 否则手机就处在「隧道已死、DNS 无人应答」的状态，表现为网速极慢。
	if stopTunnelApp(m.hub, client, "上次退出时未正常断开，隧道已没有中继") {
		// 给系统一点时间撤销 VPN 路由。
		time.Sleep(300 * time.Millisecond)
	}

	// 读取也可能失败，失败要重试；只有明确读到「确实没设置」才跳过。
	var cur string
	readOK := false
	for i := 0; i < 5; i++ {
		if cur, readOK = client.GlobalProxyChecked(); readOK {
			break
		}
		time.Sleep(cleanupProxyReadRetry)
	}
	if !readOK {
		m.hub.Warn("读取手机系统代理失败，无法判断是否需要清理残留（手机可能仍指向失效代理，导致无法上网）")
		return "", fmt.Errorf("读取手机系统代理失败，无法判断是否需要清理残留")
	}
	if cur == "" {
		return "", nil
	}

	// 只认本程序可能写过的值，避免清掉用户自己的代理设置。
	stale := map[string]bool{
		fmt.Sprintf("127.0.0.1:%d", DefaultProxyPort):   true,
		fmt.Sprintf("127.0.0.1:%d", DefaultProxyPort+1): true,
		fmt.Sprintf("127.0.0.1:%d", cfg.Proxy):          true,
		fmt.Sprintf("127.0.0.1:%d", cfg.Proxy+1):        true,
	}
	if cfg.Proxy == 0 {
		delete(stale, "127.0.0.1:0")
		delete(stale, "127.0.0.1:1")
	}
	if !stale[cur] {
		return "", nil
	}

	// 关键防误伤：手机上指向的端口如果在本机仍然处于监听状态，
	// 说明它是**另一个还活着的实例**在服务，不是残留。
	// 早期版本没有这一步，第二个实例启动时会把第一个实例的代理直接清掉，
	// 用户看到的现象是「多点了一下图标，手机就断网了」。
	if host, _, err := net.SplitHostPort(cur); err == nil && (host == "127.0.0.1" || host == "localhost") {
		if m.portAlive(cur) {
			m.hub.Info("手机仍指向 %s，且该端口在本机处于监听状态，判定为其他实例在用，跳过清理", cur)
			return "", nil
		}
	}

	client.ClearGlobalProxy()
	// 读回确认同样要区分「读失败」与「确实清掉了」：
	// 读失败不能当成成功，否则会向用户报告"已清除"而手机上其实还挂着代理。
	if rest, ok := client.GlobalProxyChecked(); ok && rest == cur && rest != "" {
		return cur, fmt.Errorf("清除后读回仍是 %s", rest)
	}
	m.hub.Warn("检测到上次退出残留在手机上的系统代理 %s，已自动清除（否则手机应用无法联网）", cur)
	return cur, nil
}

// Running 返回当前是否在运行。
func (m *Manager) Running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

// State 返回界面渲染所需的完整状态。
func (m *Manager) State() api.State {
	m.mu.Lock()
	cfg := m.cfg
	running := m.running
	lastErr := m.lastErr
	sess := m.session
	devices := m.devices
	started := m.started
	selected := m.selected
	adbErr := m.adbErr
	adbRestarting := m.adbRestarting
	m.mu.Unlock()

	// 当前选中设备以 Manager 的实际选择为准。
	// cfg.Serial 在程序启动时是空的，RefreshDevices 自动选中的结果只写进
	// m.selected，不同步过来的话 state.Device 会永远是 nil ——
	// 界面就同时显示「识别到设备」和「未检测到设备」。
	cfg.Serial = selected

	state := api.State{
		Running:    running,
		Mode:       cfg.Mode,
		Available:  m.AvailableModes(),
		Devices:    toDeviceInfos(devices),
		Config:     cfg,
		Version:    Version,
		LastError:  lastErr,
		ServerTime: time.Now(),

		ADBError:      adbErr,
		ADBRestarting: adbRestarting,
	}

	if sess != nil {
		stats := sess.Stats()
		// 速率必须在这里按两次采样的字节差计算：会话自己只维护累计值，
		// 之前漏了这一步，界面的上/下行速率永远是 0，看起来就像"没有流量"。
		stats.UpSpeed, stats.DownSpeed = m.computeSpeed(stats.BytesUp, stats.BytesDown)
		state.Stats = stats
		state.UptimeSecs = sess.Uptime()
		state.ProxyAddr = sess.ProxyAddr()
		state.SOCKSAddr = sess.SOCKSAddr()
		state.PhoneProxy = sess.PhoneProxy()
		state.LinkStatus = sess.LinkStatus()
	}
	_ = started

	// 找出当前选中的设备。
	for i := range state.Devices {
		if state.Devices[i].Serial == cfg.Serial {
			d := state.Devices[i]
			state.Device = &d
			state.Rooted = d.Rooted
			break
		}
	}

	return state
}

// computeSpeed 依据两次采样之间的字节差算出速率。
func (m *Manager) computeSpeed(up, down int64) (int64, int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	elapsed := now.Sub(m.lastSample).Seconds()
	if elapsed < 0.5 {
		// 状态接口可能被界面和外部轮询高频调用。这里返回上次算出的值，
		// 不能返回 0，否则采样永远跨不过 0.5 秒，界面会一直显示 0。
		return m.lastUpSpeed, m.lastDownSpeed
	}
	upSpeed := int64(float64(up-m.lastBytesUp) / elapsed)
	downSpeed := int64(float64(down-m.lastBytesDown) / elapsed)
	if upSpeed < 0 {
		upSpeed = 0
	}
	if downSpeed < 0 {
		downSpeed = 0
	}
	m.lastBytesUp = up
	m.lastBytesDown = down
	m.lastUpSpeed = upSpeed
	m.lastDownSpeed = downSpeed
	m.lastSample = now
	return upSpeed, downSpeed
}

// ------------------------------------------------------------- proxy 模式

// proxySession 是免 root 模式的会话。
type proxySession struct {
	hub       *logs.Hub
	proxy     *proxy.Server
	client    device
	port      int
	socksPort int
	started   time.Time

	stop     chan struct{}
	stopOnce sync.Once

	// 链路健康检查的结果缓存，避免每次界面刷新都去跑 adb 命令。
	linkMu      sync.Mutex
	linkStatus  api.LinkStatus
	linkChecked time.Time

	// 只有 watchReverse 这一个 goroutine 读写，不需要额外加锁。
	//
	// reverseFailures 是连续重建失败的次数，达到阈值就降级：
	// 宁可让手机走直连（能上网），也不能让它挂在死代理上（全断网）。
	reverseFailures int
	// degraded 表示已临时清除手机系统代理，正处于"直连"状态。
	// 端口反转恢复后会自动重新接管。
	degraded bool
}

// linkCheckTTL 是链路检查结果的缓存时长。
const linkCheckTTL = 2 * time.Second

func (m *Manager) startProxy(cfg api.Config) (session, error) {
	client, err := m.device(cfg.Serial)
	if err != nil {
		return nil, err
	}
	if err := client.WaitForDevice(cfg.WaitSec, func(msg string) { m.hub.Info("%s", msg) }); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.selected = client.Serial()
	m.mu.Unlock()

	// 清掉上一次全隧道留下的 VPN。
	//
	// 手机端 App 建了 tun 之后，路由会整段指向它。如果这次改连代理模式
	// 而不停掉那个 tun，中继已经关了、路由还指着它，所有应用的流量都会
	// 掉进黑洞：tun0 计数在涨、DNS 全部超时、应用却始终"正在加载"。
	// 用进程探测而不是安装状态缓存，避免 pm 查询失败时漏掉残留。
	if stopTunnelApp(m.hub, client, "它与代理模式冲突，会接管全部流量和 DNS") {
		// 等系统撤销 VPN 路由，避免刚设好的代理又被 tun 抢走。
		time.Sleep(500 * time.Millisecond)
	}

	// 代理需要两个端口：HTTP 给系统全局代理用，SOCKS5 给支持手动配置的 App 用。
	// SOCKS5 端口由 HTTP 端口 +1 推导，因此 HTTP 端口不能是端口上界。
	if cfg.Proxy >= 65535 {
		return nil, fmt.Errorf("HTTP 代理端口 %d 超出有效范围（需小于 65535，SOCKS5 端口会占用下一个）", cfg.Proxy)
	}
	if err := proxy.CheckPortFree(cfg.Proxy); err != nil {
		return nil, fmt.Errorf("HTTP 代理端口 %d 不可用: %w", cfg.Proxy, err)
	}
	socksPort := cfg.Proxy + 1
	if err := proxy.CheckPortFree(socksPort); err != nil {
		return nil, fmt.Errorf("SOCKS5 代理端口 %d 不可用: %w", socksPort, err)
	}

	p := proxy.New(m.hub)

	// 接上电脑本机的代理（Clash / V2Ray 等）。
	//
	// 不接的话，手机流量从本机直接出去：国内站点能用，境外站点全超时，
	// 用户体感就是"连上了但没网"。设 RVT_NO_UPSTREAM=1 可强制直连。
	if os.Getenv("RVT_NO_UPSTREAM") == "" {
		if up := DetectUpstream(); up != "" {
			p.SetUpstream(up)
			m.hub.Info("已接入本机代理 %s：手机流量经它转发，可访问境外站点", up)
		} else {
			m.hub.Warn("未检测到本机代理（Clash / V2Ray 等）：手机流量将由电脑直连转发，" +
				"Google、WhatsApp 等境外站点会连接超时；国内站点不受影响")
		}
	}

	if err := p.ListenHTTP(fmt.Sprintf("127.0.0.1:%d", cfg.Proxy)); err != nil {
		return nil, err
	}
	if err := p.ListenSOCKS(fmt.Sprintf("127.0.0.1:%d", socksPort)); err != nil {
		p.Close()
		return nil, err
	}

	// 把两个端口都通过 adb reverse 暴露给手机。
	// 失败时要把已经建好的端口反转也清掉，否则会留下僵尸转发。
	reversed := make([]int, 0, 2)
	for _, port := range []int{cfg.Proxy, socksPort} {
		if err := client.Reverse(port); err != nil {
			p.Close()
			for _, done := range reversed {
				client.RemoveReverse(done)
			}
			return nil, err
		}
		reversed = append(reversed, port)
	}

	// 关键：命令返回成功不代表链路真的通了。
	// adb reverse 在设备重连或 adb 服务端重启后会自动失效，
	// 此时若继续把系统代理指向那个端口，手机会直接断网。
	// 必须先从设备侧实测连通，再决定要不要改代理设置。
	if err := waitReverseReady(client, cfg.Proxy, 5*time.Second); err != nil {
		p.Close()
		for _, port := range reversed {
			client.RemoveReverse(port)
		}
		return nil, err
	}

	// 关键一步：把手机系统全局代理指向 127.0.0.1:<proxyPort>。
	// 手机端不需要安装任何东西，这是"免安装"能成立的根本原因。
	//
	// 设备刚从掉线恢复时，settings 服务可能还没完全就绪，
	// 这里失败要重试，否则用户会看到"启动失败"而实际上链路是好的。
	if err := setProxyWithRetry(client, cfg.Proxy, 3); err != nil {
		p.Close()
		for _, port := range reversed {
			client.RemoveReverse(port)
		}
		return nil, err
	}

	m.hub.Info("手机系统代理已设置为 127.0.0.1:%d", cfg.Proxy)

	// 手机没有任何活动网络时，Android 会在应用层直接判「没有网络」，
	// 请求根本不会走到代理上。用户看到的现象是「共享已连接，但所有 App 都说没网」，
	// 必须把原因说清楚，否则只会被当成程序坏了。
	if !client.HasDefaultNetwork() {
		m.hub.Warn("手机当前没有可用网络（移动数据和 WiFi 都没连接）：Android 会直接让应用报「没有网络」，" +
			"请求不会经过代理。请先在手机上打开移动数据，或连上一个 WiFi。")
	}
	m.hub.Info("注意：只有遵守系统代理的应用会走电脑网络，不守代理的应用与 UDP/QUIC 流量不会经过本通道")

	sess := &proxySession{
		hub:       m.hub,
		proxy:     p,
		client:    client,
		port:      cfg.Proxy,
		socksPort: socksPort,
		started:   time.Now(),
		stop:      make(chan struct{}),
	}
	// 后台守护：设备掉线重连会让端口反转失效，需要持续核对并重建。
	go sess.watchReverse()
	return sess, nil
}

// waitReverseReady 反复探测设备侧能否连到该端口，直到通或超时。
//
// adb reverse 的建立是异步的，命令返回后设备侧监听可能还没就绪，
// 需要给一点时间。
func waitReverseReady(client device, port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if client.CanReachHostPort(port) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("adb 端口反转已建立，但设备无法连接到 127.0.0.1:%d；"+
				"请重新插拔数据线或执行 adb kill-server 后重试", port)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// setProxyWithRetry 设置手机系统代理，失败时重试。
//
// 设备刚从掉线恢复时，settings 服务往往还没完全就绪，
// 第一次失败不代表配置真的不行。
func setProxyWithRetry(client device, port int, attempts int) error {
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			time.Sleep(time.Duration(i) * time.Second)
		}
		lastErr = client.SetGlobalProxy("127.0.0.1", port)
		if lastErr == nil {
			// 写完再读回来确认，避免命令成功但没生效。
			cur := client.GlobalProxy()
			if cur == fmt.Sprintf("127.0.0.1:%d", port) {
				return nil
			}
			lastErr = fmt.Errorf("系统代理写入后读回的值是 %q，与预期不符", cur)
		}
	}
	return lastErr
}

func (s *proxySession) Stop() error {
	s.stopOnce.Do(func() {
		close(s.stop)

		// 先关掉流量入口，再清手机上的代理，最后拆端口反转。
		s.proxy.Close()

		// 只在系统代理仍然是我们设置的那个值时才清除，
		// 避免覆盖用户在运行期间自己改过的代理设置。
		want := fmt.Sprintf("127.0.0.1:%d", s.port)
		cur := s.client.GlobalProxy()
		if cur == "" || cur == want {
			// 发出清除命令不等于真的清掉了：设备掉线、adb 通道抖动
			// 都会让这条命令静默失败。清完必须读回确认，失败就重试。
			if !clearProxyVerified(s.client, want) {
				s.hub.Warn("手机系统代理未能确认清除，下次启动程序会自动重试")
			} else {
				s.hub.Info("手机系统代理已清除")
			}
		} else {
			s.hub.Info("手机系统代理已被改为 %s，保持原样不清理", cur)
		}

		s.client.RemoveReverse(s.port)
		s.client.RemoveReverse(s.socksPort)
	})
	return nil
}

// clearProxyVerified 清除系统代理并读回确认，最多试 3 次。
//
// 返回 true 表示已经确认清除（或本来就没有）。
// 返回 false 表示 3 次都没能清掉，调用方应当提示用户。
func clearProxyVerified(client device, want string) bool {
	for i := 0; i < 3; i++ {
		client.ClearGlobalProxy()
		cur := client.GlobalProxy()
		if cur == "" || cur != want {
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
}

// watchReverse 持续监控端口反转，失效时自动重建。
//
// adb reverse 会在这些情况下失效：设备重新枚举 USB、adb 服务端重启、
// 手机重启。失效后手机的系统代理还指向旧端口，用户表现为"手机突然没网"。
// 这里定期核对并重建，把中断窗口压到几秒以内。
//
// 检查频率刻意压低：每次检查都要起 adb 进程，
// 而部分机型/线材的 ADB 通道本身就脆弱，调用太密集反而会把链路压垮。
func (s *proxySession) watchReverse() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	// deviceGone 记录设备是否已离线。离线时不重建端口反转
	// （设备不在，重建也没用），但要清掉手机上的系统代理，
	// 否则手机会一直指向一个死端口，用户表现为"完全没网"。
	deviceGone := false
	// ticks 用于降频执行较重的检查。
	ticks := 0

	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			ticks++
			online := s.deviceOnline()
			if !online {
				if !deviceGone {
					deviceGone = true
					s.hub.Warn("手机已断开，正在清除手机系统代理以免手机断网")
					// 设备不在线时清除可能失败，这是正常的。
					s.client.ClearGlobalProxy()
					// 标记为「欠一次重新接管」：设备回来后必须把代理指回来，
					// 否则手机一直走直连，用户看到的现象是"共享没生效"。
					s.degraded = true
				}
				s.refreshLinkStatus()
				continue
			}

			if deviceGone {
				deviceGone = false
				s.hub.Info("手机已重新连接，正在恢复共享")
			}

			// 用户可能在手机上手滑（或 App 自启动）把隧道 App 又打开并真的连上了。
			// 它的 tun 会与系统代理抢流量、把 DNS 送进一条没有中继的隧道，
			// 现象就是"连上了但网速极慢"。每 15 秒核对一次，发现即关闭。
			//
			// 判据必须是「tun 真的建起来了」，不能只看进程存活：用户点开 App
			// 看状态时进程就在，但没点「启动隧道」就一个包都不接管。按进程杀
			// 会把它变成"一打开就闪退"，用户完全不知道发生了什么。
			if ticks%3 == 0 && s.client.APKTunnelUp(apkPackage) {
				stopTunnelApp(s.hub, s.client, "它与代理模式冲突，会接管全部流量和 DNS")
			}

			// 端口反转不存在就重建。
			if !s.client.HasReverse(s.port) {
				s.hub.Warn("检测到 adb 端口反转失效，正在重建...")

				// 重建分三步，任何一步失败都算这次重建失败。
				err := s.client.Reverse(s.port)
				if err == nil {
					_ = s.client.Reverse(s.socksPort)
					err = waitReverseReady(s.client, s.port, 3*time.Second)
				}
				if err != nil {
					s.reverseFailures++
					// 连续失败说明短时间内恢复不了（adb 服务端崩溃、USB 通道失效）。
					// 关键：此时手机的系统代理还指向一个不存在的端口，
					// 所有遵守系统代理的应用会直接断网——而手机本身的
					// 蜂窝/WiFi 其实好好的。宁可降级成直连，也不能让它全断网。
					if s.reverseFailures >= 2 && !s.degraded {
						want := fmt.Sprintf("127.0.0.1:%d", s.port)
						if clearProxyVerified(s.client, want) {
							s.degraded = true
							s.hub.Warn("端口反转无法恢复，已临时清除手机系统代理：" +
								"手机现在走直连，可以正常上网，但流量不经过电脑；" +
								"链路恢复后会自动重新接管")
						}
					}
					s.refreshLinkStatus()
					continue
				}

				s.reverseFailures = 0
				s.hub.Info("端口反转已重建，手机网络恢复")
				s.reclaimProxy()
			} else {
				// 端口反转还在，但代理可能已被清掉（设备掉线期间清理过）。
				// 不补这一步，重连后手机会一直走直连，共享形同没开。
				s.reclaimProxy()
			}
			s.refreshLinkStatus()
		}
	}
}

// reclaimProxy 把手机系统代理重新指回本程序端口。
//
// 只在 degraded 时动作：它表示代理曾被我们清掉（设备掉线，或端口反转
// 长时间恢复不了而主动降级）。此时链路已经恢复，必须重新接管，
// 否则手机一直走直连，用户看到的就是"连上了但共享没生效"。
//
// 不用无条件写入：用户在运行期间自己改过代理时不能被覆盖。
func (s *proxySession) reclaimProxy() {
	if !s.degraded {
		return
	}
	if err := setProxyWithRetry(s.client, s.port, 2); err != nil {
		s.hub.Warn("链路已恢复，但重新设置手机系统代理失败: %v", err)
		return
	}
	s.degraded = false
	s.hub.Info("手机系统代理已恢复为 127.0.0.1:%d", s.port)
}

// deviceOnline 判断当前绑定的设备是否在线。
func (s *proxySession) deviceOnline() bool {
	serial := s.client.Serial()
	list, _ := s.client.Devices()
	for _, d := range list {
		if d.Serial == serial && d.Ready() {
			return true
		}
	}
	return false
}

func (s *proxySession) Stats() api.Stats {
	st := s.proxy.Stats()
	return api.Stats{
		Active:     st.Active,
		Total:      st.Total,
		BytesUp:    st.BytesUp,
		BytesDown:  st.BytesDown,
		Failures:   st.Failures,
		TCPConns:   st.HTTPConns,
		SOCKSConns: st.SOCKSConns,
	}
}

func (s *proxySession) Uptime() int64 { return int64(time.Since(s.started).Seconds()) }

func (s *proxySession) ProxyAddr() string { return s.proxy.HTTPAddr() }

func (s *proxySession) SOCKSAddr() string { return s.proxy.SOCKSAddr() }

func (s *proxySession) PhoneProxy() string { return s.client.GlobalProxy() }

// LinkStatus 返回链路健康状况。
//
// 检查结果由 watchReverse 定期刷新并缓存在这里，
// 界面每次拉取状态都直接读缓存，不再单独发起 adb 命令——
// 界面每秒刷新一次，若每次都去查，这条 ADB 通道会被压垮。
func (s *proxySession) LinkStatus() api.LinkStatus {
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	return s.linkStatus
}

// refreshLinkStatus 重新检查链路状况并更新缓存。
func (s *proxySession) refreshLinkStatus() api.LinkStatus {
	st := api.LinkStatus{CheckedAt: time.Now()}

	// 设备是否在线。
	st.DeviceOnline = s.deviceOnline()

	// 端口反转是否还在。
	st.ReverseAlive = s.client.HasReverse(s.port)

	// 手机上的系统代理是否仍指向我们设置的端口。
	want := fmt.Sprintf("127.0.0.1:%d", s.port)
	cur := s.client.GlobalProxy()
	st.ProxyMatches = cur == want

	switch {
	case !st.DeviceOnline:
		st.Message = "手机已断开，共享中断。重新插上数据线即可自动恢复。"
	case !st.ReverseAlive:
		// 已降级清代理时，手机是直连可用的，不能再说"暂时断网"。
		if s.degraded {
			st.Message = "adb 端口反转已失效，已切回手机直连（可正常上网，流量不经过电脑），正在尝试恢复共享。"
		} else {
			st.Message = "adb 端口反转已失效，正在自动重建；此时手机会暂时断网。"
		}
	case !st.ProxyMatches:
		if cur == "" {
			st.Message = "手机系统代理已被清除，手机流量不会经过电脑。"
		} else {
			st.Message = fmt.Sprintf("手机系统代理已被改为 %s，不会经过电脑。", cur)
		}
	default:
		st.OK = true
		st.Message = "链路正常，手机流量经电脑转发。"
	}

	s.linkMu.Lock()
	s.linkStatus = st
	s.linkChecked = time.Now()
	s.linkMu.Unlock()
	return st
}

// ------------------------------------------------------------- tunnel 模式

// tunnelSession 是 root 全隧道模式的会话。
type tunnelSession struct {
	hub    *logs.Hub
	relay  *relay.Server
	client device
	port   int
	agent  string
	cancel context.CancelFunc
	stop   chan struct{}

	// apk 表示这次会话由手机端 App 的 VpnService 建立，
	// 停止时要用 am force-stop，而不是杀掉 root 进程。
	apk bool

	started time.Time
	stopOne sync.Once

	// 链路健康检查的结果缓存。
	linkMu      sync.Mutex
	linkStatus  api.LinkStatus
	linkChecked time.Time
}

// warnPhoneNetwork 提醒手机侧的两个前置条件：
//   - 私人 DNS 必须关闭，否则 Android 会自己加密查询，绕过中继；
//   - 需要一条物理网络（移动数据/WiFi）供部分 App 做联网检测。
//
// 这两条不满足时，中继本身是通的，但 Twitter / Play / WhatsApp 这类
// 会主动检查系统网络状态的 App 仍会显示「无网络」。
func (m *Manager) warnPhoneNetwork(client device) {
	if mode, err := client.Shell("settings", "get", "global", "private_dns_mode"); err == nil {
		mode = strings.TrimSpace(mode)
		if mode != "" && mode != "off" {
			m.hub.Warn("手机「私人 DNS」当前为 %s：请关闭它，否则 DNS 会绕过中继，"+
				"境外域名仍可能被污染或拦截。", mode)
		}
	}
	if out, err := client.Shell("dumpsys connectivity | grep -m1 'Active default network'"); err == nil &&
		strings.Contains(out, "none") {
		m.hub.Warn("手机当前没有物理网络（移动数据/WiFi 都关着）。部分 App 会因此提示「无网络」：" +
			"请开启移动数据或连接 WiFi；App 的实际流量仍会走 USB 隧道。")
	}
}

// attachRelayUpstream 给中继接上本机代理，并注册运行期补接的回调。
//
// 手机流量最终由中继代为访问外网：电脑靠本地代理翻墙时，中继必须接上它，
// 否则境外站点会一路超时。代理比本程序晚启动是常态（rvt 比 Bettbox 早几秒
// 起步就会漏掉 7890），所以除启动时探测一次外，还要把探测回调注入中继，
// 让它在运行期自己补上；接上后顺带打开 DoT，否则 DNS 仍走明文，
// 境外域名照样被污染成 127.0.0.1。
//
// RVT_NO_UPSTREAM=1 时整段跳过，强制直连。root 隧道和免 root 隧道共用这份
// 逻辑：两条路径的数据面是同一个中继，行为必须一致。
func (m *Manager) attachRelayUpstream(srv *relay.Server) {
	if os.Getenv("RVT_NO_UPSTREAM") == "" {
		if up := DetectUpstream(); up != "" {
			srv.SetUpstream(up)
			srv.SetDoTDNS(cleanDoTAddr, cleanDoTName)
			m.hub.Info("中继将经本机代理 %s 访问外网，DNS 走 DoT (%s)", up, cleanDoTName)
		} else {
			m.hub.Warn("暂时没检测到本机代理（Clash / V2Ray 等）：先按直连处理，境外站点可能超时；" +
				"中继每 30 秒复查一次，代理起来后会自动接上，不用重启共享")
		}
		srv.SetUpstreamProbe(DetectUpstream)
		srv.SetUpstreamAttached(func(string) {
			srv.SetDoTDNS(cleanDoTAddr, cleanDoTName)
			m.hub.Info("DNS 已切换到 DoT (%s)：境外域名不再经过本地明文 DNS", cleanDoTName)
		})
	}
	// 代理中途被关掉时，连续失败达到阈值会先复核一次再决定是否退回直连，
	// 复核用的就是启动时那套 CONNECT 判定。
	srv.SetUpstreamChecker(verifyHTTPProxy)
}

// startAPK 用手机端 App 建立全隧道（无需 root）。
//
// 数据路径：应用 → tun(VpnService) → App 内 gVisor 协议栈 →
// 每条流一条 TCP → 127.0.0.1:port（adb reverse）→ 电脑中继 → 互联网。
//
// 与 root 模式的差别只在"谁来建 tun"：中继、协议、DNS 全部复用，
// 所以代理模式下能访问的东西这里都能访问，而且多覆盖了 UDP/QUIC。
func (m *Manager) startAPK(client device, cfg api.Config) (session, error) {
	// 清掉上一次代理模式留下的系统代理：它和 tun 同时存在时，
	// 部分应用的请求会先被代理抢走，表现为"隧道通了但某些应用没网"。
	if cur := client.GlobalProxy(); cur != "" {
		client.ClearGlobalProxy()
		m.hub.Info("已清除上次代理模式残留的系统代理 %s", cur)
	}

	// 旧实例可能还连着已经失效的中继（程序被强杀过，tun 没撤），
	// 此时它会把手机所有流量吞掉又没有出口。先关掉，保证这次是全新连接。
	if client.APKRunning(apkPackage) {
		client.ForceStopPackage(apkPackage)
		m.hub.Info("已关闭残留的手机端 App，准备重新建立隧道")
		time.Sleep(apkStopGap)
	}

	m.warnPhoneNetwork(client)

	if err := proxy.CheckPortFree(cfg.Port); err != nil {
		return nil, fmt.Errorf("隧道端口 %d 不可用: %w", cfg.Port, err)
	}

	dnsAddr := cfg.DNS
	if dnsAddr == "" {
		dnsAddr = netdns.Detect()
	}

	// App 内的核心连 127.0.0.1:port，靠 adb reverse 转到电脑。
	if err := client.Reverse(cfg.Port); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	srv := relay.NewServer(dnsAddr, tunIPv4, true, m.hub)
	m.attachRelayUpstream(srv)
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe(ctx, fmt.Sprintf("127.0.0.1:%d", cfg.Port))
	}()

	select {
	case err := <-errCh:
		cancel()
		client.RemoveReverse(cfg.Port)
		return nil, fmt.Errorf("中继启动失败: %w", err)
	case <-time.After(apkRelayReady):
	}

	m.hub.Info("正在启动手机端 App（首次会弹出 VPN 授权，请在手机上点「确定」）...")
	if out, err := client.LaunchTetherApp(apkPackage, cfg.Port, dnsAddr); err != nil {
		cancel()
		client.RemoveReverse(cfg.Port)
		return nil, fmt.Errorf("启动手机端 App 失败: %s", strings.TrimSpace(out))
	}

	// 首次授权会停在系统弹窗上，这里只做有限等待，不阻塞界面。
	running := false
	for i := 0; i < apkPollTries; i++ {
		time.Sleep(apkPollEvery)
		if client.APKRunning(apkPackage) {
			running = true
			break
		}
	}
	if !running {
		m.hub.Warn("手机端 App 还没起来：如果手机上弹出了 VPN 授权窗口，请点「确定」，" +
			"授权后隧道会自动接管全部流量")
	}

	sess := &tunnelSession{
		hub:     m.hub,
		relay:   srv,
		client:  client,
		port:    cfg.Port,
		cancel:  cancel,
		stop:    make(chan struct{}),
		apk:     true,
		started: time.Now(),
	}
	go sess.watchReverse()

	m.hub.Info("全隧道已启动（手机端 App 模式），中继监听 127.0.0.1:%d，上游 DNS %s", cfg.Port, dnsAddr)
	return sess, nil
}

func (m *Manager) startTunnel(cfg api.Config) (session, error) {
	client, err := m.device(cfg.Serial)
	if err != nil {
		return nil, err
	}
	if err := client.WaitForDevice(cfg.WaitSec, func(msg string) { m.hub.Info("%s", msg) }); err != nil {
		return nil, err
	}
	m.warnPhoneNetwork(client)
	m.mu.Lock()
	m.selected = client.Serial()
	m.mu.Unlock()

	if !client.HasRoot() {
		// 没 root 也能全量接管：手机端 App 用 VpnService 建 tun，
		// 数据面和电脑侧中继完全复用，区别只在"谁来建 tun"。
		if m.deviceHasAPK(client.Serial()) {
			m.hub.Info("设备未 root，改用手机端 App 建立全隧道")
			return m.startAPK(client, cfg)
		}
		return nil, fmt.Errorf("设备 %s 既没有 root，也没有安装手机端 App，无法使用全隧道模式；"+
			"可以先安装手机端 App，或改用代理模式", client.Serial())
	}

	if err := proxy.CheckPortFree(cfg.Port); err != nil {
		return nil, fmt.Errorf("隧道端口 %d 不可用: %w", cfg.Port, err)
	}

	// 找到与设备架构匹配的设备端程序。
	agentPath, err := findDeviceAgent(client.Prop("ro.product.cpu.abi"))
	if err != nil {
		return nil, err
	}

	// 设备端程序通过 adb reverse 连电脑中继。
	if err := client.Reverse(cfg.Port); err != nil {
		return nil, err
	}

	dnsAddr := cfg.DNS
	if dnsAddr == "" {
		dnsAddr = netdns.Detect()
	}

	ctx, cancel := context.WithCancel(context.Background())
	srv := relay.NewServer(dnsAddr, tunIPv4, true, m.hub)
	m.attachRelayUpstream(srv)
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe(ctx, fmt.Sprintf("127.0.0.1:%d", cfg.Port))
	}()

	select {
	case err := <-errCh:
		cancel()
		client.RemoveReverse(cfg.Port)
		return nil, fmt.Errorf("中继启动失败: %w", err)
	case <-time.After(300 * time.Millisecond):
	}

	// 推送设备端程序并以 root 启动。
	remote := "/data/local/tmp/" + deviceAgentName
	if err := client.Push(agentPath, remote); err != nil {
		cancel()
		client.RemoveReverse(cfg.Port)
		return nil, err
	}
	if err := client.Chmod(remote, "755"); err != nil {
		cancel()
		client.RemoveReverse(cfg.Port)
		return nil, err
	}

	m.hub.Info("正在以 root 启动设备端程序...")
	// 设备端是常驻进程，必须放到后台，否则 adb shell 会一直阻塞在这里。
	// 用 nohup + & 让它脱离当前 shell，输出重定向到设备上的日志文件。
	startCmd := fmt.Sprintf(
		"su -c 'nohup %s -relay 127.0.0.1:%d -tun-ipv4 %s/24 -tun-ipv6 %s/64 "+
			">%s 2>&1 &'",
		remote, cfg.Port, tunIPv4, tunIPv6, deviceAgentLog)
	if out, err := client.Shell(startCmd); err != nil {
		cancel()
		client.RemoveReverse(cfg.Port)
		return nil, fmt.Errorf("启动设备端程序失败: %s", strings.TrimSpace(out))
	}

	sess := &tunnelSession{
		hub:     m.hub,
		relay:   srv,
		client:  client,
		port:    cfg.Port,
		agent:   remote,
		cancel:  cancel,
		stop:    make(chan struct{}),
		started: time.Now(),
	}
	// 后台守护：设备掉线重连会让端口反转失效，需要持续核对并重建。
	go sess.watchReverse()

	m.hub.Info("全隧道已启动，中继监听 127.0.0.1:%d，上游 DNS %s", cfg.Port, dnsAddr)
	return sess, nil
}

// watchReverse 持续监控端口反转，失效时自动重建。
func (s *tunnelSession) watchReverse() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			if !s.client.HasReverse(s.port) {
				s.hub.Warn("检测到 adb 端口反转失效，正在重建...")
				if err := s.client.Reverse(s.port); err != nil {
					s.refreshLinkStatus()
					continue
				}
				s.hub.Info("端口反转已重建")
			}
			s.refreshLinkStatus()
		}
	}
}

func (s *tunnelSession) Stop() error {
	s.stopOne.Do(func() {
		close(s.stop)
		if s.apk {
			// force-stop 会连带关闭 VpnService 和 tun，手机立刻恢复原生网络。
			// 用带确认的版本：进程没真的退掉时必须让用户知道，否则手机上会
			// 留下一个指向死端口的 VPN。
			if err := s.client.ForceStopPackageChecked(apkPackage); err != nil {
				s.hub.Warn("关闭手机端 App 失败（%v）：手机可能仍挂着 VPN，"+
					"请在通知栏或 App 里手动断开", err)
			}
		} else {
			s.client.KillRoot(deviceAgentName)
		}
		s.client.RemoveReverse(s.port)
		s.cancel()
		// 同步关监听端口。只 cancel 的话端口要等 Serve 里那个 goroutine
		// 被调度到才释放，「停止后立刻再启动」会撞上「端口被占用」。
		if err := s.relay.Close(); err != nil {
			s.hub.Warn("关闭中继端口失败（%v）：端口可能仍被占用", err)
		}
	})
	return nil
}

// DeviceAgentLog 返回设备端程序的日志内容，便于界面展示设备侧的问题。
func (s *tunnelSession) DeviceAgentLog() string {
	out, err := s.client.Shell("tail", "-n", "40", deviceAgentLog)
	if err != nil {
		return ""
	}
	return out
}

func (s *tunnelSession) Stats() api.Stats {
	active, total, up, down, fail := s.relay.Stats()
	return api.Stats{
		Active:    active,
		Total:     total,
		BytesUp:   up,
		BytesDown: down,
		Failures:  fail,
	}
}

func (s *tunnelSession) Uptime() int64 { return int64(time.Since(s.started).Seconds()) }

func (s *tunnelSession) ProxyAddr() string { return "" }

func (s *tunnelSession) SOCKSAddr() string { return "" }

func (s *tunnelSession) PhoneProxy() string { return "" }

// LinkStatus 返回全隧道链路的健康状况。
//
// 与代理模式一样，检查结果由后台守护刷新并缓存，
// 界面刷新状态时不额外发起 adb 命令。
func (s *tunnelSession) LinkStatus() api.LinkStatus {
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	return s.linkStatus
}

// refreshLinkStatus 重新检查链路状况并更新缓存。
func (s *tunnelSession) refreshLinkStatus() api.LinkStatus {
	st := api.LinkStatus{CheckedAt: time.Now()}

	online := false
	list, _ := s.client.Devices()
	for _, d := range list {
		if d.Serial == s.client.Serial() && d.Ready() {
			online = true
			break
		}
	}
	st.DeviceOnline = online
	st.ReverseAlive = s.client.HasReverse(s.port)
	st.ProxyMatches = true

	switch {
	case !online:
		st.Message = "手机已断开，共享中断。重新插上数据线即可自动恢复。"
	case !st.ReverseAlive:
		st.Message = "adb 端口反转已失效，正在自动重建；此时手机会暂时断网。"
	default:
		st.OK = true
		st.Message = "链路正常，手机流量经电脑转发。"
	}

	s.linkMu.Lock()
	s.linkStatus = st
	s.linkChecked = time.Now()
	s.linkMu.Unlock()
	return st
}

// findDeviceAgent 找到与设备架构匹配的设备端程序。
//
// 产物由构建脚本生成，命名形如 rvtdev-arm64、rvtdev-arm、rvtdev-amd64。
func findDeviceAgent(abi string) (string, error) {
	arch := strings.ToLower(abi)
	switch {
	case strings.Contains(arch, "arm64") || strings.Contains(arch, "aarch64"):
		arch = "arm64"
	case strings.Contains(arch, "armeabi"):
		arch = "arm"
	case strings.Contains(arch, "x86_64"):
		arch = "amd64"
	default:
		return "", fmt.Errorf("无法识别的设备架构 %q，请手动指定设备端程序", abi)
	}

	name := deviceAgentName + "-" + arch
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		d := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(d, name),
			filepath.Join(d, "dist", name),
			filepath.Join(d, "..", "dist", name),
		)
	}
	candidates = append(candidates,
		filepath.Join("dist", name),
		filepath.Join("..", "dist", name),
	)

	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("找不到设备端程序 %s：请先构建（./build.sh device 或 build.ps1 device）", name)
}

// ------------------------------------------------------------------ 辅助

func toDeviceInfos(list []adb.Device) []api.DeviceInfo {
	out := make([]api.DeviceInfo, 0, len(list))
	for _, d := range list {
		out = append(out, api.DeviceInfo{
			Serial:  d.Serial,
			State:   d.State,
			Model:   d.Model,
			Android: d.Android,
			ABI:     d.ABI,
			Rooted:  d.Rooted,
			Ready:   d.Ready(),
		})
	}
	return out
}

func modeName(m api.Mode) string {
	switch m {
	case api.ModeTunnel:
		return "全隧道模式"
	case api.ModeProxy:
		return "代理模式"
	}
	return string(m)
}

// LocalIP 探测本机在局域网中的地址，供界面展示手动配置 SOCKS 时的参考值。
func LocalIP() string {
	conn, err := net.Dial("udp", "223.5.5.5:53")
	if err != nil {
		return ""
	}
	defer conn.Close()
	addr := conn.LocalAddr().(*net.UDPAddr)
	return addr.IP.String()
}
