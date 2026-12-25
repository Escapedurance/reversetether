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
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/Escapedurance/reversetether/internal/adb"
	"github.com/Escapedurance/reversetether/internal/api"
	"github.com/Escapedurance/reversetether/internal/logs"
)

const (
	// Version 是应用版本号。
	Version = "2.1.0"

	// DefaultTunnelPort 是隧道端口。
	DefaultTunnelPort = 31416
	// legacyProxyPort 是旧版代理模式的默认端口，仅用于启动时兜底清理手机上残留的系统代理。
	legacyProxyPort = 31418
	// DefaultWaitSec 是等待设备接入的默认秒数。
	DefaultWaitSec = 30

	// tunIPv4 是手机侧虚拟网卡的 IPv4 地址。
	tunIPv4 = "10.66.0.1"

	// apkPackage 是手机端 App 的包名。
	//
	// 它用 VpnService 建 tun，实现不依赖 root 的全量接管：
	// 所有 App、所有协议（含 UDP/QUIC）都走电脑，手机飞行模式也能上网。
	apkPackage = "com.rvt.tether"
	// apkFileName 是本地自带的手机端安装包文件名，用于新手机自动安装。
	apkFileName = "rvt-tether.apk"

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

	findAPKFunc = findAPKFile
)

// Manager 管理共享会话的生命周期。
type Manager struct {
	hub *logs.Hub

	mu         sync.Mutex
	cfg        api.Config
	running    bool
	starting   bool
	manualStop bool
	lastErr    string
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

	// attachments 缓存每台设备的附件版本检查结果（键为设备序列号）。
	attachments map[string]api.AttachmentsState

	// 速率采样用的上一次累计值。
	lastBytesUp   int64
	lastBytesDown int64
	lastSample    time.Time
	lastUpSpeed   int64
	lastDownSpeed int64

	// adbWarnAt 是上一次因「找不到 adb / adb 调用失败」写日志的时间，
	// 用于节流：刷新是每 8 秒一次，不节流会把日志面板刷满。
	adbWarnAt time.Time

	controlPort int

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

// SetControlPort 记录桌面界面服务的监听端口，供代理与中继拦截手机侧的越权回连。
func (m *Manager) SetControlPort(port int) {
	m.mu.Lock()
	m.controlPort = port
	m.mu.Unlock()
}

func (m *Manager) getControlPort() int {
	m.mu.Lock()
	p := m.controlPort
	m.mu.Unlock()
	return p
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
		attachments:     map[string]api.AttachmentsState{},
		cfg: api.Config{
			Mode:      api.ModeAPK,
			Port:      DefaultTunnelPort,
			DNS:       "",
			WaitSec:   DefaultWaitSec,
			RouteMode: api.RouteSmart,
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

// SetConfig 更新配置；若会话正在运行，支持即时同步逐流 Trace 开关。
func (m *Manager) SetConfig(cfg api.Config) {
	m.mu.Lock()
	m.cfg = cfg
	sess := m.session
	m.mu.Unlock()
	if tr, ok := sess.(interface{ SetTrace(bool) }); ok {
		tr.SetTrace(cfg.Trace)
	}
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

	// 设备列表一变，很可能换机或重插过，App 安装状态与属性重试计数都要重置。
	if changed {
		m.mu.Lock()
		m.apkChecked = map[string]bool{}
		m.detailTries = map[string]int{}
		m.attachments = map[string]api.AttachmentsState{}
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
	// 「设备列表里有设备」和「未检测到设备」，用户根本没法操作。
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

	for _, d := range list {
		if d.Ready() {
			m.ensureAttachmentsChecked(d)
		}
	}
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
		autoConn := m.cfg.AutoConnect && !m.running && !m.starting && !m.manualStop
		cfg := m.cfg
		selected := m.selected
		m.mu.Unlock()

		if autoConn {
			hasReady := false
			for _, d := range list {
				if d.Ready() && (cfg.Serial == "" || d.Serial == cfg.Serial) {
					hasReady = true
					break
				}
			}
			if hasReady {
				req := configToStartRequest(cfg)
				if req.Serial == "" {
					req.Serial = selected
				}
				m.hub.Info("检测到设备已就绪，按「插线自动连接」设置自动启动共享")
				go func() { _ = m.Start(req) }()
			}
		}
		return list
	}

	m.mu.Lock()
	// 设备拔出后重置手动停止标记，下次重新插线可再次触发自动连接。
	if listErr == nil && len(list) == 0 {
		m.manualStop = false
	}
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

// ForceRefreshDevices 清空「未安装/属性/root」缓存后重新枚举设备列表。
// 供界面「刷新」按钮显式触发：手机刚重启、刚授予 root 权限或刚装好手机端 App 时，
// 点一下刷新即可立刻重新探测并识别。
func (m *Manager) ForceRefreshDevices() []adb.Device {
	m.mu.Lock()
	for serial, installed := range m.apkInstalled {
		if !installed {
			delete(m.apkChecked, serial)
		}
	}
	m.detailTries = map[string]int{}
	m.attachments = map[string]api.AttachmentsState{}
	// 清空已缓存的设备详情列表，使 RefreshDevices 重新执行 Snapshot（含 HasRoot）。
	m.devices = nil
	m.mu.Unlock()
	return m.RefreshDevices()
}

// deviceHasAPK 返回设备上是否装有手机端 App。
//
// 缓存命中「已安装」时直接复用；但缓存为「未安装」时必须现场再查一次：
// 手机刚重启或刚换线时，首次后台轮询可能撞上 PackageManager 尚未就绪或
// adb 通道抖动而误判为未安装，用户也可能刚刚装好 App。
func (m *Manager) deviceHasAPK(serial string) bool {
	m.mu.Lock()
	if m.apkChecked[serial] && m.apkInstalled[serial] {
		m.mu.Unlock()
		return true
	}
	m.mu.Unlock()

	dc, err := m.device(serial)
	if err != nil {
		return false
	}
	installed := dc.HasPackage(apkPackage)

	m.mu.Lock()
	m.apkChecked[serial] = true
	m.apkInstalled[serial] = installed
	m.mu.Unlock()
	return installed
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

// AvailableModes 返回 App 模式与 Root 模式在当前环境下的可用性与原因。
func (m *Manager) AvailableModes() []api.ModeInfo {
	infos := []api.ModeInfo{
		{
			ID:        api.ModeAPK,
			Name:      "App 模式（免 Root）",
			Summary:   "通过手机端 VpnService App 建立全隧道，所有 App 与 UDP/QUIC 流量全部走电脑，飞行模式可用，无需 Root。",
			Available: false,
		},
	}

	if _, err := adb.FindAdb(); err != nil {
		infos[0].Unavailable = err.Error()
		return infos
	}

	devices := m.Devices()
	readyCount := 0
	_, hasLocalAPK := findAPKFunc()
	for _, d := range devices {
		if !d.Ready() {
			continue
		}
		readyCount++
		if m.cachedHasAPK(d.Serial) || hasLocalAPK {
			infos[0].Available = true
			infos[0].Unavailable = ""
		}
	}

	if !infos[0].Available {
		switch {
		case len(devices) == 0:
			infos[0].Unavailable = "未检测到设备，请先用 USB 连接手机并开启 USB 调试"
		case readyCount == 0:
			infos[0].Unavailable = "设备尚未就绪（未授权或 offline），请在手机上允许 USB 调试"
		default:
			infos[0].Unavailable = "设备未安装手机端 App，且本地未找到 rvt-tether.apk"
		}
	}

	return infos
}

// normalizeStartRequest 把请求补齐成一份可直接执行的配置。
func normalizeStartRequest(req api.StartRequest) api.Config {
	mode := req.Mode
	if mode == "" {
		mode = api.ModeAPK
	}
	rm := req.RouteMode
	if rm != api.RouteProxy && rm != api.RouteDirect {
		rm = api.RouteSmart
	}
	cfg := api.Config{
		Mode:          mode,
		Port:          req.Port,
		DNS:           req.DNS,
		WaitSec:       req.WaitSec,
		Serial:        req.Serial,
		RouteMode:     rm,
		ProxyAddr:     req.ProxyAddr,
		UDPDirect:     req.UDPDirect,
		AllowQUIC:     req.AllowQUIC,
		DirectDomains: req.DirectDomains,
		ProxyDomains:  req.ProxyDomains,
		AutoConnect:   req.AutoConnect,
		Trace:         req.Trace,
	}
	if cfg.Port <= 0 {
		cfg.Port = DefaultTunnelPort
	}
	if cfg.WaitSec < 0 {
		cfg.WaitSec = 0
	}
	return cfg
}

func configToStartRequest(cfg api.Config) api.StartRequest {
	return api.StartRequest{
		Mode:          cfg.Mode,
		Port:          cfg.Port,
		DNS:           cfg.DNS,
		WaitSec:       cfg.WaitSec,
		Serial:        cfg.Serial,
		RouteMode:     cfg.RouteMode,
		ProxyAddr:     cfg.ProxyAddr,
		UDPDirect:     cfg.UDPDirect,
		AllowQUIC:     cfg.AllowQUIC,
		DirectDomains: cfg.DirectDomains,
		ProxyDomains:  cfg.ProxyDomains,
		AutoConnect:   cfg.AutoConnect,
		Trace:         cfg.Trace,
	}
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
	case api.ModeAPK:
		sess, err = m.startAPKMode(cfg)
	default:
		err = fmt.Errorf("未知模式 %q（仅支持 apk）", cfg.Mode)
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
	m.manualStop = false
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
	m.manualStop = true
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

	// 只认旧版代理模式可能写过的值，避免清掉用户自己的代理设置。
	stale := map[string]bool{
		fmt.Sprintf("127.0.0.1:%d", legacyProxyPort):   true,
		fmt.Sprintf("127.0.0.1:%d", legacyProxyPort+1): true,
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
		Attachments:   m.cachedAttachments(cfg.Serial),
	}

	if sess != nil {
		stats := sess.Stats()
		// 速率必须在这里按两次采样的字节差计算：会话自己只维护累计值，
		// 之前漏了这一步，界面的上/下行速率永远是 0，看起来就像"没有流量"。
		stats.UpSpeed, stats.DownSpeed = m.computeSpeed(stats.BytesUp, stats.BytesDown)
		state.Stats = stats
		state.UptimeSecs = sess.Uptime()
		state.LinkStatus = sess.LinkStatus()
		if rs, ok := sess.(interface{ RelayStatus() *api.RelayStatus }); ok {
			state.RelayStatus = rs.RelayStatus()
		}
	}
	_ = started

	// 找出当前选中的设备。
	for i := range state.Devices {
		if state.Devices[i].Serial == cfg.Serial {
			d := state.Devices[i]
			state.Device = &d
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
			Ready:   d.Ready(),
		})
	}
	return out
}

func modeName(m api.Mode) string {
	if m == api.ModeAPK {
		return "App 模式"
	}
	return string(m)
}

func checkPortFree(port int) error {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return fmt.Errorf("端口 %d 已被占用", port)
	}
	_ = ln.Close()
	return nil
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
