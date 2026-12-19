package hotspot

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	dhcpOpBootRequest = 1
	dhcpOpBootReply   = 2

	dhcpMsgDiscover = 1
	dhcpMsgOffer    = 2
	dhcpMsgRequest  = 3
	dhcpMsgDecline  = 4
	dhcpMsgAck      = 5
	dhcpMsgNak      = 6
	dhcpMsgRelease  = 7
	dhcpMsgInform   = 8

	dhcpOptSubnetMask   = 1
	dhcpOptRouter       = 3
	dhcpOptDNS          = 6
	dhcpOptHostName     = 12
	dhcpOptInterfaceMTU = 26
	dhcpOptBroadcast    = 28
	dhcpOptRequestedIP  = 50
	dhcpOptLeaseTime    = 51
	dhcpOptMessageType  = 53
	dhcpOptServerID     = 54
	dhcpOptRenewalTime  = 58
	dhcpOptRebindTime   = 59
	dhcpOptEnd          = 255

	dhcpDefaultLeaseSecs = 3600
	dhcpPoolStartOctet   = 20
	dhcpPoolEndOctet     = 240
	dhcpDefaultMTU       = 1500
	dhcpMinMTU           = 1280
	dhcpMaxNewMACBurst   = 16
	dhcpNewMACWindow     = 15 * time.Second
)

var dhcpMagicCookie = [4]byte{99, 130, 83, 99}

type dhcpLease struct {
	MAC      string
	IP       net.IP
	HostName string
	Expiry   time.Time
}

type dhcpPacket struct {
	Op       byte
	HType    byte
	HLen     byte
	XID      [4]byte
	Flags    uint16
	CIAddr   net.IP
	CHAddr   []byte
	MAC      string
	MsgType  byte
	ReqIP    net.IP
	ServerID net.IP
	HostName string
}

// dhcpEngine 实现轻量 RFC 2131 DHCP 状态机与地址池管理，具备自适应 MTU 下发（Option 26）
// 与防 DHCP 耗尽/洪泛攻击保护，完全脱离 Windows ICS (SharedAccess)。
type dhcpEngine struct {
	mu            sync.Mutex
	server        net.IP   // 网关与 DHCP 服务器 IPv4，如 192.168.173.1
	dnsList       []net.IP // 通过 Option 6 下发的 DNS IPv4 列表
	mtu           uint16   // 通过 Option 26 下发的自适应上行 MTU（1280–1500）
	leases        map[string]*dhcpLease
	ipOwner       map[string]string
	newAllocTimes []time.Time // 防 DHCP Starvation：滑动窗口限制新 MAC 突发分配速率
	starvDropped  uint64
	nowFn         func() time.Time
}

func newDHCPEngine(gatewayIP net.IP, dnsServers []net.IP) *dhcpEngine {
	gw := gatewayIP.To4()
	if gw == nil {
		gw = net.IPv4(192, 168, 137, 1).To4()
	}
	gwCopy := make(net.IP, 4)
	copy(gwCopy, gw)

	var dns []net.IP
	for _, d := range dnsServers {
		if d4 := d.To4(); d4 != nil {
			c := make(net.IP, 4)
			copy(c, d4)
			dns = append(dns, c)
		}
	}
	if len(dns) == 0 {
		dns = []net.IP{gwCopy, net.IPv4(223, 5, 5, 5).To4()}
	}
	return &dhcpEngine{
		server:  gwCopy,
		dnsList: dns,
		mtu:     dhcpDefaultMTU,
		leases:  make(map[string]*dhcpLease),
		ipOwner: make(map[string]string),
		nowFn:   time.Now,
	}
}

func (e *dhcpEngine) setMTU(mtu uint16) {
	if mtu < dhcpMinMTU || mtu > dhcpDefaultMTU {
		mtu = dhcpDefaultMTU
	}
	e.mu.Lock()
	e.mtu = mtu
	e.mu.Unlock()
}

//nolint:unused // called from dhcp_windows.go
func (e *dhcpEngine) getMTU() uint16 {
	e.mu.Lock()
	m := e.mtu
	e.mu.Unlock()
	if m < dhcpMinMTU || m > dhcpDefaultMTU {
		return dhcpDefaultMTU
	}
	return m
}

