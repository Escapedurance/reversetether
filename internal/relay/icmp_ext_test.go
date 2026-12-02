//go:build windows

package relay

import (
	"net"
	"os"
	"testing"
	"time"
)

// TestEchoRequestExternal 直连真实外网目标，验证回显代理在真实网络下可用。
//
// 用 RVT_ICMP_EXT=1 开启：CI 与离线环境没有外网，默认跳过。
func TestEchoRequestExternal(t *testing.T) {
	if testing.Short() || envDisabled("RVT_ICMP_EXT") {
		t.Skip("外网回显测试默认跳过，设 RVT_ICMP_EXT=1 开启")
	}

	for _, target := range []string{"223.5.5.5", "8.8.8.8"} {
		req := make([]byte, icmpHeaderLen+5)
		req[0] = icmpTypeEchoRequest
		req[4] = 0x12
		req[6] = 0x34
		copy(req[icmpHeaderLen:], "hello")

		start := time.Now()
		reply, err := echoRequest(net.ParseIP(target), req, 5*time.Second)
		if err != nil {
			t.Errorf("%s 回显失败: %v", target, err)
			continue
		}
		t.Logf("%s 回显成功，耗时 %v，数据 %q", target, time.Since(start), reply[icmpHeaderLen:])
	}
}

func envDisabled(name string) bool {
	return os.Getenv(name) == ""
}
