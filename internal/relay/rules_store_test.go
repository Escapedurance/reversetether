package relay

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseDirectDomainsAndCIDR(t *testing.T) {
	domText := strings.Join([]string{
		"# comment line",
		"domain:example-cn.com",
		"full:api.custom-cn.org",
		"DOMAIN-SUFFIX,shop-cn.net,DIRECT",
		"+.cdn-cn.io@cn",
		"regexp:^foo.*$",
		"keyword:ignoreme",
		"127.0.0.1",
		"plain-cn.cn",
	}, "\n")

	got := parseDirectDomainsText(strings.NewReader(domText))
	for _, want := range []string{"example-cn.com", "api.custom-cn.org", "shop-cn.net", "cdn-cn.io", "plain-cn.cn"} {
		if _, ok := got[want]; !ok {
			t.Errorf("parseDirectDomainsText 缺少预期域名 %q", want)
		}
	}
	if len(got) != 5 {
		t.Errorf("parseDirectDomainsText len = %d, want 5 (%v)", len(got), got)
	}

	cidrText := strings.Join([]string{
		"# header",
		"198.51.100.0/25",
		"198.51.100.128/25", // 与上一条相邻，应合并为一个 /24
		"IP-CIDR,203.0.113.0/24,no-resolve",
	}, "\n")
	ranges := parseCIDRListText(strings.NewReader(cidrText))
	if len(ranges) != 2 {
		t.Fatalf("parseCIDRListText 合并后应为 2 段，实际 %d", len(ranges))
	}
}

func TestUpdateOnlineRulesHotReloadAndReset(t *testing.T) {
	tmpDir := t.TempDir()
	rulesStateMu.Lock()
	oldOverride := rulesDirOverride
	rulesDirOverride = tmpDir
	rulesStateMu.Unlock()
	t.Cleanup(func() {
		_ = ResetCachedRules()
		rulesStateMu.Lock()
		rulesDirOverride = oldOverride
		rulesStateMu.Unlock()
	})

	domSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("domain:hotreload-cn-test.example\nfull:sub.hotreload.cn\n"))
	}))
	defer domSrv.Close()

	cidrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("198.51.100.0/24\n203.0.113.0/24\n"))
	}))
	defer cidrSrv.Close()

	if isDomesticHost("a.hotreload-cn-test.example") {
		t.Fatal("更新前不应命中外部测试域名")
	}
	if isGeoIPCN(net.ParseIP("198.51.100.42")) {
		t.Fatal("更新前不应命中外部测试 CIDR")
	}

	st, err := updateOnlineRulesFrom(
		context.Background(),
		[]string{domSrv.URL},
		[]string{cidrSrv.URL},
		"",
		2,
		2,
	)
	if err != nil {
		t.Fatalf("updateOnlineRulesFrom 失败: %v", err)
	}
	if !st.UsingExternal || st.CIDRCount != 2 || st.DomainCount < len(domesticSuffixSet)+2 {
		t.Fatalf("更新后状态异常: %+v", st)
	}
	if !isDomesticHost("a.hotreload-cn-test.example") {
		t.Fatal("热更新后应命中新增外部域名")
	}
	if !isDomesticHost("api.xiaohongshu.com") {
		t.Fatal("热更新后仍应保留内置国内域名")
	}
	if !isGeoIPCN(net.ParseIP("198.51.100.42")) {
		t.Fatal("热更新后应命中新增外部 CIDR")
	}

	// 验证防污染：返回极少条目（低于阈值）时拒绝覆盖
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html><body>blocked</body></html>"))
	}))
	defer badSrv.Close()
	if _, err := updateOnlineRulesFrom(context.Background(), []string{badSrv.URL}, []string{cidrSrv.URL}, "", 10, 2); err == nil {
		t.Fatal("返回无效 HTML 时应拒绝覆盖")
	}
	if !isDomesticHost("a.hotreload-cn-test.example") {
		t.Fatal("失败的更新不应破坏原有热加载规则")
	}

	// 验证从磁盘重新加载与重置
	dynamicDirectDomains.Store(nil)
	dynamicGeoIPCN.Store(nil)
	if err := ResetCachedRules(); err != nil {
		t.Fatalf("ResetCachedRules: %v", err)
	}
	st2 := GetRulesStatus()
	if st2.UsingExternal {
		t.Fatalf("Reset 后 UsingExternal 应为 false: %+v", st2)
	}
	if isDomesticHost("a.hotreload-cn-test.example") {
		t.Fatal("Reset 后不应再命中外部测试域名")
	}
}
