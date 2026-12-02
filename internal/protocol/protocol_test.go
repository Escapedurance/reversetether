package protocol

import (
	"bytes"
	"io"
	"net"
	"testing"
)

func TestHeaderRoundTripIPv4(t *testing.T) {
	h := NewHeader(ProtoTCP, net.ParseIP("93.184.216.34"), 443)
	if h.AddrType != AddrIPv4 {
		t.Fatalf("期望 IPv4，实际 %d", h.AddrType)
	}
	encoded := h.Encode()
	if len(encoded) != 13 {
		t.Fatalf("IPv4 握手长度应为 13，实际 %d", len(encoded))
	}

	got, err := ReadHeader(bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if got.Proto != ProtoTCP || got.Port != 443 {
		t.Fatalf("字段不一致: %+v", got)
	}
	if !got.IP().Equal(net.ParseIP("93.184.216.34")) {
		t.Fatalf("地址不一致: %s", got.IP())
	}
}

func TestHeaderRoundTripIPv6(t *testing.T) {
	ip := net.ParseIP("2400:cb00::6812:2416")
	h := NewHeader(ProtoUDP, ip, 53)
	if h.AddrType != AddrIPv6 {
		t.Fatalf("期望 IPv6，实际 %d", h.AddrType)
	}
	encoded := h.Encode()
	if len(encoded) != 25 {
		t.Fatalf("IPv6 握手长度应为 25，实际 %d", len(encoded))
	}

	got, err := ReadHeader(bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if !got.IP().Equal(ip) {
		t.Fatalf("地址不一致: %s != %s", got.IP(), ip)
	}
	if got.Port != 53 {
		t.Fatalf("端口不一致: %d", got.Port)
	}
}

func TestHeaderRejectsBadMagic(t *testing.T) {
	bad := append([]byte("XXXX"), 1, ProtoTCP, AddrIPv4, 1, 2, 3, 4, 0, 80)
	if _, err := ReadHeader(bytes.NewReader(bad)); err != ErrBadMagic {
		t.Fatalf("期望 ErrBadMagic，实际 %v", err)
	}
}

func TestHeaderRejectsBadVersion(t *testing.T) {
	bad := append([]byte(Magic), 9, ProtoTCP, AddrIPv4, 1, 2, 3, 4, 0, 80)
	if _, err := ReadHeader(bytes.NewReader(bad)); err != ErrBadVersion {
		t.Fatalf("期望 ErrBadVersion，实际 %v", err)
	}
}

func TestHeaderRejectsTruncated(t *testing.T) {
	h := NewHeader(ProtoTCP, net.ParseIP("10.0.0.1"), 80)
	encoded := h.Encode()
	if _, err := ReadHeader(bytes.NewReader(encoded[:len(encoded)-2])); err == nil {
		t.Fatal("截断的握手应当报错")
	}
}

func TestFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	payloads := [][]byte{
		[]byte("a"),
		bytes.Repeat([]byte{0xAB}, 1400),
		{},
	}
	for _, p := range payloads {
		if err := WriteFrame(&buf, p); err != nil {
			t.Fatalf("写帧失败: %v", err)
		}
	}

	scratch := make([]byte, 2048)
	for i, want := range payloads {
		got, err := ReadFrame(&buf, scratch)
		if err != nil {
			t.Fatalf("第 %d 帧读取失败: %v", i, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("第 %d 帧内容不一致: 长度 %d != %d", i, len(got), len(want))
		}
	}

	if _, err := ReadFrame(&buf, scratch); err != io.EOF {
		t.Fatalf("读完后应返回 EOF，实际 %v", err)
	}
}

func TestFrameRejectsOversize(t *testing.T) {
	var buf bytes.Buffer
	hdr := []byte{0xFF, 0xFF} // 声明 65535 字节
	buf.Write(hdr)
	buf.Write(make([]byte, 10))

	scratch := make([]byte, 1024)
	if _, err := ReadFrame(&buf, scratch); err != ErrTooLarge {
		t.Fatalf("期望 ErrTooLarge，实际 %v", err)
	}
}
