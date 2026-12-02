package adb

import "testing"

// hasTunInterface 决定代理模式要不要杀掉手机端 App。
// 判错的代价很高：误判成 true 会让 App「一打开就闪退」，误判成 false
// 则放着一个抢流量的 tun 不管。这里的样本取自 Android 17 真机
// `ip -o link` 的实际输出格式。
func TestHasTunInterface(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want bool
	}{
		{
			name: "tun0 已建立",
			out: "1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536 qdisc noqueue state UNKNOWN mode DEFAULT group default qlen 1000\n" +
				"7: tun0: <POINTOPOINT,MULTICAST,NOARP,UP,LOWER_UP> mtu 1500 qdisc pfifo_fast state UNKNOWN mode DEFAULT group default qlen 500\n" +
				"9: wlan0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc pfifo_fast state UP mode DORMANT group default qlen 3000",
			want: true,
		},
		{
			name: "只有物理网卡",
			out: "1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536 qdisc noqueue state UNKNOWN mode DEFAULT group default qlen 1000\n" +
				"2: dummy0: <BROADCAST,NOARP,UP,LOWER_UP> mtu 1500 qdisc noqueue state UNKNOWN mode DEFAULT group default qlen 1000\n" +
				"9: wlan0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc pfifo_fast state UP mode DORMANT group default qlen 3000",
			want: false,
		},
		{
			name: "tunl0 不是隧道，不能算",
			out:  "4: tunl0: <NOARP> mtu 1480 qdisc noop state DOWN mode DEFAULT group default qlen 1000",
			want: false,
		},
		{
			// 取自 Xiaomi 15 / Android 17 真机：没连隧道时 ip -o link 里
			// 本来就有三个内核隧道桩，它们都以 tun 或包含 tun，不能当成 VPN。
			name: "真机未连隧道时的内核隧道桩",
			out: "1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536 qdisc noqueue state UNKNOWN mode DEFAULT group default qlen 1000\n" +
				"5: tunl0@NONE: <NOARP> mtu 1480 qdisc noop state DOWN mode DEFAULT group default qlen 1000\n" +
				"10: ip6_vti0@NONE: <NOARP> mtu 1364 qdisc noop state DOWN mode DEFAULT group default qlen 1000\n" +
				"12: ip6tnl0@NONE: <NOARP> mtu 1452 qdisc noop state DOWN mode DEFAULT group default qlen 1000\n" +
				"9: wlan0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc pfifo_fast state UP mode DORMANT group default qlen 3000",
			want: false,
		},
		{
			name: "命令被拒时的空输出",
			out:  "request send failed: Permission denied",
			want: false,
		},
		{
			name: "空串",
			out:  "",
			want: false,
		},
	}

	for _, c := range cases {
		if got := hasTunInterface(c.out); got != c.want {
			t.Errorf("%s: hasTunInterface() = %v, want %v", c.name, got, c.want)
		}
	}
}
