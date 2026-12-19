package hotspot

import (
	"encoding/binary"
	"net"
	"testing"
)

func buildTestDHCPReq(msgType byte, mac [6]byte, xid uint32, ciaddr, reqIP, serverID net.IP, hostName string) []byte {
	buf := make([]byte, 240, 320)
	buf[0] = dhcpOpBootRequest
	buf[1] = 1 // Ethernet
	buf[2] = 6 // MAC length
	binary.BigEndian.PutUint32(buf[4:8], xid)
	if ciaddr != nil {
		copy(buf[12:16], ciaddr.To4())
	}
	copy(buf[28:34], mac[:])
	copy(buf[236:240], dhcpMagicCookie[:])

	buf = append(buf, dhcpOptMessageType, 1, msgType)
	if reqIP != nil {
		buf = append(buf, dhcpOptRequestedIP, 4)
		buf = append(buf, reqIP.To4()...)
	}
	if serverID != nil {
		buf = append(buf, dhcpOptServerID, 4)
		buf = append(buf, serverID.To4()...)
	}
	if hostName != "" {
		buf = append(buf, dhcpOptHostName, byte(len(hostName)))
		buf = append(buf, []byte(hostName)...)
	}
	buf = append(buf, dhcpOptEnd)
	return buf
}

func parseReplyOptions(raw []byte) (msgType byte, yiaddr net.IP, opts map[byte][]byte) {
	yiaddr = net.IPv4(raw[16], raw[17], raw[18], raw[19]).To4()
	opts = make(map[byte][]byte)
	o := raw[240:]
	for i := 0; i < len(o); {
		code := o[i]
		i++
		if code == 0 {
			continue
		}
		if code == dhcpOptEnd || i >= len(o) {
			break
		}
		l := int(o[i])
		i++
		if i+l > len(o) {
			break
		}
		opts[code] = append([]byte(nil), o[i:i+l]...)
		i += l
	}
	if v := opts[dhcpOptMessageType]; len(v) == 1 {
		msgType = v[0]
	}
	return msgType, yiaddr, opts
}

func TestDHCPEngineDiscoverRequestAckAndNak(t *testing.T) {
	gw := net.IPv4(192, 168, 137, 1).To4()
	dns := []net.IP{gw, net.IPv4(223, 5, 5, 5).To4()}
	eng := newDHCPEngine(gw, dns)

	mac := [6]byte{0x2E, 0xC6, 0xAB, 0x55, 0xE2, 0x56}

	// 1. DISCOVER -> OFFER
	disc := buildTestDHCPReq(dhcpMsgDiscover, mac, 0x11223344, nil, nil, nil, "Xiaomi-15")
	offerRaw, dst := eng.handlePacket(disc)
	if len(offerRaw) < 300 || !dst.Equal(net.IPv4bcast) {
		t.Fatalf("unexpected offer len=%d dst=%v", len(offerRaw), dst)
	}
	mt, offeredIP, opts := parseReplyOptions(offerRaw)
	if mt != dhcpMsgOffer {
		t.Fatalf("reply msgType = %d, want OFFER(%d)", mt, dhcpMsgOffer)
	}
	if !eng.inSubnet(offeredIP) {
		t.Fatalf("offered IP %v not in 192.168.137.0/24", offeredIP)
	}
	if gotRouter := net.IP(opts[dhcpOptRouter]).To4(); !gotRouter.Equal(gw) {
		t.Fatalf("router = %v, want %v", gotRouter, gw)
	}
	if len(opts[dhcpOptDNS]) != 8 {
		t.Fatalf("dns opt len = %d, want 8 (2 IPv4s)", len(opts[dhcpOptDNS]))
	}

	// 2. REQUEST offered IP -> ACK
	req := buildTestDHCPReq(dhcpMsgRequest, mac, 0x11223344, nil, offeredIP, gw, "Xiaomi-15")
	ackRaw, dst := eng.handlePacket(req)
	mt, ackIP, _ := parseReplyOptions(ackRaw)
	if mt != dhcpMsgAck || !ackIP.Equal(offeredIP) || !dst.Equal(net.IPv4bcast) {
		t.Fatalf("ack mismatch: mt=%d ip=%v dst=%v", mt, ackIP, dst)
	}

	leases := eng.snapshotLeases()
	l, ok := leases["2E:C6:AB:55:E2:56"]
	if !ok || !l.IP.Equal(offeredIP) || l.HostName != "Xiaomi-15" {
		t.Fatalf("unexpected lease: %+v", leases)
	}

	// 3. Unicast renew with ciaddr -> unicast ACK
	renew := buildTestDHCPReq(dhcpMsgRequest, mac, 0x55667788, offeredIP, nil, nil, "Xiaomi-15")
	renewRaw, renewDst := eng.handlePacket(renew)
	mt, renewIP, _ := parseReplyOptions(renewRaw)
	if mt != dhcpMsgAck || !renewIP.Equal(offeredIP) || !renewDst.Equal(offeredIP) {
		t.Fatalf("renew mismatch: mt=%d ip=%v dst=%v", mt, renewIP, renewDst)
	}

	// 4. REQUEST for wrong subnet (phone's old Wi-Fi IP) -> NAK
	wrongReq := buildTestDHCPReq(dhcpMsgRequest, mac, 0x99AABBCC, nil, net.IPv4(192, 168, 1, 88), nil, "")
	nakRaw, nakDst := eng.handlePacket(wrongReq)
	mt, _, _ = parseReplyOptions(nakRaw)
	if mt != dhcpMsgNak || !nakDst.Equal(net.IPv4bcast) {
		t.Fatalf("wrong subnet expected NAK, got mt=%d dst=%v", mt, nakDst)
	}

	// 5. RELEASE removes lease
	rel := buildTestDHCPReq(dhcpMsgRelease, mac, 0xDDEEFF00, offeredIP, nil, gw, "")
	if rep, _ := eng.handlePacket(rel); rep != nil {
		t.Fatalf("release should not send reply")
	}
	if len(eng.snapshotLeases()) != 0 {
		t.Fatalf("lease should be removed after release")
	}
}
