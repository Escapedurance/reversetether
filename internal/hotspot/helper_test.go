package hotspot

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHelperServerAuthAndRPC(t *testing.T) {
	token, err := generateHelperToken()
	if err != nil {
		t.Fatalf("generateHelperToken: %v", err)
	}
	mgr := NewManager(nil)
	srv, err := NewHelperServer(mgr, token)
	if err != nil {
		t.Fatalf("NewHelperServer: %v", err)
	}
	go func() { _ = srv.Serve() }()
	defer srv.Close()

	// 1. 缺少令牌或错误令牌必须返回 401
	reqNoToken, _ := http.NewRequest(http.MethodPost, "http://"+srv.Addr()+"/rpc/ping", strings.NewReader(`{}`))
	respNoToken, err := http.DefaultClient.Do(reqNoToken)
	if err != nil {
		t.Fatalf("do no-token request: %v", err)
	}
	respNoToken.Body.Close()
	if respNoToken.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无令牌状态码 = %d, 期望 401", respNoToken.StatusCode)
	}

	reqBadToken, _ := http.NewRequest(http.MethodPost, "http://"+srv.Addr()+"/rpc/ping", strings.NewReader(`{}`))
	reqBadToken.Header.Set(helperTokenHeader, "wrong-token")
	respBadToken, err := http.DefaultClient.Do(reqBadToken)
	if err != nil {
		t.Fatalf("do bad-token request: %v", err)
	}
	respBadToken.Body.Close()
	if respBadToken.StatusCode != http.StatusUnauthorized {
		t.Fatalf("错误令牌状态码 = %d, 期望 401", respBadToken.StatusCode)
	}

	// 2. GET 方法必须返回 405
	respGet, err := http.Get("http://" + srv.Addr() + "/rpc/ping")
	if err != nil {
		t.Fatalf("do GET request: %v", err)
	}
	respGet.Body.Close()
	if respGet.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET 方法状态码 = %d, 期望 405", respGet.StatusCode)
	}

	// 3. 合法客户端可完成 Ping 与 Manager 代理调用
	client := newHelperClient(srv.Addr(), token)
	if _, err := client.Ping(); err != nil {
		t.Fatalf("Ping 失败: %v", err)
	}

	proxyMgr := NewManager(nil)
	proxyMgr.attachHelper(client)
	if _, err := proxyMgr.ConfigureSecurity(SecurityConfig{
		HostShield:       true,
		RebindingDefense: true,
	}); err != nil {
		// 非管理员沙箱下防火墙规则调用可能返回权限错误，但 RPC 通道本身必须可达且返回业务语义错误而非解码/鉴权错误
		if strings.Contains(err.Error(), "unauthorized") || strings.Contains(err.Error(), "decode") {
			t.Fatalf("RPC 通道异常: %v", err)
		}
	}

	// 4. Shutdown 应触发辅助进程优雅退出
	proxyMgr.Shutdown()
	select {
	case <-srv.doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown 后 HelperServer 未在预期时间内退出")
	}
}

func TestFirewallLedgerRoundTrip(t *testing.T) {
	path := t.TempDir() + "/fw-rules-ledger.json"
	if got := loadFWLedger(path); len(got) != 0 {
		t.Fatalf("不存在的台账应返回空，实际=%v", got)
	}
	rules := map[string]bool{
		"RVT_Allow_DNS_UDP_53":  true,
		"RVT_Block_In_10.0.0.2": true,
	}
	if err := saveFWLedger(path, rules); err != nil {
		t.Fatalf("saveFWLedger: %v", err)
	}
	got := loadFWLedger(path)
	if len(got) != 2 || got[0] != "RVT_Allow_DNS_UDP_53" || got[1] != "RVT_Block_In_10.0.0.2" {
		t.Fatalf("loadFWLedger = %v", got)
	}
	if err := saveFWLedger(path, map[string]bool{}); err != nil {
		t.Fatalf("clear ledger: %v", err)
	}
	if got := loadFWLedger(path); len(got) != 0 {
		t.Fatalf("清空后台账应为空，实际=%v", got)
	}
}
