package webapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Escapedurance/reversetether/internal/app"
)

func TestSecurityHeadersAndDNSRebinding(t *testing.T) {
	_, srv := newTestServer(t)

	// 正常请求应携带安全响应头
	resp, err := srv.Client().Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	resp.Body.Close()
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("缺少 nosniff 头")
	}
	if resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Errorf("缺少 DENY 头")
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("缺少 no-store 头")
	}

	// 伪造 Host（DNS 重绑定）应被拦截
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/state", nil)
	req.Host = "evil.example.com:8787"
	resp2, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusForbidden {
		t.Errorf("非本机 Host 状态码 = %d, 期望 403", resp2.StatusCode)
	}
}

func TestCSRFProtection(t *testing.T) {
	_, srv := newTestServer(t)

	// 跨站 Origin
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/stop", strings.NewReader(`{}`))
	req.Header.Set("Origin", "https://attacker.example")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("跨站 Origin 状态码 = %d, 期望 403", resp.StatusCode)
	}

	// Sec-Fetch-Site: cross-site
	req2, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/stop", strings.NewReader(`{}`))
	req2.Header.Set("Sec-Fetch-Site", "cross-site")
	resp2, err := srv.Client().Do(req2)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site 状态码 = %d, 期望 403", resp2.StatusCode)
	}
}

func TestInputValidationAndBodyLimit(t *testing.T) {
	_, srv := newTestServer(t)

	cases := []string{
		`{"port":99999}`,
		`{"dns":"1.1.1.1; rm -rf /"}`,
		`{"serial":"abc;id"}`,
		`{"waitSec":999}`,
	}
	for _, body := range cases {
		resp, err := srv.Client().Post(srv.URL+"/api/config", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("请求失败: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("非法输入 %s 状态码 = %d, 期望 400", body, resp.StatusCode)
		}
	}

	// 超大请求体 (> 64 KiB)
	huge := `{"serial":"` + strings.Repeat("a", 70*1024) + `"}`
	resp, err := srv.Client().Post(srv.URL+"/api/config", "application/json", strings.NewReader(huge))
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("超大请求体状态码 = %d, 期望 400", resp.StatusCode)
	}
}

func TestSessionTokenAuth(t *testing.T) {
	s := New(app.New(), nil)
	token, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	s.SetAuthToken(token)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	// 1. /api/health 免鉴权
	resp, err := srv.Client().Get(srv.URL + "/api/health")
	if err != nil {
		t.Fatalf("health 请求失败: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/health 状态码 = %d, 期望 200", resp.StatusCode)
	}

	// 2. 无令牌调用 /api/state 与 /api/start 必须返回 401
	for _, ep := range []struct{ method, path string }{
		{http.MethodGet, "/api/state"},
		{http.MethodPost, "/api/start"},
		{http.MethodPost, "/api/config"},
		{http.MethodGet, "/api/events"},
	} {
		req, _ := http.NewRequest(ep.method, srv.URL+ep.path, strings.NewReader(`{}`))
		r, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("%s %s 失败: %v", ep.method, ep.path, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Errorf("无令牌 %s %s 状态码 = %d, 期望 401", ep.method, ep.path, r.StatusCode)
		}
	}

	// 3. 错误令牌应返回 401
	reqBad, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/state", nil)
	reqBad.Header.Set("X-RVT-Token", "wrong-token")
	rBad, _ := srv.Client().Do(reqBad)
	rBad.Body.Close()
	if rBad.StatusCode != http.StatusUnauthorized {
		t.Errorf("错误令牌状态码 = %d, 期望 401", rBad.StatusCode)
	}

	// 4. 正确 X-RVT-Token 放行
	reqOK, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/state", nil)
	reqOK.Header.Set("X-RVT-Token", token)
	rOK, _ := srv.Client().Do(reqOK)
	rOK.Body.Close()
	if rOK.StatusCode != http.StatusOK {
		t.Errorf("正确 X-RVT-Token 状态码 = %d, 期望 200", rOK.StatusCode)
	}

	// 5. 正确 Bearer Token 放行
	reqBearer, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/state", nil)
	reqBearer.Header.Set("Authorization", "Bearer "+token)
	rBearer, _ := srv.Client().Do(reqBearer)
	rBearer.Body.Close()
	if rBearer.StatusCode != http.StatusOK {
		t.Errorf("正确 Bearer 状态码 = %d, 期望 200", rBearer.StatusCode)
	}

	// 6. 正确 Cookie 放行
	reqCookie, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/state", nil)
	reqCookie.AddCookie(&http.Cookie{Name: authCookieName, Value: token})
	rCookie, _ := srv.Client().Do(reqCookie)
	rCookie.Body.Close()
	if rCookie.StatusCode != http.StatusOK {
		t.Errorf("正确 Cookie 状态码 = %d, 期望 200", rCookie.StatusCode)
	}

	// 7. 带 ?token= 访问首页应种下 HttpOnly/SameSite=Strict Cookie 并 302 剥离 URL 令牌
	noRedirectClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	rBoot, err := noRedirectClient.Get(srv.URL + "/?token=" + token + "&tab=logs")
	if err != nil {
		t.Fatalf("bootstrap 请求失败: %v", err)
	}
	rBoot.Body.Close()
	if rBoot.StatusCode != http.StatusFound {
		t.Fatalf("带 token 访问首页状态码 = %d, 期望 302", rBoot.StatusCode)
	}
	loc := rBoot.Header.Get("Location")
	if strings.Contains(loc, "token=") || loc != "/?tab=logs" {
		t.Errorf("重定向 Location = %q, 期望 /?tab=logs 且不含 token", loc)
	}
	var gotCookie *http.Cookie
	for _, c := range rBoot.Cookies() {
		if c.Name == authCookieName {
			gotCookie = c
			break
		}
	}
	if gotCookie == nil || !gotCookie.HttpOnly || gotCookie.SameSite != http.SameSiteStrictMode || gotCookie.Value != token {
		t.Errorf("种下的鉴权 Cookie 不符合预期: %+v", gotCookie)
	}
}
