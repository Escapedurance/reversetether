//go:build windows

package hotspot

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winIPProtoIP = 0
	winIPPktInfo = 19 // ws2ipdef.h: IP_PKTINFO
	winSoReUse   = syscall.SO_REUSEADDR
	winSoBcast   = syscall.SO_BROADCAST
)

var (
	procInitIpInterfaceEntry = modIphlpapi.NewProc("InitializeIpInterfaceEntry")
	procGetIpInterfaceEntry  = modIphlpapi.NewProc("GetIpInterfaceEntry")
	procSetIpInterfaceEntry  = modIphlpapi.NewProc("SetIpInterfaceEntry")
	procGetBestInterface     = modIphlpapi.NewProc("GetBestInterface")
)

// mibIpInterfaceRow 严格对照 Windows SDK 10.0.26100.0 netioapi.h 中的 MIB_IPINTERFACE_ROW（168 字节）。
type mibIpInterfaceRow struct {
	Family                               uint16
	_                                    [6]byte
	InterfaceLuid                        uint64
	InterfaceIndex                       uint32
	MaxReassemblySize                    uint32
	InterfaceIdentifier                  uint64
	MinRouterAdvertisementInterval       uint32
	MaxRouterAdvertisementInterval       uint32
	AdvertisingEnabled                   uint8
	ForwardingEnabled                    uint8
	WeakHostSend                         uint8
	WeakHostReceive                      uint8
	UseAutomaticMetric                   uint8
	UseNeighborUnreachabilityDetection   uint8
	ManagedAddressConfigurationSupported uint8
	OtherStatefulConfigurationSupported  uint8
	AdvertiseDefaultRoute                uint8
	_                                    [3]byte
	RouterDiscoveryBehavior              int32
	DadTransmits                         uint32
	BaseReachableTime                    uint32
	RetransmitTime                       uint32
	PathMtuDiscoveryTimeout              uint32
	LinkLocalAddressBehavior             int32
	LinkLocalAddressTimeout              uint32
	ZoneIndices                          [16]uint32
	SitePrefixLength                     uint32
	Metric                               uint32
	NlMtu                                uint32
	Connected                            uint8
	SupportsWakeUpPatterns               uint8
	SupportsNeighborDiscovery            uint8
	SupportsRouterDiscovery              uint8
	ReachableTime                        uint32
	TransmitOffload                      uint8
	ReceiveOffload                       uint8
	DisableDefaultRoutes                 uint8
	_                                    uint8
}

// wsaCmsgHdr 对应 ws2def.h 中的 WSACMSGHDR（64 位 16 字节，32 位 12 字节）。
type wsaCmsgHdr struct {
	Len   uintptr
	Level int32
	Type  int32
}

// parseIPv4PktInfoIfIndex 从 WSARecvMsg / ReadMsgUDP 返回的控制消息中提取 IP_PKTINFO 的入站接口索引。
func parseIPv4PktInfoIfIndex(oob []byte) (uint32, bool) {
	hdrSize := unsafe.Sizeof(wsaCmsgHdr{})
	align := unsafe.Sizeof(uintptr(0))
	alignUp := func(n uintptr) uintptr {
		return (n + align - 1) &^ (align - 1)
	}
	dataOff := alignUp(hdrSize)

	for off := uintptr(0); off+hdrSize <= uintptr(len(oob)); {
		hdr := (*wsaCmsgHdr)(unsafe.Pointer(&oob[off]))
		if hdr.Len < hdrSize || off+hdr.Len > uintptr(len(oob)) {
			break
		}
		if hdr.Level == winIPProtoIP && hdr.Type == winIPPktInfo {
			// IN_PKTINFO = { IN_ADDR ipi_addr (4B), ULONG ipi_ifindex (4B) }
			if off+dataOff+8 <= uintptr(len(oob)) {
				ifIdx := binary.LittleEndian.Uint32(oob[off+dataOff+4 : off+dataOff+8])
				return ifIdx, true
			}
		}
		step := alignUp(hdr.Len)
		if step == 0 {
			break
		}
		off += step
	}
	return 0, false
}

