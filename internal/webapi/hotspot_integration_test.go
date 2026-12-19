package webapi_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/Escapedurance/reversetether/internal/app"
	"github.com/Escapedurance/reversetether/internal/hotspot"
	"github.com/Escapedurance/reversetether/internal/webapi"
)

type hotspotEnv struct {
	base   string
	token  string
	client *http.Client
}

func newHotspotEnv(t *testing.T, inject bool) hotspotEnv {
	t.Helper()
	mgr := app.New()
	t.Cleanup(func() { _ = mgr.Stop() })
	token, err := webapi.GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	srv := webapi.New(mgr, nil)
	srv.SetAuthToken(token)
	if inject {
		srv.SetHotspot(webapi.HotspotOps{Query: hotspot.Query, Start: hotspot.Start, Stop: hotspot.Stop})
	}
	addr, err := srv.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	t.Cleanup(srv.Close)
	return hotspotEnv{base: "http://" + addr, token: token, client: &http.Client{Timeout: 60 * time.Second}}
}

func (e hotspotEnv) do(t *testing.T, method, path string, body any, withToken bool) *http.Response {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(method, e.base+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if withToken {
		req.Header.Set("X-RVT-Token", e.token)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestHotspotRequiresAuth(t *testing.T) {
	e := newHotspotEnv(t, true)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/hotspot"},
		{http.MethodPost, "/api/hotspot/start"},
		{http.MethodPost, "/api/hotspot/stop"},
	} {
		if got := e.do(t, c.method, c.path, map[string]string{}, false).StatusCode; got != http.StatusUnauthorized {
			t.Fatalf("%s %s 无令牌 status = %d, want 401", c.method, c.path, got)
		}
	}
}

func TestHotspotNotInjectedReturns501(t *testing.T) {
	e := newHotspotEnv(t, false)
	if got := e.do(t, http.MethodGet, "/api/hotspot", nil, true).StatusCode; got != http.StatusNotImplemented {
		t.Fatalf("未注入实现时 status = %d, want 501", got)
	}
}

func TestHotspotStartRejectsInvalidInput(t *testing.T) {
	e := newHotspotEnv(t, true)
	cases := []map[string]string{
		{"ssid": "rvt-test", "password": "1234567"},
		{"ssid": "", "password": "Test12345"},
		{"ssid": "rvt-test", "password": ""},
	}
	for _, c := range cases {
		if got := e.do(t, http.MethodPost, "/api/hotspot/start", c, true).StatusCode; got != http.StatusBadRequest {
			t.Fatalf("非法输入 %v status = %d, want 400", c, got)
		}
	}
}

func TestHotspotMethodNotAllowed(t *testing.T) {
	e := newHotspotEnv(t, true)
	if got := e.do(t, http.MethodPost, "/api/hotspot", map[string]string{}, true).StatusCode; got != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/hotspot status = %d, want 405", got)
	}
	if got := e.do(t, http.MethodGet, "/api/hotspot/start", nil, true).StatusCode; got != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/hotspot/start status = %d, want 405", got)
	}
}

func TestHotspotQueryUsesCache(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅 Windows 实现了热点查询")
	}
	e := newHotspotEnv(t, true)
	var first, second hotspot.Status
	resp := e.do(t, http.MethodGet, "/api/hotspot", nil, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("首次查询 status = %d, want 200", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&first); err != nil {
		t.Fatalf("解析首次响应: %v", err)
	}
	begin := time.Now()
	resp = e.do(t, http.MethodGet, "/api/hotspot", nil, true)
	if err := json.NewDecoder(resp.Body).Decode(&second); err != nil {
		t.Fatalf("解析第二次响应: %v", err)
	}
	if elapsed := time.Since(begin); elapsed > time.Second {
		t.Fatalf("缓存窗口内的第二次查询耗时 %v，应直接返回缓存", elapsed)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("缓存窗口内两次结果不一致: %+v vs %+v", first, second)
	}
}

func TestHotspotExtendedRoutesRequireAuth(t *testing.T) {
	e := newHotspotEnv(t, true)
	for _, path := range []string{
		"/api/hotspot/client/block",
		"/api/hotspot/wired/start",
		"/api/hotspot/wired/stop",
		"/api/hotspot/proxy",
		"/api/hotspot/dns",
		"/api/hotspot/elevate",
	} {
		if got := e.do(t, http.MethodPost, path, map[string]any{}, false).StatusCode; got != http.StatusUnauthorized {
			t.Fatalf("POST %s 无令牌 status = %d, want 401", path, got)
		}
	}
}
