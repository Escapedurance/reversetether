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

// tunnelSession 是 App 全隧道模式的会话。
type tunnelSession struct {
	hub     *logs.Hub
	relay   *relay.Server
	client  device
	port    int
	cancel  context.CancelFunc
	stop    chan struct{}
	stopOne sync.Once
	started time.Time
	apk     bool

	linkMu     sync.Mutex
	linkStatus api.LinkStatus
}

// warnPhoneNetwork 检查并提醒手机侧可能影响联网的配置。
func (m *Manager) warnPhoneNetwork(client device) {
	if mode, err := client.Shell("settings", "get", "global", "private_dns_mode"); err == nil {
		mode = strings.TrimSpace(mode)
		if mode != "" && mode != "off" && mode != "null" {
			m.hub.Warn("手机「私人 DNS」当前为 %s：请关闭它，否则 DNS 会绕过中继，"+
				"境外域名仍可能被污染或拦截。", mode)
		}
	}
	if !client.HasPhysicalNetwork() {
		m.hub.Info("手机当前没有物理网络（飞行模式 / 无 SIM / 未连 WiFi）：隧道仍然可用，" +
			"流量照常走 USB；部分应用可能自行判定「无网络」而不发请求。")
	}
}

// attachRelayUpstream 按配置给中继接上本机代理，并注册运行期补接的回调。
func (m *Manager) attachRelayUpstream(srv *relay.Server, cfg api.Config) {
	if cfg.RouteMode == api.RouteDirect || os.Getenv("RVT_NO_UPSTREAM") != "" {
		m.hub.Info("当前为纯直连模式，所有手机流量直接经电脑网卡出网")
		return
	}
	customProxy := strings.TrimSpace(cfg.ProxyAddr)
	if customProxy != "" {
		srv.SetUpstream(customProxy)
		srv.SetDoTDNS(cleanDoTAddr, cleanDoTName)
		m.hub.Info("中继使用手动指定代理 %s（分流：%s），DNS 走 DoT (%s)",
			relay.SanitizeUpstreamAddr(customProxy), routeModeLabel(cfg.RouteMode), cleanDoTName)
		srv.SetUpstreamChecker(verifyHTTPProxy)
		return
	}
	if up := DetectUpstream(); up != "" {
		srv.SetUpstream(up)
		srv.SetDoTDNS(cleanDoTAddr, cleanDoTName)
		m.hub.Info("中继将经本机代理 %s 访问外网（分流：%s），DNS 走 DoT (%s)",
			up, routeModeLabel(cfg.RouteMode), cleanDoTName)
	} else {
		m.hub.Warn("暂时没检测到本机代理（Clash / V2Ray 等）：先按直连处理，境外站点可能超时；" +
			"中继每 30 秒复查一次，代理起来后会自动接上，不用重启共享")
	}
	srv.SetUpstreamProbe(DetectUpstream)
	srv.SetUpstreamAttached(func(string) {
		srv.SetDoTDNS(cleanDoTAddr, cleanDoTName)
		m.hub.Info("DNS 已切换到 DoT (%s)：境外域名不再经过本地明文 DNS", cleanDoTName)
	})
	srv.SetUpstreamChecker(verifyHTTPProxy)
}

func routeModeLabel(m api.RouteMode) string {
	switch m {
	case api.RouteProxy:
		return "全局代理"
	case api.RouteDirect:
		return "纯直连"
	default:
		return "智能分流"
	}
}

