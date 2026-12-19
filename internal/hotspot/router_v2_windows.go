//go:build windows

package hotspot

import (
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"
)

const (
	fwHostShieldTCPName    = "RvtHotspotShield_BlockHostMgmt_TCP"
	fwHostShieldUDPName    = "RvtHotspotShield_BlockHostMgmt_UDP"
	fwGuestIsolateTCPName  = "RvtHotspotShield_GuestIsolate_TCP"
	fwGuestIsolateUDPName  = "RvtHotspotShield_GuestIsolate_UDP"
	hostShieldMgmtTCPPorts = "135,139,445,3389,5985,5986"
	hostShieldMgmtUDPPorts = "137,138"
	watchdogTickInterval   = 5 * time.Second
)

type routerV2Controller struct {
	mu           sync.Mutex
	security     SecurityConfig
	startedAt    time.Time
	health       string // "healthy" | "healing" | "degraded" | "idle"
	healCount    int
	lastHealNote string
	watchStop    chan struct{}
	watchDone    chan struct{}
	appliedSub   string
}

var globalRouterV2 = &routerV2Controller{
	security: SecurityConfig{
		HostShield:       true,
		GuestIsolation:   false,
		EncryptedDNS:     true,
		RebindingDefense: true,
	},
	health: "idle",
}

func currentSecurityConfig() SecurityConfig {
	globalRouterV2.mu.Lock()
	cfg := globalRouterV2.security
	globalRouterV2.mu.Unlock()
	return cfg
}

// ConfigureSecurity 实时配置自研路由 v2 的零信任安全加固项：
//   - HostShield（默认开启）：阻断热点客户端访问电脑高危管理端口（SMB 445 / RDP 3389 / NetBIOS / WinRM）
//   - GuestIsolation（可选）：阻断热点客户端访问主机除 DHCP/DNS/代理外的其他本机服务端口，防止访客/IoT 横向探测
//   - EncryptedDNS（默认开启）：启用 DNS-over-TLS（TLS 1.3 加密上游 + 持久连接复用 + 自动容灾）
//   - RebindingDefense（默认开启）：拦截公网域名解析出私网/回环 IP 的 DNS Rebinding 攻击
func ConfigureSecurity(cfg SecurityConfig) (RouterTelemetry, error) {
	globalRouterV2.mu.Lock()
	globalRouterV2.security = cfg
	sub := globalRouterV2.appliedSub
	globalRouterV2.mu.Unlock()

	// 实时热更新智能 DNS 引擎的 DoT 与防重绑定开关（普通权限下也生效）。
	applyRouterSecurityToDNS(cfg.EncryptedDNS, cfg.RebindingDefense)

	// 若当前处于管理员运行态且有活跃热点子网，立即同步防火墙防护规则。
	if sub != "" && IsAdmin() {
		if err := applySecurityFirewallRules(sub, cfg); err != nil {
			return RouterTelemetryState(), err
		}
	}
	return RouterTelemetryState(), nil
}

