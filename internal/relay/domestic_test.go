package relay

import "testing"

func TestIsDomesticHost(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		{"www.xiaohongshu.com", true},
		{"edith.xiaohongshu.com", true},
		{"sns-img-hw.xhscdn.com", true},
		{"XiaoHongShu.com", true},
		{"www.xiaohongshu.com.", true},
		{"fakexiaohongshu.com", false},
		{"xiaohongshu.com.evil.cn", false},
		{"www.baidu.com", false}, // 不在列表里，走代理
		{"www.qq.com", true},
		{"www.gov.cn", true},
		{"app.12123.gov.cn", true},
		{"api.cmbchina.com", true},
		{"push.heytapmobi.com", true},
		{"api.kurogames.com", true},
		{"api.hypergryph.com", true},
		{"8.8.8.8", false},
		{"2402:4e00::1", false},
		{"", false},
	}
	for _, c := range cases {
		if got := isDomesticHost(c.host); got != c.want {
			t.Errorf("isDomesticHost(%q) = %v, want %v", c.host, got, c.want)
		}
	}
}

func TestDNSServersDedup(t *testing.T) {
	s := &Server{upstreamDNS: "223.5.5.5"}
	got := s.dnsServers()
	if len(got) != 2 { // 223.5.5.5 去重后 + 119.29.29.29
		t.Fatalf("dnsServers() = %v, want 2 entries", got)
	}
	if got[0] != "223.5.5.5" || got[1] != "119.29.29.29" {
		t.Fatalf("dnsServers() = %v", got)
	}
}