func (m *Manager) startAPK(client device, cfg api.Config) (session, error) {
	if cur := client.GlobalProxy(); cur != "" {
		client.ClearGlobalProxy()
		m.hub.Info("已清除上次代理模式残留的系统代理 %s", cur)
	}

	if client.APKRunning(apkPackage) {
		client.ForceStopPackage(apkPackage)
		m.hub.Info("已关闭残留的手机端 App，准备重新建立隧道")
		time.Sleep(apkStopGap)
	}

	if err := checkPortFree(cfg.Port); err != nil {
		return nil, fmt.Errorf("隧道端口 %d 不可用: %w", cfg.Port, err)
	}

	dnsAddr := cfg.DNS
	if dnsAddr == "" {
		dnsAddr = netdns.Detect()
	}

	if err := client.Reverse(cfg.Port); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	srv := relay.NewServerWithOptions(relay.Options{
		UpstreamDNS:   dnsAddr,
		TunIP:         tunIPv4,
		Verbose:       true,
		Trace:         cfg.Trace || os.Getenv("RVT_TRACE") != "",
		UDPDirect:     cfg.UDPDirect || os.Getenv("RVT_UDP_DIRECT") != "",
		AllowQUIC:     cfg.AllowQUIC || os.Getenv("RVT_ALLOW_QUIC") != "",
		EnableIPv6:    cfg.EnableIPv6 || os.Getenv("RVT_ENABLE_IPV6") == "1",
		BlockLoopback: os.Getenv("RVT_ALLOW_LOOPBACK") != "1",
		RouteMode:     string(cfg.RouteMode),
		DirectDomains: cfg.DirectDomains,
		ProxyDomains:  cfg.ProxyDomains,
		Hub:           m.hub,
	})
	srv.SetBlockedPort(m.getControlPort())
	sessionKey, err := protocol.GenerateKey()
	if err != nil {
		cancel()
		client.RemoveReverse(cfg.Port)
		return nil, fmt.Errorf("生成隧道会话密钥失败: %w", err)
	}
	// 默认强制启用 RVTS (AES-256-GCM) 双向认证，仅当显式设置 RVT_ALLOW_PLAIN=1 时允许旧版明文降级。
	requireAuth := os.Getenv("RVT_ALLOW_PLAIN") != "1"
	srv.SetAuthKey(sessionKey, requireAuth)
	sessionKeyHex := hex.EncodeToString(sessionKey)
	m.attachRelayUpstream(srv, cfg)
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
	var (
		launchOut string
		launchErr error
	)
	if optLauncher, ok := client.(interface {
		LaunchTetherAppWithOptions(pkg string, port int, dns string, keyHex string, enableIPv6 bool, bypassApps string) (string, error)
	}); ok {
		launchOut, launchErr = optLauncher.LaunchTetherAppWithOptions(
			apkPackage, cfg.Port, dnsAddr, sessionKeyHex, cfg.EnableIPv6, cfg.BypassApps,
		)
	} else {
		launchOut, launchErr = client.LaunchTetherApp(apkPackage, cfg.Port, dnsAddr, sessionKeyHex)
	}
	if launchErr != nil {
		cancel()
		if srvErr := <-errCh; srvErr != nil {
			m.hub.Warn("停止中继时返回错误: %v", srvErr)
		}
		client.RemoveReverse(cfg.Port)
		return nil, fmt.Errorf("启动手机端 App 失败: %s", strings.TrimSpace(launchOut))
	}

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

	initLink := api.LinkStatus{
		OK:           running,
		DeviceOnline: true,
		ReverseAlive: true,
		Message:      "全隧道正常，手机流量正经由电脑转发。",
		CheckedAt:    time.Now(),
	}
	if !running {
		initLink.Message = "等待手机端 App 启动：如手机弹出 VPN 授权窗口，请点击「确定」。"
	}

	sess := &tunnelSession{
		hub:        m.hub,
		relay:      srv,
		client:     client,
		port:       cfg.Port,
		cancel:     cancel,
		stop:       make(chan struct{}),
		apk:        true,
		started:    time.Now(),
		linkStatus: initLink,
	}
	go sess.watchReverse()

	authMode := "RVTS 强制 AES-256-GCM 双向认证（外层加密复用，设 RVT_ALLOW_PLAIN=1 可兼容旧版明文 APK）"
	if !requireAuth {
		authMode = "RVTS 兼容模式（已通过 RVT_ALLOW_PLAIN=1 允许明文连接）"
	}
	m.hub.Info("全隧道已启动（手机端 App 模式），中继监听 127.0.0.1:%d，上游 DNS %s，安全模式：%s", cfg.Port, dnsAddr, authMode)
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
	m.warnPhoneNetwork(client)
	m.mu.Lock()
	m.selected = client.Serial()
	m.mu.Unlock()

	hasAPK := m.deviceHasAPK(client.Serial())
	if !hasAPK {
		if !m.tryAutoInstallAPK(client) {
			return nil, fmt.Errorf("设备 %s 没有安装手机端 App（%s），且自动安装失败；"+
				"请先手动安装 %s", client.Serial(), apkPackage, apkFileName)
		}
		m.CheckAttachments(client.Serial())
	} else {
		m.ensureAPKUpToDate(client)
	}
	m.hub.Info("使用 App 模式（VpnService）建立全隧道")
	return m.startAPK(client, cfg)
}