func applySecurityFirewallRules(subnetCIDR string, cfg SecurityConfig) error {
	if !IsAdmin() || strings.TrimSpace(subnetCIDR) == "" {
		return nil
	}
	return withCOM(func() error {
		policy, err := coCreate(&clsidNetFwPolicy2, &iidNetFwPolicy2)
		if err != nil {
			return err
		}
		defer policy.release()
		var rules *comObj
		hr, _, _ := syscallN(policy.vtbl[18], uintptr(unsafe.Pointer(policy)), uintptr(unsafe.Pointer(&rules)))
		if err := hresultErr("INetFwPolicy2.get_Rules", hr); err != nil {
			return err
		}
		defer rules.release()

		// 先清理旧规则，确保幂等更新。
		for _, n := range []string{fwHostShieldTCPName, fwHostShieldUDPName, fwGuestIsolateTCPName, fwGuestIsolateUDPName} {
			_ = removeFWRule(rules, n)
		}

		fwMu.Lock()
		delete(ownedFWRules, fwHostShieldTCPName)
		delete(ownedFWRules, fwHostShieldUDPName)
		delete(ownedFWRules, fwGuestIsolateTCPName)
		delete(ownedFWRules, fwGuestIsolateUDPName)
		fwMu.Unlock()

		if cfg.HostShield {
			if err := addFWRule(rules, fwRuleSpec{
				name:        fwHostShieldTCPName,
				description: "主机防护：阻断热点设备访问本机 SMB/RDP/WinRM 等高危端口（反向网络共享）",
				direction:   netFwRuleDirIn,
				action:      netFwActionBlock,
				protocol:    netFwProtocolTCP,
				localPorts:  hostShieldMgmtTCPPorts,
				remoteAddrs: subnetCIDR,
			}); err != nil {
				return err
			}
			if err := addFWRule(rules, fwRuleSpec{
				name:        fwHostShieldUDPName,
				description: "主机防护：阻断热点设备访问本机 NetBIOS 端口（反向网络共享）",
				direction:   netFwRuleDirIn,
				action:      netFwActionBlock,
				protocol:    netFwProtocolUDP,
				localPorts:  hostShieldMgmtUDPPorts,
				remoteAddrs: subnetCIDR,
			}); err != nil {
				return err
			}
			fwMu.Lock()
			ownedFWRules[fwHostShieldTCPName] = true
			ownedFWRules[fwHostShieldUDPName] = true
			fwMu.Unlock()
		}

		if cfg.GuestIsolation {
			// 访客隔离：阻断热点客户端探测电脑非必需 TCP/UDP 服务端口（避开 DNS 53、DHCP 67 及当前代理桥接端口）。
			tcpRange := buildGuestIsolatedTCPRange()
			if err := addFWRule(rules, fwRuleSpec{
				name:        fwGuestIsolateTCPName,
				description: "访客隔离：阻断热点设备访问本机非必需 TCP 端口（反向网络共享）",
				direction:   netFwRuleDirIn,
				action:      netFwActionBlock,
				protocol:    netFwProtocolTCP,
				localPorts:  tcpRange,
				remoteAddrs: subnetCIDR,
			}); err != nil {
				return err
			}
			if err := addFWRule(rules, fwRuleSpec{
				name:        fwGuestIsolateUDPName,
				description: "访客隔离：阻断热点设备访问本机非必需 UDP 端口（反向网络共享）",
				direction:   netFwRuleDirIn,
				action:      netFwActionBlock,
				protocol:    netFwProtocolUDP,
				localPorts:  "1-52,54-66,68-65535",
				remoteAddrs: subnetCIDR,
			}); err != nil {
				return err
			}
			fwMu.Lock()
			ownedFWRules[fwGuestIsolateTCPName] = true
			ownedFWRules[fwGuestIsolateUDPName] = true
			fwMu.Unlock()
		}
		return nil
	})
}

func buildGuestIsolatedTCPRange() string {
	// 始终保留 DNS TCP 53；若开启代理桥接则保留代理端口。
	allowed := []int{53}
	if st := ProxyBridgeState(); st.Running && st.Port > 0 && st.Port <= 65535 {
		allowed = append(allowed, st.Port)
	}
	return buildPortBlockRanges(allowed)
}

// buildPortBlockRanges 计算除 allowed 之外的 [1..65535] 阻断端口区间字符串（Windows Firewall COM 格式）。
func buildPortBlockRanges(allowed []int) string {
	uniq := make(map[int]bool, len(allowed))
	var sorted []int
	for _, p := range allowed {
		if p >= 1 && p <= 65535 && !uniq[p] {
			uniq[p] = true
			sorted = append(sorted, p)
		}
	}
	sort.Ints(sorted)
	var ranges []string
	cur := 1
	for _, p := range sorted {
		if p > cur {
			if p-1 == cur {
				ranges = append(ranges, fmt.Sprintf("%d", cur))
			} else {
				ranges = append(ranges, fmt.Sprintf("%d-%d", cur, p-1))
			}
		}
		cur = p + 1
	}
	if cur <= 65535 {
		if cur == 65535 {
			ranges = append(ranges, "65535")
		} else {
			ranges = append(ranges, fmt.Sprintf("%d-65535", cur))
		}
	}
	return strings.Join(ranges, ",")
}

