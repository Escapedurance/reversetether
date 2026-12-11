package app

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Escapedurance/reversetether/internal/api"
	"github.com/Escapedurance/reversetether/internal/logs"
	"github.com/Escapedurance/reversetether/internal/netdns"
	"github.com/Escapedurance/reversetether/internal/protocol"
	"github.com/Escapedurance/reversetether/internal/relay"
)

// linkCheckTTL 是链路检查结果的缓存时长。
const linkCheckTTL = 2 * time.Second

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

// warnPhoneNetwork 提醒手机侧的前置条件：
//   - 私人 DNS 必须关闭，否则 Android 会自己加密查询，绕过中继；
//   - needPhysical 为真时还会检查物理网络：代理模式和 root 全隧道都依赖
//     它提供的网络状态/DNS，App 模式不依赖（VpnService 自己注册 VPN 网络）。
func (m *Manager) warnPhoneNetwork(client device, needPhysical bool) {
	if mode, err := client.Shell("settings", "get", "global", "private_dns_mode"); err == nil {
		mode = strings.TrimSpace(mode)
		// MIUI / 部分 ROM 未设置该项时返回字面量 "null"，含义就是「没开」。
		// 早期只排除了空串和 off，结果每次启动都误报一条「私人 DNS 当前为 null」，
		// 把真正需要注意的告警淹了。
		if mode != "" && mode != "off" && mode != "null" {
			m.hub.Warn("手机「私人 DNS」当前为 %s：请关闭它，否则 DNS 会绕过中继，"+
				"境外域名仍可能被污染或拦截。", mode)
		}
	}
	if !client.HasPhysicalNetwork() {
		if needPhysical {
			m.hub.Warn("手机当前没有物理网络（移动数据/WiFi 都关着）。部分 App 会因此提示「无网络」：" +
				"请开启移动数据或连接 WiFi；App 的实际流量仍会走 USB 隧道。")
			return
		}
		// App 模式下隧道不依赖物理网络，但「不发请求」是应用层的判断，
		// 中继救不了：游戏、系统更新、要求 WiFi/移动网络的服务会直接
		// 显示「无网络」。这里说明清楚，避免被当成程序坏了。
		m.hub.Info("手机当前没有物理网络（飞行模式 / 无 SIM / 未连 WiFi）：隧道仍然可用，" +
			"流量照常走 USB；但部分应用会自己判定「无网络」而不发请求。" +
			"遇到这类应用，给手机连任意 WiFi（可以是电脑热点，不需要能上网）即可。")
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

	// 若设备有 root，顺带清理可能残留的 rvtdev 与策略路由：
	// 否则高优先级策略路由会压过 VpnService 的 tun0，导致流量全部黑洞。
	if client.HasRoot() {
		if client.RootProcessRunning(deviceAgentName) {
			m.hub.Warn("检测到残留的 root 隧道进程，正在清理以免与 App 隧道争抢路由...")
			client.KillRoot(deviceAgentName)
			time.Sleep(rootStopGap)
		}
		client.CleanupRootRoutes(deviceTunName)
	}

	m.warnPhoneNetwork(client, false)

	if err := checkPortFree(cfg.Port); err != nil {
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
	srv.SetBlockedPort(m.getControlPort())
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

// tryAutoInstallAPK 在新手机尚未安装手机端 App 时，尝试使用本地自带的 rvt-tether.apk 自动安装。
func (m *Manager) tryAutoInstallAPK(client device) bool {
	apkPath, ok := findAPKFunc()
	if !ok {
		return false
	}
	m.hub.Info("设备未安装手机端 App，正在自动安装 %s ...", filepath.Base(apkPath))
	if err := client.InstallAPK(apkPath); err != nil {
		m.hub.Warn("自动安装手机端 App 失败（%v）：如手机弹出安装确认框请点击允许，或手动安装", err)
		return false
	}
	serial := client.Serial()
	m.mu.Lock()
	m.apkChecked[serial] = true
	m.apkInstalled[serial] = true
	m.mu.Unlock()
	m.hub.Info("手机端 App 自动安装成功")
	return true
}

func (m *Manager) startAPKMode(cfg api.Config) (session, error) {
	client, err := m.device(cfg.Serial)
	if err != nil {
		return nil, err
	}
	if err := client.WaitForDevice(cfg.WaitSec, func(msg string) { m.hub.Info("%s", msg) }); err != nil {
		return nil, err
	}
	m.warnPhoneNetwork(client, false)
	m.mu.Lock()
	m.selected = client.Serial()
	m.mu.Unlock()

	hasAPK := m.deviceHasAPK(client.Serial())
	if !hasAPK && !m.tryAutoInstallAPK(client) {
		return nil, fmt.Errorf("设备 %s 没有安装手机端 App（%s），且自动安装失败；"+
			"请先手动安装，或改用 Root 模式", client.Serial(), apkPackage)
	}
	m.hub.Info("使用 App 模式（VpnService）建立全隧道")
	return m.startAPK(client, cfg)
}

func (m *Manager) startRootMode(cfg api.Config) (session, error) {
	client, err := m.device(cfg.Serial)
	if err != nil {
		return nil, err
	}
	if err := client.WaitForDevice(cfg.WaitSec, func(msg string) { m.hub.Info("%s", msg) }); err != nil {
		return nil, err
	}
	m.warnPhoneNetwork(client, false)
	m.mu.Lock()
	m.selected = client.Serial()
	m.mu.Unlock()

	if !client.HasRoot() {
		return nil, fmt.Errorf("设备 %s 没有 Root 权限，无法使用 Root 模式；"+
			"请改用 App 模式", client.Serial())
	}
	if !client.HasPhysicalNetwork() {
		return nil, fmt.Errorf("手机当前没有物理网络（移动数据/WiFi 都关着）："+
			"Root 模式无法给系统下发 DNS，域名会全部解析失败。"+
			"请开启移动数据，或改用 App 模式（%s）", apkPackage)
	}
	return m.startRootTunnel(client, cfg)
}

func (m *Manager) startRootTunnel(client device, cfg api.Config) (session, error) {
	// 1. 清理可能冲突的系统代理、手机端 App VPN、以及上次残留的 rvtdev 与路由。
	if cur := client.GlobalProxy(); cur != "" {
		client.ClearGlobalProxy()
		m.hub.Info("已清除上次代理模式残留的系统代理 %s", cur)
	}
	if stopTunnelApp(m.hub, client, "切换为 root 全隧道，避免与 App 的 VPN 争抢路由") {
		time.Sleep(apkStopGap)
	}
	if client.RootProcessRunning(deviceAgentName) {
		client.KillRoot(deviceAgentName)
		time.Sleep(rootStopGap)
	}
	client.CleanupRootRoutes(deviceTunName)

	if err := checkPortFree(cfg.Port); err != nil {
		return nil, fmt.Errorf("隧道端口 %d 不可用: %w", cfg.Port, err)
	}

	// 找到与设备架构匹配的设备端程序。
	agentPath, err := findDeviceAgentFunc(client.Prop("ro.product.cpu.abi"))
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
	srv.SetBlockedPort(m.getControlPort())

	// 为本次 root 隧道会话生成一次性 256-bit 会话密钥并强制鉴权，
	// 防止本机或手机上的其他非法应用直连中继端口盗用网络。
	sessionKey, err := protocol.GenerateKey()
	if err != nil {
		cancel()
		client.RemoveReverse(cfg.Port)
		return nil, fmt.Errorf("生成隧道会话密钥失败: %w", err)
	}
	srv.SetAuthKey(sessionKey, true)
	// root 路径没走 VpnService，手机的 DNS 服务器由物理网络下发（运营商/路由器
	// 地址），电脑侧访问不到。让中继把所有 53 端口流量都改发电脑侧的上游 DNS，
	// 否则 DNS 全黑洞，表现就是"隧道通、网页打不开"。
	if dnsAddr == "" {
		m.hub.Warn("没有探测到可用的上游 DNS，手机的域名解析会失败；请在设置里填一个（如 223.5.5.5）")
	}
	srv.SetRewriteAllDNS(true)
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

	// 推送设备端程序并以 root 启动。
	remote := "/data/local/tmp/" + deviceAgentName
	if err := client.Push(agentPath, remote); err != nil {
		cancel()
		_ = srv.Close()
		client.RemoveReverse(cfg.Port)
		return nil, err
	}
	if err := client.Chmod(remote, "755"); err != nil {
		cancel()
		_ = srv.Close()
		client.RemoveReverse(cfg.Port)
		return nil, err
	}

	// 通过 0600 权限文件向设备端传递一次性密钥（rvtdev 读取后立即删除），避免命令行暴露。
	localKeyFile, err := os.CreateTemp("", "rvt-key-*")
	if err != nil {
		cancel()
		_ = srv.Close()
		client.RemoveReverse(cfg.Port)
		return nil, fmt.Errorf("创建临时密钥文件失败: %w", err)
	}
	localKeyPath := localKeyFile.Name()
	_ = localKeyFile.Chmod(0o600)
	_, writeErr := localKeyFile.WriteString(hex.EncodeToString(sessionKey))
	closeErr := localKeyFile.Close()
	defer os.Remove(localKeyPath)
	if writeErr != nil || closeErr != nil {
		cancel()
		_ = srv.Close()
		client.RemoveReverse(cfg.Port)
		return nil, fmt.Errorf("写入临时密钥文件失败")
	}
	if err := client.Push(localKeyPath, deviceAgentKeyFile); err != nil {
		cancel()
		_ = srv.Close()
		client.RemoveReverse(cfg.Port)
		return nil, fmt.Errorf("下发隧道密钥失败: %w", err)
	}
	if err := client.Chmod(deviceAgentKeyFile, "600"); err != nil {
		_, _ = client.Shell("rm", "-f", deviceAgentKeyFile)
		cancel()
		_ = srv.Close()
		client.RemoveReverse(cfg.Port)
		return nil, err
	}

	m.hub.Info("正在以 root 启动设备端程序（已启用 AES-256-GCM 加密认证）...")
	cmd := fmt.Sprintf(
		"%s -relay 127.0.0.1:%d -tun-ipv4 %s/24 -tun-ipv6 %s/64 -tun-name %s -key-file %s",
		remote, cfg.Port, tunIPv4, tunIPv6, deviceTunName, deviceAgentKeyFile)
	if out, err := client.StartRootBackground(cmd, deviceAgentLog); err != nil {
		_, _ = client.Shell("rm", "-f", deviceAgentKeyFile)
		cancel()
		_ = srv.Close()
		client.RemoveReverse(cfg.Port)
		return nil, fmt.Errorf("启动设备端程序失败: %s", strings.TrimSpace(out))
	}

	// 核验设备端进程是否真的存活：如果内核无 CONFIG_TUN、SELinux 拦截或架构不匹配，
	// 进程会在几百毫秒内退出，不能直接报"已启动"把用户蒙在鼓里。
	alive := false
	for i := 0; i < rootPollTries; i++ {
		time.Sleep(rootPollEvery)
		if client.RootProcessRunning(deviceAgentName) {
			alive = true
			break
		}
	}
	if !alive {
		devLog, _ := client.Shell("tail", "-n", "20", deviceAgentLog)
		client.CleanupRootRoutes(deviceTunName)
		cancel()
		_ = srv.Close()
		client.RemoveReverse(cfg.Port)
		detail := strings.TrimSpace(devLog)
		if detail != "" {
			return nil, fmt.Errorf("设备端 root 隧道启动后立即退出: %s", detail)
		}
		return nil, fmt.Errorf("设备端 root 隧道启动后未存活（可能被 SELinux 拦截或内核未启用 tun）")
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

	m.hub.Info("全隧道已启动（root 模式），中继监听 127.0.0.1:%d，上游 DNS %s", cfg.Port, dnsAddr)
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
			time.Sleep(rootStopGap)
			// 兜底撤销策略路由与网卡：即便 rvtdev 没来得及处理 SIGTERM，也不留路由残留。
			s.client.CleanupRootRoutes(deviceTunName)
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

	agentAlive := true
	if online {
		if s.apk {
			agentAlive = s.client.APKRunning(apkPackage)
		} else {
			agentAlive = s.client.RootProcessRunning(deviceAgentName)
		}
	}

	switch {
	case !online:
		st.Message = "手机已断开，共享中断。重新插上数据线即可自动恢复。"
	case !st.ReverseAlive:
		st.Message = "adb 端口反转已失效，正在自动重建；此时手机会暂时断网。"
	case !agentAlive && s.apk:
		st.Message = "手机端 App 进程已退出，请点击「停止」后重新启动共享。"
	case !agentAlive:
		st.Message = "设备端 root 隧道进程已退出，请点击「停止」后重新启动共享。"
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
			filepath.Join(d, "构建设备端", name),
			filepath.Join(d, "..", "构建设备端", name),
		)
	}
	candidates = append(candidates,
		filepath.Join("dist", name),
		filepath.Join("..", "dist", name),
		filepath.Join("构建设备端", name),
		filepath.Join("..", "构建设备端", name),
	)

	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("找不到设备端程序 %s：请先构建（./build.sh device 或 build.ps1 device）", name)
}

// findAPKFile 在程序同级目录与常见构建目录中查找随包分发的 rvt-tether.apk。
func findAPKFile() (string, bool) {
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		d := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(d, apkFileName),
			filepath.Join(d, "构建设备端", apkFileName),
			filepath.Join(d, "..", "构建设备端", apkFileName),
			filepath.Join(d, "dist", apkFileName),
			filepath.Join(d, "..", "dist", apkFileName),
		)
	}
	candidates = append(candidates,
		filepath.Join("构建设备端", apkFileName),
		filepath.Join("..", "构建设备端", apkFileName),
		filepath.Join("dist", apkFileName),
		filepath.Join("..", "dist", apkFileName),
	)
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, true
		}
	}
	return "", false
}

