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
	started    time.Time
	session    session
	devices    []adb.Device
	selected   string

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
	return api.StartRequest(cfg)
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