// ensureInterfaceIPv4Forwarding 在管理员权限下确保热点虚拟网卡开启 IPv4 转发，
// 修复部分 Windows 11 版本（如 26H2）SharedAccess 只开了公网侧转发却漏开私网侧转发的问题。
func ensureInterfaceIPv4Forwarding(ifIndex uint32) error {
	if !IsAdmin() || ifIndex == 0 {
		return nil
	}
	if err := procGetIpInterfaceEntry.Find(); err != nil {
		return err
	}
	if err := procSetIpInterfaceEntry.Find(); err != nil {
		return err
	}
	var row mibIpInterfaceRow
	if err := procInitIpInterfaceEntry.Find(); err == nil {
		_, _, _ = procInitIpInterfaceEntry.Call(uintptr(unsafe.Pointer(&row)))
	}
	row.Family = windows.AF_INET
	row.InterfaceIndex = ifIndex
	ret, _, _ := procGetIpInterfaceEntry.Call(uintptr(unsafe.Pointer(&row)))
	if ret != 0 {
		return syscall.Errno(ret)
	}
	if row.ForwardingEnabled != 0 {
		return nil
	}
	row.ForwardingEnabled = 1
	// SetIpInterfaceEntry 要求 SitePrefixLength 在 IPv4 下 <= 32（通常置 0 交由系统保持）。
	if row.SitePrefixLength > 32 {
		row.SitePrefixLength = 0
	}
	ret, _, _ = procSetIpInterfaceEntry.Call(uintptr(unsafe.Pointer(&row)))
	if ret != 0 {
		return syscall.Errno(ret)
	}
	return nil
}

// detectOptimalUpstreamMTU 探测当前默认出海路由（或用户选定来源网卡）的实际 MTU（1280–1500），
// 通过 DHCP Option 26 下发给手机，避免共享 Tailscale / WireGuard / Clash TUN 时出现 PMTU 黑洞卡顿。
func detectOptimalUpstreamMTU(hotspotIfIndex uint32) uint16 {
	var targetIdx uint32
	if err := procGetBestInterface.Find(); err == nil {
		// 1.1.1.1 (0x01010101) 用于查询默认 0.0.0.0/0 出口网卡索引。
		var bestIdx uint32
		if ret, _, _ := procGetBestInterface.Call(0x01010101, uintptr(unsafe.Pointer(&bestIdx))); ret == 0 && bestIdx != 0 && bestIdx != hotspotIfIndex {
			targetIdx = bestIdx
		}
	}

	flags := uint32(windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_DNS_SERVER)
	size := uint32(32 * 1024)
	buf := make([]byte, size)
	for attempt := 0; attempt < 3; attempt++ {
		err := windows.GetAdaptersAddresses(windows.AF_INET, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			buf = make([]byte, size)
			continue
		}
		if err != nil {
			return dhcpDefaultMTU
		}
		break
	}

	selGUID := getSelectedSourceID()
	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		if aa.OperStatus != windows.IfOperStatusUp || aa.IfIndex == hotspotIfIndex {
			continue
		}
		guid := normalizeGUIDString(windows.BytePtrToString(aa.AdapterName))
		if selGUID != "" && guid == selGUID && aa.Mtu >= dhcpMinMTU && aa.Mtu <= dhcpDefaultMTU {
			return uint16(aa.Mtu)
		}
		if targetIdx != 0 && aa.IfIndex == targetIdx && aa.Mtu >= dhcpMinMTU && aa.Mtu <= dhcpDefaultMTU {
			return uint16(aa.Mtu)
		}
	}
	return dhcpDefaultMTU
}

