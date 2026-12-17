//go:build windows

package hotspot

import (
	"os"
	"testing"
)

func TestQueryReturnsConsistentStatus(t *testing.T) {
	st, err := Query()
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if st.Supported && st.MaxClients <= 0 {
		t.Fatalf("支持热点时 MaxClients 应大于 0: %+v", st)
	}
	if !st.Supported && st.Running {
		t.Fatalf("不支持热点时不应处于运行状态: %+v", st)
	}
}

func TestStartStopOnRealAdapter(t *testing.T) {
	if os.Getenv("RVT_HOTSPOT_E2E") != "1" {
		t.Skip("会真实开启热点，设置 RVT_HOTSPOT_E2E=1 后运行")
	}
	before, err := Query()
	if err != nil || !before.Supported {
		t.Skipf("本机不支持分享 WiFi: %+v %v", before, err)
	}
	if before.Running {
		t.Skip("热点已在运行，避免干扰")
	}
	st, err := Start(Config{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _, _ = Stop() })
	if !st.Running || st.Error != "" {
		t.Fatalf("Start 之后应处于运行状态: %+v", st)
	}
	again, err := Query()
	if err != nil || !again.Running {
		t.Fatalf("Query 应与 Start 一致: %+v %v", again, err)
	}
	st, err = Stop()
	if err != nil || st.Running {
		t.Fatalf("Stop 之后应已关闭: %+v %v", st, err)
	}
}
