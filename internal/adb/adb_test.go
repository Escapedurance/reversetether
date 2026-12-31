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

// TestParseDevices 覆盖设备枚举的解析。
//
// 这段解析决定了界面显示什么，而它平时只在真机插着时才会走到，
// 样本测试能盯住「多了一行提示」「状态认错了」这类回归。
func TestParseDevices(t *testing.T) {
	out := `List of devices attached
fcde0735               device product:dada model:24129PN74C device:dada transport_id:2
emulator-5554          offline
0123456789ABCDEF       unauthorized transport_id:5
`
	list := parseDevices(out)
	if len(list) != 3 {
		t.Fatalf("解析出 %d 台设备，期望 3 台：%+v", len(list), list)
	}
	if list[0].Serial != "fcde0735" || list[0].State != "device" {
		t.Errorf("第一台解析错: %+v", list[0])
	}
	if list[0].Model != "24129PN74C" {
		t.Errorf("机型解析错: %q", list[0].Model)
	}
	if list[1].State != "offline" {
		t.Errorf("offline 状态解析错: %+v", list[1])
	}
	if list[2].State != "unauthorized" {
		t.Errorf("unauthorized 状态解析错: %+v", list[2])
	}
}

// TestParseDevicesIgnoresNoiseLines：提示行不能被当成设备。
//
// "* daemon not running..." 的第一个字段是 "*"，以前被当设备解析过，
// 界面上会凭空多出一台序列号是 "*" 的设备。
func TestParseDevicesIgnoresNoiseLines(t *testing.T) {
	out := `* daemon not running; starting now at tcp:5037
* daemon started successfully
List of devices attached
`
	if list := parseDevices(out); len(list) != 0 {
		t.Fatalf("提示行被当成了设备: %+v", list)
	}
}

// TestParseDevicesNoSerial：拿不到序列号的 transport 要单独标出来。
func TestParseDevicesNoSerial(t *testing.T) {
	out := `List of devices attached
(no serial number)  device usb:1-1
`
	list := parseDevices(out)
	if len(list) != 1 {
		t.Fatalf("解析出 %d 台，期望 1 台", len(list))
	}
	if list[0].State != StateNoSerial {
		t.Errorf("状态 = %q，期望 %q", list[0].State, StateNoSerial)
	}
}

func TestParsePhysicalNetwork(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want bool
	}{
		{
			name: "Android 13 飞行模式仅 VPN",
			out: "NetworkFactories for:\n" +
				"Active default network: none\n" +
				"Current Networks:\n" +
				"  NetworkAgentInfo{network{152} ni{VPN CONNECTED}}",
			want: false,
		},
		{
			name: "Android 13 有 WiFi 物理网络",
			out: "Active default network: 104\n" +
				"Current Networks:\n" +
				"  NetworkAgentInfo{network{104} ni{WIFI CONNECTED}}",
			want: true,
		},
		{
			name: "Android 9 无 Active default network 行但有移动数据",
			out: "Current Networks:\n" +
				"  NetworkAgentInfo{ ni{[type: MOBILE[LTE], state: CONNECTED/CONNECTED]} }\n" +
				"  NetworkAgentInfo{ ni{[type: VPN[], state: CONNECTED/CONNECTED]} }",
			want: true,
		},
		{
			name: "Android 9 无 Active default network 行且仅 VPN",
			out: "Current Networks:\n" +
				"  NetworkAgentInfo{ ni{[type: VPN[], state: CONNECTED/CONNECTED]} }",
			want: false,
		},
		{
			name: "空输出宽容放行",
			out:  "",
			want: true,
		},
	}
	for _, c := range cases {
		if got := parsePhysicalNetwork(c.out); got != c.want {
			t.Errorf("%s: parsePhysicalNetwork() = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestBuildRootShellArgs(t *testing.T) {
	cases := []struct {
		method rootMethod
		want0  string
		want1  string
	}{
		{rootMethodDirect, "sh", "-c"},
		{rootMethodSuDashC, "su", "-c"},
		{rootMethodSuZeroSh, "su", "0"},
		{rootMethodSuRootSh, "su", "root"},
	}
	for _, c := range cases {
		args := buildRootShellArgs(c.method, "id")
		if len(args) < 3 || args[0] != c.want0 || args[1] != c.want1 || args[len(args)-1] != "id" {
			t.Errorf("method %v -> %v", c.method, args)
		}
	}
}

func TestLaunchTetherAppRejectsUnsafeArgs(t *testing.T) {
	c := &Client{path: "nonexistent-adb"}
	cases := []struct {
		name   string
		pkg    string
		port   int
		dns    string
		keyHex string
	}{
		{"dns 命令注入", "com.rvt.tether", 31416, "8.8.8.8;id", ""},
		{"dns 含空格", "com.rvt.tether", 31416, "8.8.8.8 && reboot", ""},
		{"pkg 含非法字符", "com.rvt;rm", 31416, "8.8.8.8", ""},
		{"port 越界", "com.rvt.tether", 70000, "8.8.8.8", ""},
		{"keyHex 非十六进制", "com.rvt.tether", 31416, "8.8.8.8", "zzzz;id"},
	}
	for _, tc := range cases {
		if _, err := c.LaunchTetherApp(tc.pkg, tc.port, tc.dns, tc.keyHex); err == nil {
			t.Errorf("%s: 期望拒绝非法参数，实际返回 nil", tc.name)
		}
	}
}