// detectHostUpstreamDNS 读取本机活跃联网网卡的 IPv4 DNS，作为应急 DHCP/DNS 的上游解析器。
func detectHostUpstreamDNS(excludeGW string) []net.IP {
	flags := uint32(windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_UNICAST)
	size := uint32(32 * 1024)
	buf := make([]byte, size)
	for attempt := 0; attempt < 3; attempt++ {
		err := windows.GetAdaptersAddresses(windows.AF_INET, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			buf = make([]byte, size)
			continue
		}
		if err != nil {
			buf = nil
			break
		}
		break
	}
	seen := make(map[string]bool)
	var out []net.IP
	if len(buf) > 0 {
		for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
			if aa.OperStatus != windows.IfOperStatusUp {
				continue
			}
			for dns := aa.FirstDnsServerAddress; dns != nil; dns = dns.Next {
				if dns.Address.Sockaddr == nil || dns.Address.Sockaddr.Addr.Family != windows.AF_INET {
					continue
				}
				sa := (*windows.RawSockaddrInet4)(unsafe.Pointer(dns.Address.Sockaddr))
				ip := net.IPv4(sa.Addr[0], sa.Addr[1], sa.Addr[2], sa.Addr[3]).To4()
				s := ip.String()
				if ip.IsLoopback() || ip.IsUnspecified() || s == excludeGW || strings.HasPrefix(s, "192.168.137.") || seen[s] {
					continue
				}
				seen[s] = true
				out = append(out, ip)
				if len(out) >= 2 {
					return out
				}
			}
		}
	}
	if len(out) == 0 {
		out = append(out, net.IPv4(223, 5, 5, 5).To4(), net.IPv4(119, 29, 29, 29).To4())
	} else {
		// 附加可靠的国内/国际公共 DNS 作为容灾备用，防止 Tailscale MagicDNS 等单点上游超时导致手机无网。
		for _, fb := range []net.IP{net.IPv4(223, 5, 5, 5).To4(), net.IPv4(119, 29, 29, 29).To4(), net.IPv4(1, 1, 1, 1).To4()} {
			if !seen[fb.String()] {
				seen[fb.String()] = true
				out = append(out, fb)
			}
		}
	}
	return out
}

// readARPTableForIfIndex 仅读取指定热点网卡的 IPv4 ARP 缓存表，过滤掉组播/广播地址。
func readARPTableForIfIndex(wantIfIndex uint32) map[string]string {
	res := make(map[string]string)
	if wantIfIndex == 0 {
		return res
	}
	var size uint32
	_, _, _ = procGetIpNetTable.Call(0, uintptr(unsafe.Pointer(&size)), 0)
	if size < 4 || size > 4*1024*1024 {
		return res
	}
	buf := make([]byte, size)
	ret, _, _ := procGetIpNetTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0)
	if ret != 0 {
		return res
	}
	num := binary.LittleEndian.Uint32(buf[0:4])
	const rowSize = 24
	for i := uint32(0); i < num; i++ {
		off := 4 + int(i)*rowSize
		if off+rowSize > len(buf) {
			break
		}
		ifIdx := binary.LittleEndian.Uint32(buf[off : off+4])
		physLen := binary.LittleEndian.Uint32(buf[off+4 : off+8])
		dwType := binary.LittleEndian.Uint32(buf[off+20 : off+24])
		if ifIdx != wantIfIndex || physLen != 6 || (dwType != 3 && dwType != 4) {
			continue
		}
		ip := net.IPv4(buf[off+16], buf[off+17], buf[off+18], buf[off+19]).To4()
		if ip == nil || ip.IsMulticast() || ip[3] == 255 || ip[3] == 0 {
			continue
		}
		mac := fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X",
			buf[off+8], buf[off+9], buf[off+10], buf[off+11], buf[off+12], buf[off+13])
		if mac == "FF:FF:FF:FF:FF:FF" || mac == "00:00:00:00:00:00" {
			continue
		}
		res[mac] = ip.String()
	}
	return res
}

type fallbackDHCPService struct {
	mu          sync.Mutex
	active      bool
	ifIndex     uint32
	gatewayIP   string
	firewallOK  bool
	lastErr     string
	engine      *dhcpEngine
	unicastConn *net.UDPConn
	bcastConn   *net.UDPConn
	dnsSrv      *adBlockServer
	closed      chan struct{}
}

var globalFallbackDHCP = &fallbackDHCPService{}

