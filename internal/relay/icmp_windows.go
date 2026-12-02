//go:build windows

package relay

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modIcmp    = windows.NewLazySystemDLL("iphlpapi.dll")
	procCreate = modIcmp.NewProc("IcmpCreateFile")
	procClose  = modIcmp.NewProc("IcmpCloseHandle")
	procSend   = modIcmp.NewProc("IcmpSendEcho2")
)

// ipStatusSuccess 是 IP_STATUS 里的成功值。
const ipStatusSuccess = 0

// ipOptionInformation 对应 Windows 的 IP_OPTION_INFORMATION。
//
// 本实现始终给 IcmpSendEcho2 传 NULL，这里只用于描述回包结构里的同名字段。
type ipOptionInformation struct {
	Ttl         uint8
	Tos         uint8
	Flags       uint8
	OptionsSize uint8
	OptionsData uintptr
}

// icmpEchoReply 对应 Windows 实际写入回包缓冲区的 ICMP_ECHO_REPLY。
//
// 注意这里和 SDK 头文件（um/IPExport.h）里的版本不一样：头文件把
// Address 写成 16 字节的 IPAddr 联合体（结构体 56 字节），但 iphlpapi
// 实际写出来的是 Address 只有 4 字节的版本（结构体 40 字节），回包数据
// 紧跟在结构体之后。实测确认：回包里的 Data 指针恒等于
// 缓冲区起始地址 + 40。
//
// 字段顺序与类型必须和系统一致，否则 Status / DataSize / Data 全是乱码。
type icmpEchoReply struct {
	Address       [4]byte
	Status        uint32
	RoundTripTime uint32
	DataSize      uint16
	Reserved      uint16
	Data          uintptr
	Options       ipOptionInformation
}

// icmpEchoReplySize 是回包结构体的实际长度，回包数据从它后面开始。
const icmpEchoReplySize = 40

// platformEcho 在 Windows 上用 iphlpapi 的 IcmpSendEcho2 发出回显请求。
//
// 不用原始套接字的原因：Windows 上创建 SOCK_RAW 需要管理员权限，
// 而 IcmpSendEcho2 普通用户就能用，对一个双击即用的桌面程序来说这是
// 决定性差别（实测本机非管理员可用）。
//
// 两个实测踩出来的要点：
//  1. 目标地址必须按「主机字节序的 4 字节整数」按值传入，不能传指针。
//     传网络序会导致发出去的包地址被反过来，外网目标全部超时。
//  2. RequestOptions 必须传 NULL。传一个 Ttl=0 的结构体会让包一出门
//     就过期，回包状态是 IP_TTL_EXPIRED_TRANSIT(11013)。
func platformEcho(target net.IP, data []byte, idSeq []byte, timeout time.Duration) ([]byte, error) {
	ip4 := target.To4()
	if ip4 == nil {
		return nil, errors.New("ICMP 目前只支持 IPv4 目标")
	}

	h, _, err := procCreate.Call()
	if h == 0 || h == ^uintptr(0) {
		return nil, fmt.Errorf("IcmpCreateFile 失败: %w", err)
	}
	defer procClose.Call(h)

	// 地址按主机字节序的 32 位整数按值传入：它在内存里的四个字节
	// 就是网络序的地址，和系统回包里 Address 字段的存法一致。
	addr := binary.LittleEndian.Uint32(ip4)

	// 回包缓冲区必须同时装下结构体和回包数据。
	bufSize := icmpEchoReplySize + len(data) + 16
	buf := make([]byte, bufSize)
	reply := (*icmpEchoReply)(unsafe.Pointer(&buf[0]))

	var dataPtr uintptr
	if len(data) > 0 {
		dataPtr = uintptr(unsafe.Pointer(&data[0]))
	}
	ms := uint32(timeout / time.Millisecond)
	if ms == 0 {
		ms = uint32(icmpEchoTimeout / time.Millisecond)
	}

	// 参数顺序按 um/IcmpAPI.h 的 IcmpSendEcho2：
	// Handle, Event, ApcRoutine, ApcContext, DestinationAddress,
	// RequestData, RequestSize, RequestOptions, ReplyBuffer, ReplySize, Timeout
	r, _, err := procSend.Call(
		h,
		0, // Event
		0, // ApcRoutine
		0, // ApcContext
		uintptr(addr),
		dataPtr,
		uintptr(len(data)),
		0, // RequestOptions：必须为 NULL
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(bufSize),
		uintptr(ms),
	)
	if r == 0 {
		// 目标不回显时部分 Windows 版本也返回 0，错误码看着像"资源不足"，
		// 容易误判成实现问题，这里把错误码单独打出来。
		var code uintptr
		if e, ok := err.(windows.Errno); ok {
			code = uintptr(e)
		}
		return nil, fmt.Errorf("IcmpSendEcho2 失败（错误码 %d，%v）：目标不回显或被拦截", code, err)
	}
	if reply.Status != ipStatusSuccess {
		return nil, fmt.Errorf("目标无应答（IP_STATUS=%d）", reply.Status)
	}
	// 应答必须来自目标本身，否则说明回显被别处应答了。
	if !bytes.Equal(reply.Address[:], ip4) {
		return nil, fmt.Errorf("回显应答地址与目标不一致（%d.%d.%d.%d）",
			reply.Address[0], reply.Address[1], reply.Address[2], reply.Address[3])
	}

	out := make([]byte, icmpHeaderLen+int(reply.DataSize))
	out[0] = icmpTypeEchoReply
	out[1] = 0
	// 校验和留 0，由手机侧统一填写。
	copy(out[4:8], idSeq)
	if int(reply.DataSize) > 0 {
		copy(out[icmpHeaderLen:], buf[icmpEchoReplySize:icmpEchoReplySize+int(reply.DataSize)])
	}
	return out, nil
}
