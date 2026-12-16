package webapi_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"github.com/Escapedurance/reversetether/internal/api"
	"github.com/Escapedurance/reversetether/internal/app"
	"github.com/Escapedurance/reversetether/internal/assets"
	"github.com/Escapedurance/reversetether/internal/webapi"
)

func TestWebAPIEndToEndFlow(t *testing.T) {
	mgr := app.New()
	defer mgr.Stop()

	token, err := webapi.GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}

	srv := webapi.New(mgr, assets.FS())
	srv.SetAuthToken(token)
	addr, err := srv.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	baseURL := "http://" + addr

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar: %v", err)
	}
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}

	// 1. 未鉴权访问 /api/health 应通过，/api/state 应返回 401。
	resp, err := client.Get(baseURL + "/api/health")
	if err != nil {
		t.Fatalf("GET /api/health: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/health status = %d, want 200", resp.StatusCode)
	}

	resp, err = client.Get(baseURL + "/api/state")
	if err != nil {
		t.Fatalf("GET /api/state unauth: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth /api/state status = %d, want 401", resp.StatusCode)
	}

	// 2. 通过入口 URL 携带 token 加载内嵌前端，验证 CSP、no-cache 与 Cookie 种入。
	resp, err = client.Get(baseURL + "/?token=" + token)
	if err != nil {
		t.Fatalf("GET /?token=...: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(body), "<div id=\"root\">") {
		t.Fatalf("index.html 缺少 #root 挂载点")
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Fatalf("缺少预期的 CSP 响应头: %q", csp)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("index.html Cache-Control = %q, want no-cache", cc)
	}

	// 3. 凭借自动种入的 HttpOnly Cookie 保存配置并读回状态验证。
	cfgBody, _ := json.Marshal(api.ConfigRequest{
		Mode:    api.ModeAPK,
		Port:    31420,
		DNS:     "223.5.5.5",
		WaitSec: 15,
	})
	resp, err = client.Post(baseURL+"/api/config", "application/json", bytes.NewReader(cfgBody))
	if err != nil {
		t.Fatalf("POST /api/config: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/config status = %d, want 200", resp.StatusCode)
	}

	resp, err = client.Get(baseURL + "/api/state")
	if err != nil {
		t.Fatalf("GET /api/state: %v", err)
	}
	var st api.State
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		resp.Body.Close()
		t.Fatalf("decode /api/state: %v", err)
	}
	resp.Body.Close()
	if st.Config.Mode != api.ModeAPK || st.Config.Port != 31420 || st.Config.DNS != "223.5.5.5" {
		t.Fatalf("配置未生效: %+v", st.Config)
	}
	if len(st.Available) != 1 || st.Available[0].ID != api.ModeAPK {
		t.Fatalf("可用模式不符合仅保留 App 模式约束: %+v", st.Available)
	}
	if len(st.Attachments.Items) != 1 || st.Attachments.Items[0].ID != "apk" {
		t.Fatalf("状态中附件清单异常: %+v", st.Attachments)
	}

	// 3b. 验证已移除的 root 模式被接口拒绝。
	rootResp, err := client.Post(baseURL+"/api/config", "application/json", strings.NewReader(`{"mode":"root","port":31416}`))
	if err != nil {
		t.Fatalf("POST /api/config root: %v", err)
	}
	rootResp.Body.Close()
	if rootResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("已移除的 root 模式应返回 400，实际 %d", rootResp.StatusCode)
	}

	// 3c. 验证附件检查与更新端点（含合法请求与参数校验）。
	checkResp, err := client.Post(baseURL+"/api/attachments/check", "application/json", strings.NewReader(`{"serial":""}`))
	if err != nil {
		t.Fatalf("POST /api/attachments/check: %v", err)
	}
	var att api.AttachmentsState
	if err := json.NewDecoder(checkResp.Body).Decode(&att); err != nil {
		checkResp.Body.Close()
		t.Fatalf("decode /api/attachments/check: %v", err)
	}
	checkResp.Body.Close()
	if checkResp.StatusCode != http.StatusOK || len(att.Items) != 1 || att.Items[0].ID != "apk" {
		t.Fatalf("附件检查响应异常: status=%d body=%+v", checkResp.StatusCode, att)
	}

	badCheckResp, err := client.Post(baseURL+"/api/attachments/check", "application/json", strings.NewReader(`{"serial":"bad;cmd"}`))
	if err != nil {
		t.Fatalf("POST /api/attachments/check bad serial: %v", err)
	}
	badCheckResp.Body.Close()
	if badCheckResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法序列号应返回 400，实际 %d", badCheckResp.StatusCode)
	}

	badUpdateResp, err := client.Post(baseURL+"/api/attachments/update", "application/json", strings.NewReader(`{"serial":"","target":"rvtdev"}`))
	if err != nil {
		t.Fatalf("POST /api/attachments/update invalid target: %v", err)
	}
	badUpdateResp.Body.Close()
	if badUpdateResp.StatusCode != http.StatusConflict {
		t.Fatalf("不支持的目标或无设备更新应返回 409，实际 %d", badUpdateResp.StatusCode)
	}

	// 4. 订阅 SSE 事件流，验证初始 state/boot 与实时日志推送，并验证 Close 立即退出。
	sseClient := &http.Client{Jar: jar}
	sseResp, err := sseClient.Get(baseURL + "/api/events")
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/events status = %d, want 200", sseResp.StatusCode)
	}

	const probeMsg = "e2e-live-log-probe"
	go func() {
		time.Sleep(50 * time.Millisecond)
		mgr.Hub().Info("%s", probeMsg)
	}()

	reader := bufio.NewReader(sseResp.Body)
	gotState := false
	gotBoot := false
	gotLiveLog := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && (!gotState || !gotBoot || !gotLiveLog) {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("读取 SSE 失败: %v", err)
		}
		if strings.HasPrefix(line, "event: state") {
			gotState = true
		} else if strings.HasPrefix(line, "event: boot") {
			gotBoot = true
		} else if strings.Contains(line, probeMsg) {
			gotLiveLog = true
		}
	}
	if !gotState || !gotBoot || !gotLiveLog {
		t.Fatalf("SSE 事件不完整: state=%v boot=%v liveLog=%v", gotState, gotBoot, gotLiveLog)
	}

	// 5. 活跃 SSE 连接存在时调用 Close，应在 500ms 内迅速返回而非阻塞至 2 秒超时。
	closeStart := time.Now()
	srv.Close()
	if elapsed := time.Since(closeStart); elapsed > 500*time.Millisecond {
		t.Fatalf("存在活跃 SSE 连接时 Server.Close 耗时过长: %v", elapsed)
	}
}