func listenUDPControlled(addr string, reuse, bcast, pktInfo bool) (*net.UDPConn, error) {
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var sockErr error
			err := c.Control(func(fd uintptr) {
				h := syscall.Handle(fd)
				if reuse {
					if e := syscall.SetsockoptInt(h, syscall.SOL_SOCKET, winSoReUse, 1); e != nil {
						sockErr = e
						return
					}
				}
				if bcast {
					if e := syscall.SetsockoptInt(h, syscall.SOL_SOCKET, winSoBcast, 1); e != nil {
						sockErr = e
						return
					}
				}
				if pktInfo {
					if e := syscall.SetsockoptInt(h, winIPProtoIP, winIPPktInfo, 1); e != nil {
						sockErr = e
						return
					}
				}
			})
			if err != nil {
				return err
			}
			return sockErr
		},
	}
	pc, err := lc.ListenPacket(context.Background(), "udp4", addr)
	if err != nil {
		return nil, err
	}
	return pc.(*net.UDPConn), nil
}

// ensureFallbackDHCP 检测 Windows 原生 SharedAccess 是否正常监听热点网关 UDP 67。
// 若系统已正常监听，则不介入；若系统未监听（如部分 Windows 11 版本 ICS DHCP/NAT 静默失效），
// 则自动启动自研 DHCP + 多上游 DNS + WinNAT 路由引擎彻底接管。
func ensureFallbackDHCP(ifIndex uint32, gatewayIP string) {
	_ = startRouterServices(ifIndex, gatewayIP, false)
}

