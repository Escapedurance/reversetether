//go:build windows

package hotspot

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modIphlpapi       = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetIpNetTable = modIphlpapi.NewProc("GetIpNetTable")
	procGetIfEntry2   = modIphlpapi.NewProc("GetIfEntry2")
)

// 记住用户本次选择共享的网络源 GUID，以便在 Query / Stop / DNS 配置时保持一致。
var (
	selectedSourceMu sync.RWMutex
	selectedSourceID string
)

func getSelectedSourceID() string {
	selectedSourceMu.RLock()
	id := selectedSourceID
	selectedSourceMu.RUnlock()
	return id
}

func setSelectedSourceID(id string) {
	selectedSourceMu.Lock()
	selectedSourceID = normalizeGUIDString(id)
	selectedSourceMu.Unlock()
}

func normalizeGUIDString(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "{")
	s = strings.TrimSuffix(s, "}")
	return strings.ToUpper(s)
}

func formatGUID(g windows.GUID) string {
	return fmt.Sprintf("%08X-%04X-%04X-%02X%02X-%02X%02X%02X%02X%02X%02X",
		g.Data1, g.Data2, g.Data3,
		g.Data4[0], g.Data4[1],
		g.Data4[2], g.Data4[3], g.Data4[4], g.Data4[5], g.Data4[6], g.Data4[7])
}

type adapterMeta struct {
	guid         string
	friendlyName string
	description  string
	ifIndex      uint32
	ipv4s        []string
	ipv4Pref     map[string]bool
	operUp       bool
}

// listWindowsAdapters 通过 GetAdaptersAddresses 采集网卡友好名称、索引与 IPv4 地址。
func listWindowsAdapters() map[string]adapterMeta {
	out := make(map[string]adapterMeta)
	flags := uint32(windows.GAA_FLAG_INCLUDE_PREFIX | windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST)
	size := uint32(32 * 1024)
	buf := make([]byte, size)
	for attempt := 0; attempt < 3; attempt++ {
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			buf = make([]byte, size)
			continue
		}
		if err != nil {
			return out
		}
		break
	}
	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		guid := normalizeGUIDString(windows.BytePtrToString(aa.AdapterName))
		if guid == "" {
			continue
		}
		meta := adapterMeta{
			guid:         guid,
			friendlyName: windows.UTF16PtrToString(aa.FriendlyName),
			description:  windows.UTF16PtrToString(aa.Description),
			ifIndex:      aa.IfIndex,
			operUp:       aa.OperStatus == windows.IfOperStatusUp,
		}
		for ua := aa.FirstUnicastAddress; ua != nil; ua = ua.Next {
			if ua.Address.Sockaddr == nil {
				continue
			}
			if ua.Address.Sockaddr.Addr.Family == windows.AF_INET {
				sa := (*windows.RawSockaddrInet4)(unsafe.Pointer(ua.Address.Sockaddr))
				ip := net.IPv4(sa.Addr[0], sa.Addr[1], sa.Addr[2], sa.Addr[3]).String()
				meta.ipv4s = append(meta.ipv4s, ip)
				if ua.DadState == windows.IpDadStatePreferred {
					if meta.ipv4Pref == nil {
						meta.ipv4Pref = make(map[string]bool)
					}
					meta.ipv4Pref[ip] = true
				}
			}
		}
		out[guid] = meta
	}
	return out
}

func ianaTypeName(iana uint32, friendly, desc string) string {
	lower := strings.ToLower(friendly + " " + desc)
	if strings.Contains(lower, "wintun") || strings.Contains(lower, "clash") ||
		strings.Contains(lower, "wireguard") || strings.Contains(lower, "openvpn") ||
		strings.Contains(lower, "tap-windows") || strings.Contains(lower, "vpn") ||
		strings.Contains(lower, "sing-box") || strings.Contains(lower, "tailscale") ||
		strings.Contains(lower, "mihomo") {
		return "vpn"
	}
	switch iana {
	case 71:
		return "wifi"
	case 6:
		return "ethernet"
	case 243, 244:
		return "cellular"
	case 53, 131:
		return "vpn"
	default:
		return "other"
	}
}

// readARPTable 读取 Windows IPv4 ARP 缓存表，返回 归一化 MAC -> IPv4 映射。
func readARPTable() map[string]string {
	res := make(map[string]string)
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
		physLen := binary.LittleEndian.Uint32(buf[off+4 : off+8])
		dwType := binary.LittleEndian.Uint32(buf[off+20 : off+24])
		// 仅采信动态(3)与静态(4) ARP 记录，跳过无效(2)。
		if physLen != 6 || (dwType != 3 && dwType != 4) {
			continue
		}
		mac := fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X",
			buf[off+8], buf[off+9], buf[off+10], buf[off+11], buf[off+12], buf[off+13])
		ip := net.IPv4(buf[off+16], buf[off+17], buf[off+18], buf[off+19]).String()
		// 优先保留热点默认网段 192.168.137.x。
		if prev, exists := res[mac]; !exists || (!strings.HasPrefix(prev, "192.168.137.") && strings.HasPrefix(ip, "192.168.137.")) {
			res[mac] = ip
		}
	}
	return res
}

