//go:build !windows

package relay

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"time"
)

// platformEcho 在非 Windows 平台上用原始 ICMP 套接字发回显请求。
//
// Linux/macOS 上创建原始套接字需要 root 或 CAP_NET_RAW，因此这里在
// 权限不足时会明确报错，而不是让 ping 静默失败。
func platformEcho(target net.IP, data []byte, idSeq []byte, timeout time.Duration) ([]byte, error) {
	ip4 := target.To4()
	if ip4 == nil {
		return nil, errors.New("ICMP 目前只支持 IPv4 目标")
	}

	conn, err := net.ListenPacket("ip4:icmp", "0.0.0.0")
	if err != nil {
		return nil, fmt.Errorf("打开 ICMP 套接字失败（需要 root 或 CAP_NET_RAW 权限）: %w", err)
	}
	defer func() { _ = conn.Close() }()

	// 校验和留 0：原始 ICMP 套接字由内核计算。
	msg := make([]byte, icmpHeaderLen+len(data))
	msg[0] = icmpTypeEchoRequest
	msg[1] = 0
	copy(msg[4:8], idSeq)
	copy(msg[icmpHeaderLen:], data)

	if _, err := conn.WriteTo(msg, &net.IPAddr{IP: ip4}); err != nil {
		return nil, fmt.Errorf("发送 ICMP 回显请求失败: %w", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	buf := make([]byte, 1500)
	for {
		n, _, err := conn.ReadFrom(buf)
		if err != nil {
			return nil, fmt.Errorf("等待 ICMP 回显应答超时: %w", err)
		}
		if n < icmpHeaderLen || buf[0] != icmpTypeEchoReply {
			continue
		}
		if !bytes.Equal(buf[4:8], idSeq) {
			continue // 不是我们那次请求的回显
		}
		out := make([]byte, n)
		copy(out, buf[:n])
		// 源目的地址在隧道里会被改写，校验和交给手机侧重算。
		out[2], out[3] = 0, 0
		return out, nil
	}
}