// startRouterServices 启动热点路由器核心的 DHCP 与多上游容灾 DNS/去广告服务。
// forceOwn=true 表示由自研 SoftAP 主动接管（不探测 SharedAccess）；
// forceOwn=false 表示仅在系统 SharedAccess 未监听 UDP 67 时介入自愈，并自动补齐 WinNAT。
func startRouterServices(ifIndex uint32, gatewayIP string, forceOwn bool) error {
	gw := net.ParseIP(strings.TrimSpace(gatewayIP)).To4()
	if ifIndex == 0 || gw == nil || gw.IsLinkLocalUnicast() {
		return fmt.Errorf("无效的热点网关地址: %q", gatewayIP)
	}
	gwStr := gw.String()

	globalFallbackDHCP.mu.Lock()
	if globalFallbackDHCP.active && globalFallbackDHCP.ifIndex == ifIndex && globalFallbackDHCP.gatewayIP == gwStr {
		needAdminFix := !globalFallbackDHCP.firewallOK && IsAdmin()
		globalFallbackDHCP.mu.Unlock()
		if needAdminFix {
			applyFallbackAdminFixes(ifIndex, gwStr)
		}
		return nil
	}
	globalFallbackDHCP.mu.Unlock()

	if !forceOwn {
		// 先用无 SO_REUSEADDR 的试探绑定检查 gw:67 是否已有系统 SharedAccess 监听。
		probe, err := net.ListenUDP("udp4", &net.UDPAddr{IP: gw, Port: 67})
		if err != nil {
			globalFallbackDHCP.mu.Lock()
			globalFallbackDHCP.lastErr = "probe: " + err.Error()
			globalFallbackDHCP.mu.Unlock()
			return nil
		}
		_ = probe.Close()
	}

	// 确认需要接管：按先清理旧实例再启动新实例的顺序，避免端口冲突。
	CleanupFallbackDHCP()

	// 计算 DNS 转发器的上游列表与去广告/DoT/防重绑定开关。
	upIPs := detectHostUpstreamDNS(gwStr)
	dnsUpstreams, adBlockOn := desiredRouterDNSConfig(upIPs)
	secCfg := currentSecurityConfig()

	var dnsSrv *adBlockServer
	var offeredDNS []net.IP
	if probeDNS, dErr := net.ListenUDP("udp4", &net.UDPAddr{IP: gw, Port: 53}); dErr == nil {
		_ = probeDNS.Close()
		if s, sErr := newSmartDNSServer(net.JoinHostPort(gwStr, "53"), dnsUpstreams, adBlockOn, secCfg.EncryptedDNS, secCfg.RebindingDefense); sErr == nil {
			dnsSrv = s
			offeredDNS = append(offeredDNS, gw)
		}
	} else {
		offeredDNS = append(offeredDNS, gw)
	}
	// 当未开启去广告且没有本地 DNS 监听时才追加公共上游 DNS，避免手机绕过内置去广告服务器。
	if dnsSrv == nil || !adBlockOn {
		for i, u := range upIPs {
			if i >= 2 {
				break
			}
			offeredDNS = append(offeredDNS, u)
		}
	}

	// 打开双套接字：
	// 1. unicastConn 绑定到 gw:67（SO_REUSEADDR + SO_BROADCAST），用于回复报文与接收单播续约。
	// 2. bcastConn 绑定到 0.0.0.0:67（SO_REUSEADDR + SO_BROADCAST + IP_PKTINFO），接收 255.255.255.255:67 广播并按 ipi_ifindex 严格过滤，绝不干扰主 LAN。
	unicastConn, err := listenUDPControlled(net.JoinHostPort(gwStr, "67"), true, true, false)
	if err != nil {
		if dnsSrv != nil {
			dnsSrv.close()
		}
		globalFallbackDHCP.mu.Lock()
		globalFallbackDHCP.lastErr = "unicast: " + err.Error()
		globalFallbackDHCP.mu.Unlock()
		return fmt.Errorf("监听热点 DHCP 单播端口 %s:67 失败: %w", gwStr, err)
	}
	bcastConn, err := listenUDPControlled("0.0.0.0:67", true, true, true)
	if err != nil {
		_ = unicastConn.Close()
		if dnsSrv != nil {
			dnsSrv.close()
		}
		globalFallbackDHCP.mu.Lock()
		globalFallbackDHCP.lastErr = "bcast: " + err.Error()
		globalFallbackDHCP.mu.Unlock()
		return fmt.Errorf("监听热点 DHCP 广播端口 0.0.0.0:67 失败: %w", err)
	}

	fwOK := false
	if IsAdmin() {
		// 若是系统热点应急接管路径，先停止半残 SharedAccess 并清理冲突地址，
		// 再补齐双侧 IPv4 转发与 WinNAT 内核 NAT，避免双 NAT 打架导致速率暴跌。
		if !forceOwn {
			isolateConflictingICS(ifIndex, gwStr)
			_, _ = ensureSelfRouterNAT(ifIndex, gwStr)
		} else {
			_ = ensureAllRoutingForwarding(ifIndex)
		}
		subnetScope := "LocalSubnet," + subnetFromGateway(gwStr)
		if err := ensureInboundPortAllowScope("FallbackDHCP", "UDP", 67, ""); err == nil {
			fwOK = true
		}
		if dnsSrv != nil {
			_ = ensureInboundPortAllowScope("FallbackDNS", "UDP", 53, subnetScope)
			_ = ensureInboundPortAllowScope("FallbackDNS", "TCP", 53, subnetScope)
		}
		_ = ensureInboundICMPAllow("RouterICMP", subnetScope)
	}

	eng := newDHCPEngine(gw, offeredDNS)
	eng.setMTU(detectOptimalUpstreamMTU(ifIndex))
	closed := make(chan struct{})

	globalFallbackDHCP.mu.Lock()
	globalFallbackDHCP.active = true
	globalFallbackDHCP.ifIndex = ifIndex
	globalFallbackDHCP.gatewayIP = gwStr
	globalFallbackDHCP.firewallOK = fwOK
	globalFallbackDHCP.engine = eng
	globalFallbackDHCP.unicastConn = unicastConn
	globalFallbackDHCP.bcastConn = bcastConn
	globalFallbackDHCP.dnsSrv = dnsSrv
	globalFallbackDHCP.closed = closed
	globalFallbackDHCP.mu.Unlock()

	go serveFallbackDHCPBroadcast(bcastConn, unicastConn, eng, ifIndex, closed)
	go serveFallbackDHCPUnicast(unicastConn, eng, closed)
	return nil
}