// mibIfRow2 对应 Windows SDK netioapi.h 中的 MIB_IF_ROW2（1352 字节），用于读取 64 位网卡流量计数。
type mibIfRow2 struct {
	InterfaceLuid               uint64
	InterfaceIndex              uint32
	InterfaceGuid               windows.GUID
	Alias                       [257]uint16
	Description                 [257]uint16
	PhysicalAddressLength       uint32
	PhysicalAddress             [32]byte
	PermanentPhysicalAddress    [32]byte
	Mtu                         uint32
	Type                        uint32
	TunnelType                  uint32
	MediaType                   uint32
	PhysicalMediumType          uint32
	AccessType                  uint32
	DirectionType               uint32
	InterfaceAndOperStatusFlags byte
	_                           [3]byte
	OperStatus                  uint32
	AdminStatus                 uint32
	MediaConnectState           uint32
	NetworkGuid                 windows.GUID
	ConnectionType              uint32
	_                           uint32
	TransmitLinkSpeed           uint64
	ReceiveLinkSpeed            uint64
	InOctets                    uint64
	InUcastPkts                 uint64
	InNUcastPkts                uint64
	InDiscards                  uint64
	InErrors                    uint64
	InUnknownProtos             uint64
	InUcastOctets               uint64
	InMulticastOctets           uint64
	InBroadcastOctets           uint64
	OutOctets                   uint64
	OutUcastPkts                uint64
	OutNUcastPkts               uint64
	OutDiscards                 uint64
	OutErrors                   uint64
	OutUcastOctets              uint64
	OutMulticastOctets          uint64
	OutBroadcastOctets          uint64
	OutQLen                     uint64
}

type trafficSample struct {
	mu      sync.Mutex
	ifIndex uint32
	sent    uint64
	recv    uint64
	at      time.Time
}

var hotspotTraffic trafficSample

// findHotspotAdapter 查找 Windows 移动热点对应的虚拟网卡（192.168.137.1 或 Wi-Fi Direct Virtual Adapter）。
func findHotspotAdapter() (ifIndex uint32, gatewayIP string) {
	idx, gw, _ := findHotspotAdapterDetail()
	return idx, gw
}

func findHotspotAdapterDetail() (ifIndex uint32, gatewayIP string, preferred bool) {
	if selfRunning, _, _, selfIfIdx, selfGW, _, _, _ := globalSelfAP.snapshot(); selfRunning && selfIfIdx != 0 && selfGW != "" {
		adapters := listWindowsAdapters()
		for _, a := range adapters {
			if a.ifIndex == selfIfIdx {
				return selfIfIdx, selfGW, a.ipv4Pref[selfGW]
			}
		}
		return selfIfIdx, selfGW, true
	}

	adapters := listWindowsAdapters()
	var fallbackIdx uint32
	var fallbackPref bool
	for _, a := range adapters {
		for _, ip := range a.ipv4s {
			if strings.HasPrefix(ip, "192.168.173.") || strings.HasPrefix(ip, "192.168.137.") {
				return a.ifIndex, ip, a.ipv4Pref[ip]
			}
		}
		if a.operUp && strings.Contains(strings.ToLower(a.description), "wi-fi direct virtual adapter") {
			fallbackIdx = a.ifIndex
			if len(a.ipv4s) > 0 {
				gatewayIP = a.ipv4s[0]
				fallbackPref = a.ipv4Pref[gatewayIP]
			}
		}
	}
	return fallbackIdx, gatewayIP, fallbackPref
}

func hasWiFiHardwareAdapter() bool {
	for _, a := range listWindowsAdapters() {
		low := strings.ToLower(a.friendlyName + " " + a.description)
		if strings.Contains(low, "wi-fi") || strings.Contains(low, "wlan") ||
			strings.Contains(low, "wireless") || strings.Contains(low, "802.11") {
			return true
		}
	}
	return false
}

func detectHotspotGatewayIP() string {
	_, gw := findHotspotAdapter()
	return gw
}

func sampleHotspotTraffic(running bool) (TrafficStats, string) {
	if !running {
		hotspotTraffic.mu.Lock()
		hotspotTraffic.ifIndex = 0
		hotspotTraffic.at = time.Time{}
		hotspotTraffic.mu.Unlock()
		return TrafficStats{}, ""
	}
	idx, gw := findHotspotAdapter()
	if idx == 0 {
		return TrafficStats{}, gw
	}
	var row mibIfRow2
	row.InterfaceIndex = idx
	ret, _, _ := procGetIfEntry2.Call(uintptr(unsafe.Pointer(&row)))
	if ret != 0 {
		return TrafficStats{}, gw
	}
	// 从热点设备视角看：网卡发出(OutOctets)=客户端下载，网卡收到(InOctets)=客户端上传。
	downBytes := row.OutOctets
	upBytes := row.InOctets
	now := time.Now()

	hotspotTraffic.mu.Lock()
	var upSpeed, downSpeed uint64
	if hotspotTraffic.ifIndex == idx && !hotspotTraffic.at.IsZero() {
		dt := now.Sub(hotspotTraffic.at).Seconds()
		if dt >= 0.2 {
			if upBytes >= hotspotTraffic.sent {
				upSpeed = uint64(float64(upBytes-hotspotTraffic.sent) / dt)
			}
			if downBytes >= hotspotTraffic.recv {
				downSpeed = uint64(float64(downBytes-hotspotTraffic.recv) / dt)
			}
		}
	}
	hotspotTraffic.ifIndex = idx
	hotspotTraffic.sent = upBytes
	hotspotTraffic.recv = downBytes
	hotspotTraffic.at = now
	hotspotTraffic.mu.Unlock()

	return TrafficStats{
		BytesSent: upBytes,
		BytesRecv: downBytes,
		UpSpeed:   upSpeed,
		DownSpeed: downSpeed,
	}, gw
}