func cleanupSecurityFirewallRules() {
	globalRouterV2.mu.Lock()
	globalRouterV2.appliedSub = ""
	globalRouterV2.mu.Unlock()

	if !IsAdmin() {
		return
	}
	_ = withCOM(func() error {
		policy, err := coCreate(&clsidNetFwPolicy2, &iidNetFwPolicy2)
		if err != nil {
			return err
		}
		defer policy.release()
		var rules *comObj
		hr, _, _ := syscallN(policy.vtbl[18], uintptr(unsafe.Pointer(policy)), uintptr(unsafe.Pointer(&rules)))
		if int32(hr) < 0 || rules == nil {
			return nil
		}
		defer rules.release()
		for _, n := range []string{fwHostShieldTCPName, fwHostShieldUDPName, fwGuestIsolateTCPName, fwGuestIsolateUDPName} {
			_ = removeFWRule(rules, n)
		}
		return nil
	})
	fwMu.Lock()
	delete(ownedFWRules, fwHostShieldTCPName)
	delete(ownedFWRules, fwHostShieldUDPName)
	delete(ownedFWRules, fwGuestIsolateTCPName)
	delete(ownedFWRules, fwGuestIsolateUDPName)
	fwMu.Unlock()
}

// startRouterWatchdog 启动自研路由 v2 自愈守护协程：
//   - 实时感知上行网卡变更（拔插网线、切换 Wi-Fi、开关 Clash TUN / Tailscale），自动补齐 IPv4 转发、刷新 DNS 与自适应 MTU
//   - 定期核验虚拟网卡网关 IP 与 WinNAT 规则，休眠唤醒后异常自动在数秒内无感自愈
//   - 自动套用主机安全防护（HostShield）与访客隔离（GuestIsolation）策略
func startRouterWatchdog(ifIndex uint32, gatewayIP string) {
	stopRouterWatchdog()

	subnet := subnetFromGateway(gatewayIP)
	cfg := currentSecurityConfig()
	if IsAdmin() {
		_ = applySecurityFirewallRules(subnet, cfg)
	}

	stopCh := make(chan struct{})
	doneCh := make(chan struct{})

	globalRouterV2.mu.Lock()
	globalRouterV2.startedAt = time.Now()
	globalRouterV2.health = "healthy"
	globalRouterV2.healCount = 0
	globalRouterV2.lastHealNote = ""
	globalRouterV2.watchStop = stopCh
	globalRouterV2.watchDone = doneCh
	globalRouterV2.appliedSub = subnet
	globalRouterV2.mu.Unlock()

	go runRouterWatchdogLoop(ifIndex, gatewayIP, stopCh, doneCh)
}

func stopRouterWatchdog() {
	globalRouterV2.mu.Lock()
	stopCh := globalRouterV2.watchStop
	doneCh := globalRouterV2.watchDone
	globalRouterV2.watchStop = nil
	globalRouterV2.watchDone = nil
	globalRouterV2.startedAt = time.Time{}
	globalRouterV2.health = "idle"
	globalRouterV2.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-time.After(2 * time.Second):
		}
	}
	cleanupSecurityFirewallRules()
}

