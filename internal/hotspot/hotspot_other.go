//go:build !windows

package hotspot

func IsAdmin() bool                               { return false }
func ElevateSelf() error                          { return ErrUnsupported }
func Query() (Status, error)                      { return Status{}, ErrUnsupported }
func Start(Config) (Status, error)                { return Status{}, ErrUnsupported }
func SaveConfig(Config) (Status, error)           { return Status{}, ErrUnsupported }
func Stop() (Status, error)                       { return Status{}, ErrUnsupported }
func SetClientBlocked(string, string, bool) error { return ErrUnsupported }
func StartWired(string, string) (WiredRouterStatus, error) {
	return WiredRouterStatus{}, ErrUnsupported
}
func StopWired() (WiredRouterStatus, error) { return WiredRouterStatus{}, ErrUnsupported }
func ConfigureDNSProtection(DNSProtectionConfig) (DNSProtectionStatus, error) {
	return DNSProtectionStatus{}, ErrUnsupported
}
func DNSProtectionState() DNSProtectionStatus { return DNSProtectionStatus{} }
func ConfigureSecurity(SecurityConfig) (RouterTelemetry, error) {
	return RouterTelemetry{}, ErrUnsupported
}
func RouterTelemetryState() RouterTelemetry            { return RouterTelemetry{} }
func CleanupDNS()                                      {}
func CleanupFirewallRules()                            {}
func ReconcileStaleFirewallRules()                     {}
func CleanupWired()                                    {}
func Shutdown(bool)                                    { CleanupProxyBridge() }
func detectHotspotGatewayIP() string                   { return "" }
func ensureInboundPortAllow(string, string, int) error { return ErrUnsupported }
func removeInboundPortAllow(string, string, int) error { return nil }