func applyFallbackAdminFixes(ifIndex uint32, gatewayIP string) {
	if !IsAdmin() {
		return
	}
	_, _ = ensureSelfRouterNAT(ifIndex, gatewayIP)
	subnetScope := "LocalSubnet," + subnetFromGateway(gatewayIP)
	fwOK := ensureInboundPortAllowScope("FallbackDHCP", "UDP", 67, "") == nil
	globalFallbackDHCP.mu.Lock()
	hasDNS := globalFallbackDHCP.dnsSrv != nil
	if fwOK {
		globalFallbackDHCP.firewallOK = true
	}
	globalFallbackDHCP.mu.Unlock()
	if hasDNS {
		_ = ensureInboundPortAllowScope("FallbackDNS", "UDP", 53, subnetScope)
		_ = ensureInboundPortAllowScope("FallbackDNS", "TCP", 53, subnetScope)
	}
	_ = ensureInboundICMPAllow("RouterICMP", subnetScope)
}

// applyRouterDNSConfig 热更新自研热点内置 DNS/去广告/DoT/重绑定防护配置（无需修改电脑主网卡 DNS）。
func applyRouterDNSConfig(upstreams []string, adBlock bool) (listenAddr string, active bool) {
	globalFallbackDHCP.mu.Lock()
	srv := globalFallbackDHCP.dnsSrv
	gw := globalFallbackDHCP.gatewayIP
	globalFallbackDHCP.mu.Unlock()
	if srv == nil {
		return "", false
	}
	if len(upstreams) == 0 {
		for _, ip := range detectHostUpstreamDNS(gw) {
			upstreams = append(upstreams, ip.String())
		}
	}
	sec := currentSecurityConfig()
	srv.updateFullConfig(upstreams, adBlock, sec.EncryptedDNS, sec.RebindingDefense)
	return srv.listen, true
}

func applyRouterSecurityToDNS(useDoT, rebindingDefense bool) {
	globalFallbackDHCP.mu.Lock()
	srv := globalFallbackDHCP.dnsSrv
	globalFallbackDHCP.mu.Unlock()
	if srv == nil {
		return
	}
	srv.mu.Lock()
	adBlock := srv.adBlock
	srv.mu.Unlock()
	srv.updateFullConfig(nil, adBlock, useDoT, rebindingDefense)
}

func routerDNSMetrics() dnsEngineMetrics {
	globalFallbackDHCP.mu.Lock()
	srv := globalFallbackDHCP.dnsSrv
	globalFallbackDHCP.mu.Unlock()
	if srv == nil {
		return dnsEngineMetrics{}
	}
	return srv.metrics()
}

func routerCurrentMTU() uint16 {
	globalFallbackDHCP.mu.Lock()
	eng := globalFallbackDHCP.engine
	globalFallbackDHCP.mu.Unlock()
	if eng == nil {
		return dhcpDefaultMTU
	}
	return eng.getMTU()
}

func refreshRouterUpstreamAdapters(ifIndex uint32) {
	globalFallbackDHCP.mu.Lock()
	eng := globalFallbackDHCP.engine
	srv := globalFallbackDHCP.dnsSrv
	gw := globalFallbackDHCP.gatewayIP
	globalFallbackDHCP.mu.Unlock()
	if eng != nil {
		eng.setMTU(detectOptimalUpstreamMTU(ifIndex))
	}
	if srv != nil && gw != "" {
		// 若用户未手动固定 DNS 预设（跟随系统），随上行变化刷新上游 DNS 列表。
		globalDNS.mu.Lock()
		preset := globalDNS.preset
		enabled := globalDNS.enabled
		adBlock := globalDNS.adBlock
		globalDNS.mu.Unlock()
		if !enabled || preset == "" || preset == DNSPresetSystem {
			var ups []string
			for _, ip := range detectHostUpstreamDNS(gw) {
				ups = append(ups, ip.String())
			}
			sec := currentSecurityConfig()
			srv.updateFullConfig(ups, adBlock, sec.EncryptedDNS, sec.RebindingDefense)
		}
	}
}

func routerDNSStats() (total, blocked uint64, listenAddr string) {
	globalFallbackDHCP.mu.Lock()
	srv := globalFallbackDHCP.dnsSrv
	globalFallbackDHCP.mu.Unlock()
	if srv == nil {
		return 0, 0, ""
	}
	t, b := srv.stats()
	return t, b, srv.listen
}

