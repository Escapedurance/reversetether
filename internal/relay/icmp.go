package relay

import (
	"errors"
	"fmt"
	"net"
	"time"
)

// ICMP 报文相关的常量。
const (
	// icmpTypeEchoRequest 是 ICMP 回显请求（ping）。
	icmpTypeEchoRequest = 8
	// icmpTypeEchoReply 是 ICMP 回显应答。
	icmpTypeEchoReply = 0
	// icmpHeaderLen 是 ICMP 报文头长度：type、code、checksum、id、seq。
	icmpHeaderLen = 8
	// icmpEchoTimeout 是等待目标回显应答的最长时间。
	icmpEchoTimeout = 3 * time.Second
)

// echoRequest 把一条 ICMP 回显请求发给目标，并返回回显应答报文。
//
// req 是完整的 ICMP 报文（type/code/checksum/id/seq/data）。返回值是
// 同样格式的回显应答，其中校验和留 0，由手机侧统一填写。
//
// 注意 id/seq 沿用原请求：应答必须能被手机内核匹配到那条待决请求，
// 否则 ping 依然会超时。
func echoRequest(target net.IP, req []byte, timeout time.Duration) ([]byte, error) {
	if len(req) < icmpHeaderLen {
		return nil, errors.New("ICMP 报文长度不足")
	}
	if req[0] != icmpTypeEchoRequest {
		return nil, fmt.Errorf("不是 ICMP 回显请求（type=%d）", req[0])
	}
	return platformEcho(target, req[icmpHeaderLen:], req[4:8], timeout)
}
