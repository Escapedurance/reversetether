package hotspot

import (
	"sync"
	"sync/atomic"
)

// Manager 显式封装热点与虚拟路由生命周期，替代调用方直接依赖包级全局变量与裸函数。
// 支持在非管理员主进程下通过独立提权辅助进程（Helper）代理特权网络操作，实现最小权限隔离。
type Manager struct {
	owned atomic.Bool

	helperMu sync.RWMutex
	helper   *helperClient
}

// NewManager 创建热点管理器，并注入本机上游代理探测回调。
func NewManager(upstreamDetector func() string) *Manager {
	if upstreamDetector != nil {
		UpstreamDetector = upstreamDetector
	}
	return &Manager{}
}

func (m *Manager) activeHelper() *helperClient {
	m.helperMu.RLock()
	h := m.helper
	m.helperMu.RUnlock()
	return h
}

func (m *Manager) attachHelper(h *helperClient) {
	m.helperMu.Lock()
	old := m.helper
	m.helper = h
	m.helperMu.Unlock()
	if old != nil && old != h {
		old.Shutdown()
	}
}

func (m *Manager) clearHelper(h *helperClient) {
	m.helperMu.Lock()
	if m.helper == h {
		m.helper = nil
	}
	m.helperMu.Unlock()
}

func (m *Manager) detachHelper() *helperClient {
	m.helperMu.Lock()
	h := m.helper
	m.helper = nil
	m.helperMu.Unlock()
	return h
}

func (m *Manager) IsAdmin() bool {
	if IsAdmin() {
		return true
	}
	if h := m.activeHelper(); h != nil {
		if ok, err := h.Ping(); err == nil && ok {
			return true
		} else if err != nil {
			m.clearHelper(h)
		}
	}
	return false
}

// ElevateSelf 保留旧版整进程提权接口以维持兼容；桌面主进程推荐使用 ElevateHelper。
func (m *Manager) ElevateSelf() error { return ElevateSelf() }

// ElevateHelper 通过 UAC 启动仅承载热点的独立提权辅助进程，主进程（WebView2/WebAPI/ADB/中继）
// 保持非管理员权限运行，不重启窗口也不中断当前 USB 反向共享。
func (m *Manager) ElevateHelper() error {
	if m.IsAdmin() {
		return nil
	}
	client, err := spawnElevatedHelper()
	if err != nil {
		return err
	}
	m.attachHelper(client)
	return nil
}

func (m *Manager) Query() (Status, error) {
	if h := m.activeHelper(); h != nil {
		return helperCall[struct{}, Status](h, "query", struct{}{})
	}
	return Query()
}

func (m *Manager) SaveConfig(cfg Config) (Status, error) {
	if h := m.activeHelper(); h != nil {
		return helperCall[Config, Status](h, "saveConfig", cfg)
	}
	return SaveConfig(cfg)
}

func (m *Manager) Start(cfg Config) (Status, error) {
	if h := m.activeHelper(); h != nil {
		st, err := helperCall[Config, Status](h, "start", cfg)
		if err == nil && st.Running {
			m.owned.Store(true)
		}
		return st, err
	}
	st, err := Start(cfg)
	if err == nil && st.Running {
		m.owned.Store(true)
	}
	return st, err
}

func (m *Manager) Stop() (Status, error) {
	m.owned.Store(false)
	if h := m.activeHelper(); h != nil {
		return helperCall[struct{}, Status](h, "stop", struct{}{})
	}
	return Stop()
}

func (m *Manager) SetClientBlocked(mac, ip string, blocked bool) error {
	if h := m.activeHelper(); h != nil {
		_, err := helperCall[helperClientBlockReq, struct{}](h, "setClientBlocked", helperClientBlockReq{
			MAC: mac, IP: ip, Blocked: blocked,
		})
		return err
	}
	return SetClientBlocked(mac, ip, blocked)
}

func (m *Manager) StartWired(publicGUID, privateGUID string) (WiredRouterStatus, error) {
	if h := m.activeHelper(); h != nil {
		return helperCall[helperWiredStartReq, WiredRouterStatus](h, "startWired", helperWiredStartReq{
			PublicGUID: publicGUID, PrivateGUID: privateGUID,
		})
	}
	return StartWired(publicGUID, privateGUID)
}

func (m *Manager) StopWired() (WiredRouterStatus, error) {
	if h := m.activeHelper(); h != nil {
		return helperCall[struct{}, WiredRouterStatus](h, "stopWired", struct{}{})
	}
	return StopWired()
}

func (m *Manager) ConfigureProxyBridge(cfg ProxyBridgeConfig) (ProxyBridgeStatus, error) {
	if h := m.activeHelper(); h != nil {
		return helperCall[ProxyBridgeConfig, ProxyBridgeStatus](h, "configureProxyBridge", cfg)
	}
	return ConfigureProxyBridge(cfg)
}

func (m *Manager) ConfigureDNSProtection(cfg DNSProtectionConfig) (DNSProtectionStatus, error) {
	if h := m.activeHelper(); h != nil {
		return helperCall[DNSProtectionConfig, DNSProtectionStatus](h, "configureDNSProtection", cfg)
	}
	return ConfigureDNSProtection(cfg)
}

func (m *Manager) ConfigureSecurity(cfg SecurityConfig) (RouterTelemetry, error) {
	if h := m.activeHelper(); h != nil {
		return helperCall[SecurityConfig, RouterTelemetry](h, "configureSecurity", cfg)
	}
	return ConfigureSecurity(cfg)
}

// Shutdown 在进程退出时统一清理策略与资源；若挂载了提权辅助进程则通知其清理并退出。
func (m *Manager) Shutdown() {
	if h := m.detachHelper(); h != nil {
		m.owned.Store(false)
		h.Shutdown()
		return
	}
	Shutdown(m.owned.Swap(false))
}

// ShutdownWithoutStop 仅清理代理桥接/DNS/防火墙等附属策略，保留当前正在运行的热点（如 UAC 提权交接时）。
func (m *Manager) ShutdownWithoutStop() {
	Shutdown(false)
}