func (e *dhcpEngine) allowNewMACAllocationLocked(now time.Time) bool {
	cutoff := now.Add(-dhcpNewMACWindow)
	kept := e.newAllocTimes[:0]
	for _, ts := range e.newAllocTimes {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	e.newAllocTimes = kept
	if len(e.newAllocTimes) >= dhcpMaxNewMACBurst {
		e.starvDropped++
		return false
	}
	e.newAllocTimes = append(e.newAllocTimes, now)
	return true
}

func (e *dhcpEngine) now() time.Time {
	if e.nowFn != nil {
		return e.nowFn()
	}
	return time.Now()
}

func (e *dhcpEngine) inSubnet(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	return ip4[0] == e.server[0] && ip4[1] == e.server[1] && ip4[2] == e.server[2] &&
		ip4[3] != 0 && ip4[3] != 255 && ip4[3] != e.server[3]
}

func (e *dhcpEngine) broadcastIP() net.IP {
	return net.IPv4(e.server[0], e.server[1], e.server[2], 255).To4()
}

func (e *dhcpEngine) pruneExpiredLocked(now time.Time) {
	for mac, l := range e.leases {
		if !l.Expiry.IsZero() && now.After(l.Expiry) {
			delete(e.ipOwner, l.IP.String())
			delete(e.leases, mac)
		}
	}
}

func (e *dhcpEngine) allocateLocked(mac string, preferred net.IP, hostName string, commit bool) net.IP {
	now := e.now()
	e.pruneExpiredLocked(now)

	ttl := 2 * time.Minute
	if commit {
		ttl = dhcpDefaultLeaseSecs * time.Second
	}

	if existing, ok := e.leases[mac]; ok {
		if hostName != "" {
			existing.HostName = hostName
		}
		if commit || existing.Expiry.Before(now.Add(ttl)) {
			existing.Expiry = now.Add(ttl)
		}
		return existing.IP
	}

	// 防 DHCP Starvation（伪造随机 MAC 耗尽地址池攻击）：限制滑动窗口内新 MAC 分配速率。
	if !e.allowNewMACAllocationLocked(now) {
		return nil
	}

	// 若客户端请求的 IP 在本网段且空闲，优先满足。
	if preferred != nil && e.inSubnet(preferred) {
		ip4 := preferred.To4()
		if owner, used := e.ipOwner[ip4.String()]; !used || owner == mac {
			return e.assignLocked(mac, ip4, hostName, now.Add(ttl))
		}
	}

	// 按 MAC 哈希选取稳定起始偏移，让同一台设备每次重连尽量拿到相同 IP。
	span := dhcpPoolEndOctet - dhcpPoolStartOctet + 1
	hash := 0
	for i := 0; i < len(mac); i++ {
		hash = hash*31 + int(mac[i])
	}
	if hash < 0 {
		hash = -hash
	}
	start := hash % span
	for i := 0; i < span; i++ {
		oct := byte(dhcpPoolStartOctet + ((start + i) % span))
		if oct == e.server[3] {
			continue
		}
		cand := net.IPv4(e.server[0], e.server[1], e.server[2], oct).To4()
		if _, used := e.ipOwner[cand.String()]; !used {
			return e.assignLocked(mac, cand, hostName, now.Add(ttl))
		}
	}
	return nil
}

func (e *dhcpEngine) assignLocked(mac string, ip4 net.IP, hostName string, expiry time.Time) net.IP {
	ipCopy := make(net.IP, 4)
	copy(ipCopy, ip4)
	e.leases[mac] = &dhcpLease{
		MAC:      mac,
		IP:       ipCopy,
		HostName: hostName,
		Expiry:   expiry,
	}
	e.ipOwner[ipCopy.String()] = mac
	return ipCopy
}

func (e *dhcpEngine) snapshotLeases() map[string]dhcpLease {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pruneExpiredLocked(e.now())
	out := make(map[string]dhcpLease, len(e.leases))
	for mac, l := range e.leases {
		ipCopy := make(net.IP, 4)
		copy(ipCopy, l.IP)
		out[mac] = dhcpLease{
			MAC:      l.MAC,
			IP:       ipCopy,
			HostName: l.HostName,
			Expiry:   l.Expiry,
		}
	}
	return out
}

func parseDHCPPacket(raw []byte) (*dhcpPacket, error) {
	if len(raw) < 240 {
		return nil, fmt.Errorf("dhcp packet too short (%d)", len(raw))
	}
	if raw[0] != dhcpOpBootRequest {
		return nil, fmt.Errorf("not a boot request (op=%d)", raw[0])
	}
	if raw[236] != dhcpMagicCookie[0] || raw[237] != dhcpMagicCookie[1] ||
		raw[238] != dhcpMagicCookie[2] || raw[239] != dhcpMagicCookie[3] {
		return nil, fmt.Errorf("invalid dhcp magic cookie")
	}
	hlen := int(raw[2])
	if hlen <= 0 || hlen > 16 {
		return nil, fmt.Errorf("invalid hlen=%d", hlen)
	}
	pkt := &dhcpPacket{
		Op:     raw[0],
		HType:  raw[1],
		HLen:   raw[2],
		Flags:  binary.BigEndian.Uint16(raw[10:12]),
		CIAddr: net.IPv4(raw[12], raw[13], raw[14], raw[15]).To4(),
		CHAddr: append([]byte(nil), raw[28:28+hlen]...),
	}
	copy(pkt.XID[:], raw[4:8])
	if hlen == 6 {
		pkt.MAC = fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X",
			raw[28], raw[29], raw[30], raw[31], raw[32], raw[33])
	} else {
		pkt.MAC = strings.ToUpper(fmt.Sprintf("%x", pkt.CHAddr))
	}

	opts := raw[240:]
	for i := 0; i < len(opts); {
		code := opts[i]
		i++
		if code == 0 {
			continue
		}
		if code == dhcpOptEnd {
			break
		}
		if i >= len(opts) {
			break
		}
		length := int(opts[i])
		i++
		if i+length > len(opts) {
			break
		}
		val := opts[i : i+length]
		i += length

		switch code {
		case dhcpOptMessageType:
			if length == 1 {
				pkt.MsgType = val[0]
			}
		case dhcpOptRequestedIP:
			if length == 4 {
				pkt.ReqIP = net.IPv4(val[0], val[1], val[2], val[3]).To4()
			}
		case dhcpOptServerID:
			if length == 4 {
				pkt.ServerID = net.IPv4(val[0], val[1], val[2], val[3]).To4()
			}
		case dhcpOptHostName:
			pkt.HostName = strings.TrimSpace(string(val))
		}
	}
	if pkt.MsgType == 0 {
		return nil, fmt.Errorf("missing dhcp message type")
	}
	return pkt, nil
}

