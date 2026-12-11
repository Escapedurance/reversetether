package netdns

import (
	"net"
	"testing"
)

func TestPickBestDNSFiltersFakeIPAndDummyAddresses(t *testing.T) {
	cases := []struct {
		name string
		ips  []string
		want string
	}{
		{
			name: "跳过 Clash fake-ip 198.18.0.2 和 Windows 占位 IPv6",
			ips:  []string{"198.18.0.2", "fec0:0:0:ffff::1", "127.0.0.1", "223.5.5.5"},
			want: "223.5.5.5",
		},
		{
			name: "全部为 fake-ip 或回环时返回空以触发公共 DNS 兜底",
			ips:  []string{"198.18.0.2", "198.19.0.1", "127.0.0.1", "::1", "fec0:0:0:ffff::2"},
			want: "",
		},
		{
			name: "优先选择公网/路由器 IPv4 而非 IPv6",
			ips:  []string{"2400:3200::1", "192.168.1.1"},
			want: "192.168.1.1",
		},
		{
			name: "只有有效 IPv6 时允许回退 IPv6",
			ips:  []string{"198.18.0.2", "2400:3200::1"},
			want: "2400:3200::1",
		},
	}

	for _, c := range cases {
		var parsed []net.IP
		for _, s := range c.ips {
			parsed = append(parsed, net.ParseIP(s))
		}
		if got := pickBestDNS(parsed); got != c.want {
			t.Errorf("%s: pickBestDNS(%v) = %q, want %q", c.name, c.ips, got, c.want)
		}
	}
}
