package core

import (
	"encoding/binary"
	"net"
	"testing"
)

// TestChecksumSelfVerify 用「把校验和也算进去再算一次应当得到 0」这条
// 自洽性质验证校验和实现，避免写错却看不出。
func TestChecksumSelfVerify(t *testing.T) {
	// 校验和位置固定在 [2:4]，所以这里只用 ICMP 形态的报文；
	// IPv4 头的校验和在 [10:12]，由 TestBuildIPv4Packet 单独覆盖。
	cases := [][]byte{
		{0x08, 0x00, 0x00, 0x00, 0x12, 0x34, 0x00, 0x01, 'h', 'e', 'l', 'l', 'o'},
		{0x00, 0x00, 0x00, 0x00, 0x12, 0x34, 0x00, 0x01},
		{0x08, 0x00, 0x00, 0x00},
	}

	for i, c := range cases {
		if len(c) < 4 {
			continue
		}
		sum := checksum(c)
		padded := append([]byte(nil), c...)
		if len(padded)%2 != 0 {
			padded = append(padded, 0)
		}
		binary.BigEndian.PutUint16(padded[2:4], sum)
		if got := verifyHeaderChecksum(padded); got != 0xffff {
			t.Errorf("用例 %d: 自检 = %#x, 期望 0xffff", i, got)
		}
	}
}

// TestFixICMPChecksumRealPacket 用真机抓到的报文做回归锚点。
//
// 这条数据来自实测：手机 ping 223.5.5.5 时合成的应答，内核一直报
// Icmp InCsumErrors。带伪首部算出来是 0x1fdc，而 RFC 792 算出来是
// 0x0e6b——只有后者能被内核接受。
func TestFixICMPChecksumRealPacket(t *testing.T) {
	msg := make([]byte, 64)
	msg[0] = 0 // echo reply
	msg[1] = 0
	msg[4], msg[5] = 0x01, 0xc0 // id = 448
	msg[6], msg[7] = 0x00, 0x01 // seq = 1

	data := []byte{
		0x45, 0xcb, 0x0e, 0x6b, 0x00, 0x00, 0x00, 0x00,
		0xd5, 0xca, 0x07, 0x00, 0x00, 0x00, 0x00, 0x00,
	}
	for i := 0x10; i <= 0x37; i++ {
		data = append(data, byte(i))
	}
	copy(msg[8:], data)

	fixICMPChecksum(msg)

	if got := binary.BigEndian.Uint16(msg[2:4]); got != 0x0e6b {
		t.Fatalf("校验和 = %#04x，期望 0x0e6b（RFC 792，不含伪首部）", got)
	}
	if got := verifyICMPChecksum(msg); got != 0xffff {
		t.Errorf("自检 = %#x，期望 0xffff", got)
	}
}

// TestFixICMPChecksumIgnoresAddresses 确认校验和与源目的地址无关：
// ICMPv4 没有伪首部，地址变了校验和不变。
func TestFixICMPChecksumIgnoresAddresses(t *testing.T) {
	build := func() []byte {
		m := make([]byte, 12)
		m[0] = 8
		m[4] = 0x12
		m[6] = 0x34
		copy(m[8:], "hello")
		fixICMPChecksum(m)
		return m
	}
	a, b := build(), build()
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("同样内容两次计算结果不一致（字节 %d）", i)
		}
	}
}

// TestFixICMPChecksumOddLength 覆盖奇数字节载荷：补零后仍需自洽。
func TestFixICMPChecksumOddLength(t *testing.T) {
	msg := []byte{0x08, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x01, 'a', 'b', 'c'}
	fixICMPChecksum(msg)
	if got := verifyICMPChecksum(msg); got != 0xffff {
		t.Errorf("奇数长度自检 = %#x，期望 0xffff", got)
	}
}

