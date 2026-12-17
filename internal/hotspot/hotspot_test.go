package hotspot

import (
	"strings"
	"testing"
)

func TestConfigValidate(t *testing.T) {
	cases := []struct {
		name    string
		cfg     Config
		wantErr string
	}{
		{"两项为空沿用系统设置", Config{}, ""},
		{"合法", Config{SSID: "rvt-test", Password: "Test12345"}, ""},
		{"中文名称按字节计算超长", Config{SSID: strings.Repeat("网", 11), Password: "Test12345"}, "网络名称"},
		{"中文名称恰好 30 字节", Config{SSID: strings.Repeat("网", 10), Password: "Test12345"}, ""},
		{"只有密码没有名称", Config{Password: "Test12345"}, "网络名称"},
		{"只有名称没有密码", Config{SSID: "rvt-test"}, "密码"},
		{"密码过短", Config{SSID: "rvt-test", Password: "1234567"}, "密码"},
		{"密码过长", Config{SSID: "rvt-test", Password: strings.Repeat("a", 64)}, "密码"},
		{"中文密码按字符计算", Config{SSID: "rvt-test", Password: "热点密码热点密码"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.cfg.Validate()
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("Validate() = %v, want 包含 %q", err, c.wantErr)
			}
		})
	}
}