func upstreamTopologyFingerprint(hotspotIfIndex uint32) string {
	adapters := listWindowsAdapters()
	var parts []string
	for _, a := range adapters {
		if !a.operUp || a.ifIndex == 0 || a.ifIndex == hotspotIfIndex {
			continue
		}
		for _, ipStr := range a.ipv4s {
			ip := net.ParseIP(ipStr).To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			parts = append(parts, fmt.Sprintf("%d:%s", a.ifIndex, ipStr))
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, "|")
}

func runRouterWatchdogLoop(ifIndex uint32, gatewayIP string, stopCh <-chan struct{}, doneCh chan<- struct{}) {
	defer close(doneCh)
	lastTopo := upstreamTopologyFingerprint(ifIndex)
	ticker := time.NewTicker(watchdogTickInterval)
	defer ticker.Stop()

	tickNum := 0
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			tickNum++
			if !IsAdmin() {
				continue
			}

			// 1. 检测上行网络拓扑变化（例如切换以太网/Wi-Fi/Tailscale/Clash TUN）：秒级补齐转发与自适应 MTU。
			curTopo := upstreamTopologyFingerprint(ifIndex)
			if curTopo != lastTopo {
				lastTopo = curTopo
				_ = ensureAllRoutingForwarding(ifIndex)
				refreshRouterUpstreamAdapters(ifIndex)
			}

			// 2. 检测热点虚拟网卡网关 IP 是否丢失，或是否被系统 SharedAccess 偷偷回塞了 192.168.137.1 冲突地址。
			gwPresent := false
			hasConflictIP := false
			for _, a := range listWindowsAdapters() {
				if a.ifIndex == ifIndex {
					for _, ip := range a.ipv4s {
						if ip == gatewayIP {
							gwPresent = true
						} else if isConflictingHotspotIP(ip, gatewayIP) {
							hasConflictIP = true
						}
					}
					break
				}
			}
			if hasConflictIP {
				isolateConflictingICS(ifIndex, gatewayIP)
				noteRouterHeal("检测到冲突的 ICS 残留地址（192.168.137.x），已自动隔离清理")
			}
			if !gwPresent {
				noteRouterHeal("虚拟网卡网关 IP 丢失，已自动重建")
				if err := setInterfaceStaticIPv4(ifIndex, gatewayIP, defaultSelfRouterPrefix); err == nil {
					waitStaticGatewayBindable(ifIndex, gatewayIP, 3*time.Second)
					_ = ensureAllRoutingForwarding(ifIndex)
				}
			}

			// 3. 每 15 秒巡检一次 WinNAT 与转发状态，防止休眠唤醒后 NAT 被系统清理。
			if tickNum%3 == 0 {
				if natMode, _, _ := currentNATInfo(); natMode != "winnat" {
					if mode, err := ensureSelfRouterNAT(ifIndex, gatewayIP); err == nil && mode == "winnat" {
						noteRouterHeal("检测到 WinNAT 未就绪，已自动恢复内核 NAT")
					}
				} else if !isWinNATActiveForGateway(gatewayIP) {
					if mode, err := ensureSelfRouterNAT(ifIndex, gatewayIP); err == nil && mode == "winnat" {
						noteRouterHeal("休眠/系统重置清除了 NAT 规则，已自动重建 WinNAT")
					} else {
						setRouterHealth("degraded", "WinNAT 规则异常，正在等待重试")
					}
				} else {
					setRouterHealth("healthy", "")
				}
			}
		}
	}
}

func isWinNATActiveForGateway(gatewayIP string) bool {
	active := false
	_ = withWMIStandardCimv2(func(services *comObj) error {
		entries, err := listWinNATEntries(services)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if cidrContainsGateway(e.prefix, gatewayIP) {
				active = true
				return nil
			}
		}
		return nil
	})
	return active
}

func noteRouterHeal(reason string) {
	globalRouterV2.mu.Lock()
	globalRouterV2.healCount++
	globalRouterV2.health = "healthy"
	globalRouterV2.lastHealNote = reason
	globalRouterV2.mu.Unlock()
}

func setRouterHealth(health, note string) {
	globalRouterV2.mu.Lock()
	globalRouterV2.health = health
	if note != "" {
		globalRouterV2.lastHealNote = note
	}
	globalRouterV2.mu.Unlock()
}

// RouterTelemetryState 返回自研虚拟路由 v2 的完整性能、稳定性与安全遥测快照。
func RouterTelemetryState() RouterTelemetry {
	globalRouterV2.mu.Lock()
	sec := globalRouterV2.security
	health := globalRouterV2.health
	healCount := globalRouterV2.healCount
	lastHeal := globalRouterV2.lastHealNote
	startedAt := globalRouterV2.startedAt
	globalRouterV2.mu.Unlock()

	var uptime int64
	if !startedAt.IsZero() {
		uptime = int64(time.Since(startedAt).Seconds())
		if uptime < 0 {
			uptime = 0
		}
	}
	dnsM := routerDNSMetrics()
	return RouterTelemetry{
		Version:          "v2",
		Health:           health,
		UptimeSecs:       uptime,
		HealCount:        healCount,
		LastHealNote:     lastHeal,
		MTU:              int(routerCurrentMTU()),
		DNSCacheHits:     dnsM.CacheHits,
		DNSAvgLatencyMs:  dnsM.AvgLatencyMs,
		DNSDoTActive:     dnsM.DoTActive,
		RebindingBlocked: dnsM.RebindingBlocked,
		Security:         sec,
	}
}