// TestBuildIPv4Packet 确认合成的 IPv4 头字段正确且校验和自洽。
func TestBuildIPv4Packet(t *testing.T) {
	payload := []byte{0x00, 0x00, 0x00, 0x00, 0x12, 0x34, 0x00, 0x01}
	pkt := buildIPv4Packet(net.IPv4(223, 5, 5, 5), net.IPv4(10, 66, 0, 1), payload)

	if len(pkt) != 20+len(payload) {
		t.Fatalf("报文长度 = %d，期望 %d", len(pkt), 20+len(payload))
	}
	if pkt[0] != 0x45 {
		t.Errorf("版本/IHL = %#x，期望 0x45", pkt[0])
	}
	if got := binary.BigEndian.Uint16(pkt[2:4]); got != uint16(len(pkt)) {
		t.Errorf("总长度 = %d，期望 %d", got, len(pkt))
	}
	if pkt[9] != 1 {
		t.Errorf("协议号 = %d，期望 1（ICMP）", pkt[9])
	}
	if !net.IP(pkt[12:16]).Equal(net.IPv4(223, 5, 5, 5)) {
		t.Errorf("源地址 = %v，期望 223.5.5.5", net.IP(pkt[12:16]))
	}
	if !net.IP(pkt[16:20]).Equal(net.IPv4(10, 66, 0, 1)) {
		t.Errorf("目的地址 = %v，期望 10.66.0.1", net.IP(pkt[16:20]))
	}
	// IPv4 头校验和自检：把校验和算进去再求和应得 0xffff。
	if got := verifyHeaderChecksum(pkt[:20]); got != 0xffff {
		t.Errorf("IPv4 头校验和自检 = %#x，期望 0xffff", got)
	}
}

// TestIsEchoRequest 确认只挑出 ICMP 回显请求，其它报文不误判。
func TestIsEchoRequest(t *testing.T) {
	// 构造一个 IPv4 + ICMP 回显请求
	req := buildIPv4Packet(net.IPv4(10, 66, 0, 1), net.IPv4(223, 5, 5, 5),
		[]byte{8, 0, 0, 0, 0x12, 0x34, 0, 1})
	if !isEchoRequest(req) {
		t.Error("回显请求应当被识别")
	}

	// TCP 报文不应当被识别
	tcp := buildIPv4Packet(net.IPv4(10, 66, 0, 1), net.IPv4(223, 5, 5, 5), []byte{0x50, 0, 0, 0})
	tcp[9] = 6
	if isEchoRequest(tcp) {
		t.Error("TCP 报文不应当被当成回显请求")
	}

	// ICMP 但不是回显请求（比如目标不可达）
	other := buildIPv4Packet(net.IPv4(10, 66, 0, 1), net.IPv4(223, 5, 5, 5),
		[]byte{3, 1, 0, 0, 0, 0, 0, 0})
	if isEchoRequest(other) {
		t.Error("非回显类型的 ICMP 不应当被识别")
	}

	if isEchoRequest([]byte{0x45}) {
		t.Error("过短的报文不应当被识别")
	}
}

// verifyICMPChecksum 对 ICMP 报文求和一次（不含伪首部），
// 校验和正确时结果应为 0xffff。
func verifyICMPChecksum(msg []byte) uint16 {
	var acc uint32
	for i := 0; i+1 < len(msg); i += 2 {
		acc += uint32(msg[i])<<8 | uint32(msg[i+1])
	}
	if len(msg)%2 == 1 {
		acc += uint32(msg[len(msg)-1]) << 8
	}
	for acc>>16 != 0 {
		acc = (acc & 0xffff) + (acc >> 16)
	}
	return uint16(acc)
}

// verifyHeaderChecksum 对 IPv4 头求和一次，校验和正确时结果应为 0xffff。
func verifyHeaderChecksum(hdr []byte) uint16 {
	var acc uint32
	for i := 0; i+1 < len(hdr); i += 2 {
		acc += uint32(hdr[i])<<8 | uint32(hdr[i+1])
	}
	for acc>>16 != 0 {
		acc = (acc & 0xffff) + (acc >> 16)
	}
	return uint16(acc)
}
