package hotspot

import "sync/atomic"

// Manager 显式封装热点与虚拟路由生命周期，替代调用方直接依赖包级全局变量与裸函数。
type Manager struct {
	owned atomic.Bool
}

// NewManager 创建热点管理器，并注入本机上游代理探测回调。
func NewManager(upstreamDetector func() string) *Manager {
	if upstreamDetector != nil {
		UpstreamDetector = upstreamDetector
	}
	return &Manager{}
}

func (m *Manager) IsAdmin() bool      { return IsAdmin() }
func (m *Manager) ElevateSelf() error { return ElevateSelf() }

func (m *Manager) Query() (Status, error) { return Query() }

func (m *Manager) SaveConfig(cfg Config) (Status, error) { return SaveConfig(cfg) }

func (m *Manager) Start(cfg Config) (Status, error) {
	st, err := Start(cfg)
	if err == nil && st.Running {
		m.owned.Store(true)
	}
	return st, err
}

func (m *Manager) Stop() (Status, error) {
	m.owned.Store(false)
	return Stop()
}

func (m *Manager) SetClientBlocked(mac, ip string, blocked bool) error {
	return SetClientBlocked(mac, ip, blocked)
}

func (m *Manager) StartWired(publicGUID, privateGUID string) (WiredRouterStatus, error) {
	return StartWired(publicGUID, privateGUID)
}

func (m *Manager) StopWired() (WiredRouterStatus, error) {
	return StopWired()
}

func (m *Manager) ConfigureProxyBridge(cfg ProxyBridgeConfig) (ProxyBridgeStatus, error) {
	return ConfigureProxyBridge(cfg)
}

func (m *Manager) ConfigureDNSProtection(cfg DNSProtectionConfig) (DNSProtectionStatus, error) {
	return ConfigureDNSProtection(cfg)
}

func (m *Manager) ConfigureSecurity(cfg SecurityConfig) (RouterTelemetry, error) {
	return ConfigureSecurity(cfg)
}

// Shutdown 在进程退出时统一清理策略与资源；仅停止由本 Manager 启动的热点。
func (m *Manager) Shutdown() {
	Shutdown(m.owned.Swap(false))
}

// ShutdownWithoutStop 仅清理代理桥接/DNS/防火墙等附属策略，保留当前正在运行的热点（如 UAC 提权交接时）。
func (m *Manager) ShutdownWithoutStop() {
	Shutdown(false)
}