// handlePacket 处理一条 DHCP 请求，返回待发送的回复报文与目标 IPv4（单播或 255.255.255.255 广播）。
func (e *dhcpEngine) handlePacket(raw []byte) (reply []byte, dstIP net.IP) {
	req, err := parseDHCPPacket(raw)
	if err != nil {
		return nil, nil
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	switch req.MsgType {
	case dhcpMsgDiscover:
		ip := e.allocateLocked(req.MAC, req.ReqIP, req.HostName, false)
		if ip == nil {
			return nil, nil
		}
		return e.buildReply(req, dhcpMsgOffer, ip, true), net.IPv4bcast

	case dhcpMsgRequest:
		// 若客户端明确选定了其他 DHCP 服务器，则忽略。
		if req.ServerID != nil && !req.ServerID.Equal(e.server) {
			return nil, nil
		}
		target := req.ReqIP
		if target == nil || target.IsUnspecified() {
			target = req.CIAddr
		}
		// 客户端重连时可能直接 REQUEST 旧 Wi-Fi 网段的 IP，此时回复 NAK 促使手机立刻重新 DISCOVER。
		if target != nil && !target.IsUnspecified() && !e.inSubnet(target) {
			return e.buildReply(req, dhcpMsgNak, net.IPv4zero, false), net.IPv4bcast
		}
		ip := e.allocateLocked(req.MAC, target, req.HostName, true)
		if ip == nil {
			return e.buildReply(req, dhcpMsgNak, net.IPv4zero, false), net.IPv4bcast
		}
		// 续约场景（ciaddr 有效且未置广播标志）单播回复，首次获取使用 255.255.255.255 广播回复。
		dst := net.IPv4bcast
		if req.CIAddr != nil && !req.CIAddr.IsUnspecified() && (req.Flags&0x8000) == 0 && e.inSubnet(req.CIAddr) {
			dst = req.CIAddr
		}
		return e.buildReply(req, dhcpMsgAck, ip, true), dst

	case dhcpMsgInform:
		dst := net.IPv4bcast
		if req.CIAddr != nil && !req.CIAddr.IsUnspecified() && (req.Flags&0x8000) == 0 {
			dst = req.CIAddr
		}
		return e.buildReply(req, dhcpMsgAck, net.IPv4zero, false), dst

	case dhcpMsgRelease, dhcpMsgDecline:
		if l, ok := e.leases[req.MAC]; ok {
			delete(e.ipOwner, l.IP.String())
			delete(e.leases, req.MAC)
		}
		return nil, nil

	default:
		return nil, nil
	}
}

func (e *dhcpEngine) buildReply(req *dhcpPacket, msgType byte, yiaddr net.IP, includeLease bool) []byte {
	buf := make([]byte, 240, 320)
	buf[0] = dhcpOpBootReply
	buf[1] = req.HType
	buf[2] = req.HLen
	copy(buf[4:8], req.XID[:])
	binary.BigEndian.PutUint16(buf[10:12], req.Flags)
	if req.CIAddr != nil {
		copy(buf[12:16], req.CIAddr.To4())
	}
	if yiaddr != nil {
		if y4 := yiaddr.To4(); y4 != nil {
			copy(buf[16:20], y4)
		}
	}
	copy(buf[20:24], e.server)
	copy(buf[28:28+len(req.CHAddr)], req.CHAddr)
	copy(buf[236:240], dhcpMagicCookie[:])

	appendOpt := func(code byte, data ...byte) {
		buf = append(buf, code, byte(len(data)))
		buf = append(buf, data...)
	}

	appendOpt(dhcpOptMessageType, msgType)
	appendOpt(dhcpOptServerID, e.server...)

	if msgType != dhcpMsgNak {
		if includeLease {
			var t [4]byte
			binary.BigEndian.PutUint32(t[:], dhcpDefaultLeaseSecs)
			appendOpt(dhcpOptLeaseTime, t[:]...)
			binary.BigEndian.PutUint32(t[:], dhcpDefaultLeaseSecs/2)
			appendOpt(dhcpOptRenewalTime, t[:]...)
			binary.BigEndian.PutUint32(t[:], dhcpDefaultLeaseSecs*7/8)
			appendOpt(dhcpOptRebindTime, t[:]...)
		}
		appendOpt(dhcpOptSubnetMask, 255, 255, 255, 0)
		appendOpt(dhcpOptRouter, e.server...)
		appendOpt(dhcpOptBroadcast, e.broadcastIP()...)
		if e.mtu >= dhcpMinMTU && e.mtu <= dhcpDefaultMTU {
			var mtuBuf [2]byte
			binary.BigEndian.PutUint16(mtuBuf[:], e.mtu)
			appendOpt(dhcpOptInterfaceMTU, mtuBuf[0], mtuBuf[1])
		}
		if len(e.dnsList) > 0 {
			dnsBytes := make([]byte, 0, len(e.dnsList)*4)
			for _, d := range e.dnsList {
				dnsBytes = append(dnsBytes, d.To4()...)
			}
			appendOpt(dhcpOptDNS, dnsBytes...)
		}
	}

	buf = append(buf, dhcpOptEnd)
	// RFC 951 / 部分移动端 DHCP 客户端要求 BOOTP 报文最小 300 字节。
	for len(buf) < 300 {
		buf = append(buf, 0)
	}
	return buf
}
