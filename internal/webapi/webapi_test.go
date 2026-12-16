package webapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Escapedurance/reversetether/internal/api"
	"github.com/Escapedurance/reversetether/internal/app"
)

// newTestServer 起一个只提供 API 的测试服务。
func newTestServer(t *testing.T) (*app.Manager, *httptest.Server) {
	t.Helper()
	mgr := app.New()
	srv := httptest.NewServer(New(mgr, nil).Handler())
	t.Cleanup(srv.Close)
	return mgr, srv
}

// TestStateEndpoint 验证 /api/state 返回结构完整的状态。
func TestStateEndpoint(t *testing.T) {
	_, srv := newTestServer(t)

	resp, err := srv.Client().Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d, 期望 200", resp.StatusCode)
	}

	var st api.State
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if st.Version == "" {
		t.Error("状态里应包含版本号")
	}
	if len(st.Available) != 1 {
		t.Errorf("可用模式数 = %d, 期望 1", len(st.Available))
	}
	if st.Config.Port == 0 {
		t.Error("状态里应包含默认端口配置")
	}
}

// TestStartRejectsUnknownMode 验证启动接口的参数校验。
//
// 这里刻意用「未知模式」而不是 proxy 模式：proxy 模式的启动会真的执行
// adb reverse 和 settings put global http_proxy，在连着真机的开发机上
// 会直接把手机的系统代理改掉；测试结束后没人清理，手机会一直指向一个
// 已经不存在的端口 —— 表现为所有应用断网，而手机本身网络完全正常。
// 单元测试绝不能有这种副作用。
func TestStartRejectsUnknownMode(t *testing.T) {
	_, srv := newTestServer(t)

	body := `{"mode":"no-such-mode","port":31416,"proxyPort":31418,"dns":"","waitSec":0,"serial":""}`
	resp, err := srv.Client().Post(srv.URL+"/api/start", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()

	var r api.Response
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if r.OK {
		t.Fatal("未知模式不应启动成功")
	}
	if r.Error == "" {
		t.Error("启动失败时应返回错误说明")
	}
}

// TestStopWithoutStart 验证未启动时停止接口不报错。
func TestStopWithoutStart(t *testing.T) {
	_, srv := newTestServer(t)

	resp, err := srv.Client().Post(srv.URL+"/api/stop", "application/json", strings.NewReader(`{"mode":"proxy"}`))
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()

	var r api.Response
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if !r.OK {
		t.Errorf("未启动时停止应成功，实际: %s", r.Error)
	}
}

// TestConfigEndpoint 验证配置可以写入并回读。
func TestConfigEndpoint(t *testing.T) {
	mgr, srv := newTestServer(t)

	body := `{"mode":"apk","port":40000,"dns":"1.1.1.1","waitSec":15,"serial":"abc123"}`
	resp, err := srv.Client().Post(srv.URL+"/api/config", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()

	cfg := mgr.Config()
	if cfg.Mode != api.ModeAPK {
		t.Errorf("模式 = %q, 期望 apk", cfg.Mode)
	}
	if cfg.Port != 40000 {
		t.Errorf("端口 = %d, 期望 40000", cfg.Port)
	}
	if cfg.DNS != "1.1.1.1" {
		t.Errorf("DNS = %q, 期望 1.1.1.1", cfg.DNS)
	}
	if mgr.Serial() != "abc123" {
		t.Errorf("序列号 = %q, 期望 abc123", mgr.Serial())
	}
}

// TestConfigModeValidation 验证仅接受 apk / root 模式，拒绝已废弃的 proxy 或非法值。
func TestConfigModeValidation(t *testing.T) {
	mgr, srv := newTestServer(t)

	body := `{"mode":"apk","port":40000,"dns":"1.1.1.1","waitSec":15}`
	resp, err := srv.Client().Post(srv.URL+"/api/config", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	resp.Body.Close()
	if got := mgr.Config().Mode; got != api.ModeAPK {
		t.Errorf("模式 = %q, 期望 apk", got)
	}

	bad := `{"mode":"proxy","port":40000,"waitSec":15}`
	resp2, err := srv.Client().Post(srv.URL+"/api/config", "application/json", strings.NewReader(bad))
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusBadRequest {
		t.Errorf("非法模式的状态码 = %d, 期望 400", resp2.StatusCode)
	}
}

// TestLogsEndpoint 验证日志接口能返回历史条目。
func TestLogsEndpoint(t *testing.T) {
	mgr, srv := newTestServer(t)
	mgr.Hub().Info("第一条消息")
	mgr.Hub().Warn("第二条消息")

	resp, err := srv.Client().Get(srv.URL + "/api/logs")
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()

	var entries []api.LogEntry
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if len(entries) < 2 {
		t.Fatalf("日志条数 = %d, 期望至少 2", len(entries))
	}
	if entries[0].Level != "info" {
		t.Errorf("首条级别 = %q, 期望 info", entries[0].Level)
	}
}

// TestMethodNotAllowed 验证错误的方法被拒绝。
func TestMethodNotAllowed(t *testing.T) {
	_, srv := newTestServer(t)

	resp, err := srv.Client().Post(srv.URL+"/api/state", "application/json", nil)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("状态码 = %d, 期望 405", resp.StatusCode)
	}
}

// TestEventsStream 验证 SSE 事件流能推送到状态与日志。
func TestEventsStream(t *testing.T) {
	mgr, srv := newTestServer(t)
	mgr.Hub().Info("流式测试消息")

	resp, err := srv.Client().Get(srv.URL + "/api/events")
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, 期望包含 text/event-stream", ct)
	}

	buf := make([]byte, 4096)
	n, err := resp.Body.Read(buf)
	if err != nil && n == 0 {
		t.Fatalf("读取事件流失败: %v", err)
	}
	text := string(buf[:n])
	if !strings.Contains(text, "event: state") {
		t.Errorf("事件流应包含 state 事件，实际内容: %q", text)
	}
}

// TestHealthTiming 确认状态接口在合理时间内返回（防止路由死锁）。
func TestHealthTiming(t *testing.T) {
	_, srv := newTestServer(t)

	client := &http.Client{Timeout: 3 * time.Second}
	start := time.Now()
	resp, err := client.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	resp.Body.Close()

	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("状态接口耗时 %v, 过慢", elapsed)
	}
}

func TestAttachmentsEndpoints(t *testing.T) {
	_, srv := newTestServer(t)

	resp, err := srv.Client().Post(srv.URL+"/api/attachments/check", "application/json", strings.NewReader(`{"serial":""}`))
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d, 期望 200", resp.StatusCode)
	}
	var st api.AttachmentsState
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if len(st.Items) != 1 {
		t.Errorf("附件条目数 = %d, 期望 1", len(st.Items))
	}

	// 非法 serial 必须被拦截。
	badResp, err := srv.Client().Post(srv.URL+"/api/attachments/check", "application/json", strings.NewReader(`{"serial":"bad;rm"}`))
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Errorf("非法序列号状态码 = %d, 期望 400", badResp.StatusCode)
	}

	// 无设备时更新应返回 409 且 ok=false。
	updResp, err := srv.Client().Post(srv.URL+"/api/attachments/update", "application/json", strings.NewReader(`{"serial":"","target":"all"}`))
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer updResp.Body.Close()
	if updResp.StatusCode != http.StatusConflict {
		t.Errorf("无设备更新状态码 = %d, 期望 409", updResp.StatusCode)
	}
}