// reverseWatchInterval 是端口反转与链路状态巡检间隔。
// 过密会在满载传输时与 adb reverse 竞争 USB/adb 通道，10 秒兼顾自愈速度与吞吐稳定。
const reverseWatchInterval = 10 * time.Second

// watchReverse 持续监控端口反转，失效时自动重建。
func (s *tunnelSession) watchReverse() {
	ticker := time.NewTicker(reverseWatchInterval)
	defer ticker.Stop()

	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			reverseAlive := s.client.HasReverse(s.port)
			if !reverseAlive {
				s.hub.Warn("检测到 adb 端口反转失效，正在重建...")
				if err := s.client.Reverse(s.port); err != nil {
					s.refreshLinkStatusWithReverse(false)
					continue
				}
				reverseAlive = true
				s.hub.Info("端口反转已重建")
			}
			s.refreshLinkStatusWithReverse(reverseAlive)
		}
	}
}

func (s *tunnelSession) Stop() error {
	s.stopOne.Do(func() {
		close(s.stop)
		if err := s.client.ForceStopPackageChecked(apkPackage); err != nil {
			s.hub.Warn("关闭手机端 App 失败（%v）：手机可能仍挂着 VPN，"+
				"请在通知栏或 App 里手动断开", err)
		}
		s.client.RemoveReverse(s.port)
		s.cancel()
		if err := s.relay.Close(); err != nil {
			s.hub.Warn("关闭中继端口失败（%v）：端口可能仍被占用", err)
		}
	})
	return nil
}

func (s *tunnelSession) Stats() api.Stats {
	active, total, up, down, fail := s.relay.Stats()
	tcpActive, udpActive := s.relay.ProtocolActive()
	return api.Stats{
		Active:    active,
		Total:     total,
		BytesUp:   up,
		BytesDown: down,
		Failures:  fail,
		TCPActive: tcpActive,
		UDPActive: udpActive,
	}
}

func (s *tunnelSession) Uptime() int64 { return int64(time.Since(s.started).Seconds()) }

func (s *tunnelSession) Port() int { return s.port }

func (s *tunnelSession) Serial() string {
	if s.client == nil {
		return ""
	}
	return s.client.Serial()
}

func (s *tunnelSession) LinkStatus() api.LinkStatus {
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	return s.linkStatus
}

func (s *tunnelSession) RelayStatus() *api.RelayStatus {
	if s.relay == nil {
		return nil
	}
	st := s.relay.SnapshotState()
	rm := api.RouteMode(st.RouteMode)
	if rm == "" {
		rm = api.RouteSmart
	}
	return &api.RelayStatus{
		RouteMode:  rm,
		Upstream:   st.Upstream,
		UDPMode:    st.UDPMode,
		DoTEnabled: st.DoTAddr != "",
		DoTAddr:    st.DoTAddr,
		AllowQUIC:  st.AllowQUIC,
		EnableIPv6: st.EnableIPv6,
		Trace:      st.Trace,
	}
}

func (s *tunnelSession) SetTrace(on bool) {
	if s.relay != nil {
		s.relay.SetTrace(on)
	}
}

func (s *tunnelSession) refreshLinkStatusWithReverse(reverseAlive bool) api.LinkStatus {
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
	st.ReverseAlive = reverseAlive

	agentAlive := true
	if online {
		agentAlive = s.client.APKRunning(apkPackage)
	}

	switch {
	case !online:
		st.Message = "手机已断开，共享中断。重新插上数据线即可自动恢复。"
	case !st.ReverseAlive:
		st.Message = "adb 端口反转已失效，正在自动重建；此时手机会暂时断网。"
	case !agentAlive:
		st.Message = "手机端 App 进程已退出，请点击「断开共享」后重新连接。"
	default:
		st.OK = true
		st.Message = "全隧道正常，手机流量正经由电脑转发。"
	}

	s.linkMu.Lock()
	s.linkStatus = st
	s.linkMu.Unlock()
	return st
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
