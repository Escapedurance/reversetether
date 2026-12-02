//go:build windows

package relay

import (
	"bytes"
	"net"
	"testing"
	"time"
)

// TestEchoRequestLoopback 用真实的 IcmpSendEcho2 打一次回环回显。
//
// 这条测试覆盖了 Windows 实现里最容易错的三处：目标地址的字节序、
// RequestOptions 必须传 NULL、回包结构体的字段偏移。
func TestEchoRequestLoopback(t *testing.T) {
	req := make([]byte, icmpHeaderLen+5)
	req[0] = icmpTypeEchoRequest
	req[1] = 0
	req[4] = 0x12 // id
	req[6] = 0x34 // seq
	copy(req[icmpHeaderLen:], "hello")

	reply, err := echoRequest(net.IPv4(127, 0, 0, 1), req, 3*time.Second)
	if err != nil {
		t.Fatalf("echoRequest 失败: %v", err)
	}
	if len(reply) != icmpHeaderLen+5 {
		t.Fatalf("应答长度 = %d，期望 %d", len(reply), icmpHeaderLen+5)
	}
	if reply[0] != icmpTypeEchoReply {
		t.Errorf("应答 type = %d，期望 %d", reply[0], icmpTypeEchoReply)
	}
	if !bytes.Equal(reply[4:8], req[4:8]) {
		t.Errorf("应答 id/seq = %x，期望沿用请求的 %x", reply[4:8], req[4:8])
	}
	if string(reply[icmpHeaderLen:]) != "hello" {
		t.Errorf("应答数据 = %q，期望 %q", reply[icmpHeaderLen:], "hello")
	}
	// 校验和必须由手机侧重算，这里应为 0。
	if reply[2] != 0 || reply[3] != 0 {
		t.Errorf("应答校验和应为 0，实际 = %x", reply[2:4])
	}
}

// TestEchoRequestRejectsBadInput 确认非法输入被挡住，不会发出畸形包。
func TestEchoRequestRejectsBadInput(t *testing.T) {
	short := make([]byte, 4)
	if _, err := echoRequest(net.IPv4(127, 0, 0, 1), short, time.Second); err == nil {
		t.Error("过短的 ICMP 报文应当报错")
	}

	notEcho := make([]byte, icmpHeaderLen)
	notEcho[0] = 3 // destination unreachable
	if _, err := echoRequest(net.IPv4(127, 0, 0, 1), notEcho, time.Second); err == nil {
		t.Error("非回显请求应当报错")
	}
}