func serveFallbackDHCPBroadcast(rx, tx *net.UDPConn, eng *dhcpEngine, wantIfIndex uint32, closed <-chan struct{}) {
	buf := make([]byte, 1500)
	oob := make([]byte, 256)
	for {
		n, oobn, _, _, err := rx.ReadMsgUDP(buf, oob)
		if err != nil {
			select {
			case <-closed:
				return
			default:
				continue
			}
		}
		ifIdx, ok := parseIPv4PktInfoIfIndex(oob[:oobn])
		if !ok || ifIdx != wantIfIndex {
			continue
		}
		reply, dstIP := eng.handlePacket(buf[:n])
		if len(reply) > 0 && dstIP != nil {
			_, _ = tx.WriteToUDP(reply, &net.UDPAddr{IP: dstIP, Port: 68})
		}
	}
}

func serveFallbackDHCPUnicast(conn *net.UDPConn, eng *dhcpEngine, closed <-chan struct{}) {
	buf := make([]byte, 1500)
	for {
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-closed:
				return
			default:
				continue
			}
		}
		reply, dstIP := eng.handlePacket(buf[:n])
		if len(reply) > 0 && dstIP != nil {
			_, _ = conn.WriteToUDP(reply, &net.UDPAddr{IP: dstIP, Port: 68})
		}
	}
}

// fallbackDHCPStatus 返回当前应急 DHCP 是否在运行以及防火墙是否已自动放行。
func fallbackDHCPStatus() (active bool, firewallOK bool) {
	globalFallbackDHCP.mu.Lock()
	active = globalFallbackDHCP.active
	firewallOK = globalFallbackDHCP.firewallOK
	globalFallbackDHCP.mu.Unlock()
	return active, firewallOK
}

// fallbackDHCPLeases 返回应急 DHCP 当前已分配的租约快照，用于补充客户端列表中的 IP 与主机名。
func fallbackDHCPLeases() map[string]dhcpLease {
	globalFallbackDHCP.mu.Lock()
	eng := globalFallbackDHCP.engine
	globalFallbackDHCP.mu.Unlock()
	if eng == nil {
		return nil
	}
	return eng.snapshotLeases()
}

// CleanupFallbackDHCP 停止应急 DHCP / DNS 转发器并清理对应的防火墙放行规则。
func CleanupFallbackDHCP() {
	globalFallbackDHCP.mu.Lock()
	wasActive := globalFallbackDHCP.active
	hadDNS := globalFallbackDHCP.dnsSrv != nil
	hadFW := globalFallbackDHCP.firewallOK
	uConn := globalFallbackDHCP.unicastConn
	bConn := globalFallbackDHCP.bcastConn
	dnsSrv := globalFallbackDHCP.dnsSrv
	closed := globalFallbackDHCP.closed

	globalFallbackDHCP.active = false
	globalFallbackDHCP.ifIndex = 0
	globalFallbackDHCP.gatewayIP = ""
	globalFallbackDHCP.firewallOK = false
	globalFallbackDHCP.lastErr = ""
	globalFallbackDHCP.engine = nil
	globalFallbackDHCP.unicastConn = nil
	globalFallbackDHCP.bcastConn = nil
	globalFallbackDHCP.dnsSrv = nil
	globalFallbackDHCP.closed = nil
	globalFallbackDHCP.mu.Unlock()

	if closed != nil {
		close(closed)
	}
	if bConn != nil {
		_ = bConn.Close()
	}
	if uConn != nil {
		_ = uConn.Close()
	}
	if dnsSrv != nil {
		dnsSrv.close()
	}
	if wasActive && hadFW && IsAdmin() {
		_ = removeInboundPortAllow("FallbackDHCP", "UDP", 67)
		if hadDNS {
			_ = removeInboundPortAllow("FallbackDNS", "UDP", 53)
			_ = removeInboundPortAllow("FallbackDNS", "TCP", 53)
		}
		_ = removeInboundICMPAllow("RouterICMP")
	}
}
