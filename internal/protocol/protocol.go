// Package protocol 定义反向网络共享隧道两端的握手与数据帧格式。
//
// 隧道走向：手机 (127.0.0.1:PORT) --adb reverse--> 电脑 (127.0.0.1:PORT)。
// 手机侧为每条 TCP 流 / 每个 UDP 会话建立一条独立的隧道 TCP 连接，
// 因此不存在多路复用的队头阻塞，也不需要额外的心跳保活。
package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
)

const (
	// Magic 是握手前缀，用于快速拒绝非本协议的连接。
	Magic = "RVTP"
	// Version 是当前协议版本。
	Version = 1
)

// 传输层协议号，取值与 IP 协议号保持一致，便于直接映射。
const (
	// ProtoICMP 是 ICMP。回显请求没有端口，握手头的 Port 字段填 0，
	// 目标地址放在 Addr 里，载荷是一个完整的 ICMP 报文。
	ProtoICMP uint8 = 1
	ProtoTCP  uint8 = 6
	ProtoUDP  uint8 = 17
	// ProtoMux 用于 RVTS 加密握手后将整条主干连接直接升级为 RVTM 多路复用会话，
	// 避免外层复用帧明文暴露，也消除每条逻辑流重复执行 AES-GCM 握手的开销。
	ProtoMux uint8 = 254
)

// 地址族标识。
const (
	AddrIPv4 uint8 = 1
	AddrIPv6 uint8 = 2
)

// 服务端应答状态。
const (
	StatusOK      uint8 = 0 // 已建立到目标的连接
	StatusRefused uint8 = 1 // 目标主动拒绝
	StatusFailed  uint8 = 2 // 目标不可达或超时
)

// 握手相关的错误。
var (
	ErrBadMagic   = errors.New("protocol: bad magic")
	ErrBadVersion = errors.New("protocol: unsupported version")
	ErrBadAddr    = errors.New("protocol: unknown address type")
	ErrBadProto   = errors.New("protocol: unknown transport protocol")
	ErrTooLarge   = errors.New("protocol: frame exceeds buffer")
)

// headerFixedLen 是 magic+version+proto+addrType 的固定长度。
const headerFixedLen = 7

// IP 返回握手地址的 net.IP 视图。
func (h *Header) IP() net.IP {
	if h.AddrType == AddrIPv6 {
		return net.IP(h.Addr[:])
	}
	return net.IP(h.Addr[:4])
}

// AddrLen 返回该地址族的字节长度。
func (h *Header) AddrLen() int {
	if h.AddrType == AddrIPv6 {
		return 16
	}
	return 4
}

// Header 描述一条流的握手信息。
type Header struct {
	Proto    uint8
	AddrType uint8
	Addr     [16]byte
	Port     uint16
}

// NewHeader 根据目标地址构造握手。IPv4 目标使用 4 字节地址，其余按 IPv6 处理。
func NewHeader(proto uint8, ip net.IP, port uint16) Header {
	h := Header{Proto: proto, Port: port}
	if v4 := ip.To4(); v4 != nil {
		h.AddrType = AddrIPv4
		copy(h.Addr[:4], v4)
		return h
	}
	h.AddrType = AddrIPv6
	copy(h.Addr[:], ip.To16())
	return h
}

// MaxHeaderLen 是握手编码后的最大字节长度（IPv6：7 + 16 + 2 = 25 字节）。
const MaxHeaderLen = headerFixedLen + 16 + 2

// EncodeTo 将握手序列化到调用方提供的缓冲中（至少需要 MaxHeaderLen 字节），返回写入长度。
// 用于热路径栈上编码，避免堆分配。
func (h *Header) EncodeTo(dst []byte) int {
	alen := h.AddrLen()
	n := headerFixedLen + alen + 2
	copy(dst[0:4], Magic)
	dst[4] = Version
	dst[5] = h.Proto
	dst[6] = h.AddrType
	copy(dst[7:7+alen], h.Addr[:alen])
	binary.BigEndian.PutUint16(dst[7+alen:n], h.Port)
	return n
}

// Encode 序列化握手：IPv4 为 13 字节，IPv6 为 25 字节。
func (h *Header) Encode() []byte {
	b := make([]byte, headerFixedLen+h.AddrLen()+2)
	h.EncodeTo(b)
	return b
}

// ReadHeader 从连接读取并校验握手。
func ReadHeader(r io.Reader) (*Header, error) {
	var buf [headerFixedLen + 16 + 2]byte
	if _, err := io.ReadFull(r, buf[:headerFixedLen]); err != nil {
		return nil, err
	}
	if string(buf[0:4]) != Magic {
		return nil, ErrBadMagic
	}
	if buf[4] != Version {
		return nil, ErrBadVersion
	}
	h := &Header{Proto: buf[5], AddrType: buf[6]}
	if h.Proto != ProtoTCP && h.Proto != ProtoUDP && h.Proto != ProtoICMP && h.Proto != ProtoMux {
		return nil, ErrBadProto
	}
	var alen int
	switch h.AddrType {
	case AddrIPv4:
		alen = 4
	case AddrIPv6:
		alen = 16
	default:
		return nil, ErrBadAddr
	}
	rest := buf[headerFixedLen : headerFixedLen+alen+2]
	if _, err := io.ReadFull(r, rest); err != nil {
		return nil, err
	}
	copy(h.Addr[:], rest[:alen])
	h.Port = binary.BigEndian.Uint16(rest[alen:])
	return h, nil
}

// String 便于日志输出。
func (h *Header) String() string {
	switch h.Proto {
	case ProtoUDP:
		return fmt.Sprintf("udp %s", net.JoinHostPort(h.IP().String(), fmt.Sprint(h.Port)))
	case ProtoICMP:
		return fmt.Sprintf("icmp %s", h.IP().String())
	case ProtoMux:
		return "mux"
	default:
		return fmt.Sprintf("tcp %s", net.JoinHostPort(h.IP().String(), fmt.Sprint(h.Port)))
	}
}

var framePool = sync.Pool{
	New: func() any {
		b := make([]byte, 2+0xFFFF)
		return &b
	},
}

// WriteFrame 写入一个带 2 字节长度前缀的 UDP 载荷。
// 使用复用缓冲合并为单次 Write，减少系统调用并避免帧头与载荷拆包发送。
func WriteFrame(w io.Writer, payload []byte) error {
	if len(payload) > 0xFFFF {
		return ErrTooLarge
	}
	total := 2 + len(payload)
	bp := framePool.Get().(*[]byte)
	buf := *bp
	binary.BigEndian.PutUint16(buf[:2], uint16(len(payload)))
	copy(buf[2:], payload)
	_, err := w.Write(buf[:total])
	framePool.Put(bp)
	return err
}

// ReadFrame 读取一个带长度前缀的 UDP 载荷并写入 buf，返回实际长度。
// 返回的切片与 buf 共享底层数组。
func ReadFrame(r io.Reader, buf []byte) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint16(hdr[:]))
	if n > len(buf) {
		return nil, ErrTooLarge
	}
	if _, err := io.ReadFull(r, buf[:n]); err != nil {
		return nil, err
	}
	return buf[:n], nil
}
