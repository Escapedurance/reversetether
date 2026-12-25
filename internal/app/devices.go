package app

import (
	"fmt"
	"time"

	"github.com/Escapedurance/reversetether/internal/adb"
	"github.com/Escapedurance/reversetether/internal/api"
	"github.com/Escapedurance/reversetether/internal/logs"
)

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
