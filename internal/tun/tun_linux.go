//go:build linux

// Package tun 在设备上创建并配置 tun 设备。
//
// 只有 root 模式用得到：手机端跑独立程序时没有 VpnService 给 tun fd，
// 得自己 open /dev/net/tun 并用 TUNSETIFF 把它变成一个三层网卡。
//
// Android 满足 Go 的 linux 构建约束，所以这个文件在 android/arm64 上同样生效。
package tun

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Device 表示一个已创建的 tun 设备。
type Device struct {
	FD   int
	Name string
}

// ifreq 是 TUNSETIFF 需要的结构体。
type ifreq struct {
	Name  [16]byte
	Flags uint16
	_     [22]byte
}

// 策略路由表号与优先级：
// 使用独立的高位表号 246 和优先级 500，避开部分厂商 ROM 在 table 100 / pref 100
// 上的私有规则，同时仍高于 Android netd 默认的 10000+ 路由规则。
// 清理时会同时兼容清理旧版的 (100, 100)。
const (
	routePriority       = "500"
	routeTable          = "246"
	legacyRoutePriority = "100"
	legacyRouteTable    = "100"
)

// Create 打开 /dev/net/tun（不存在时回退 /dev/tun）并创建一个 tun 设备。
//
// name 建议短一点（≤15 字节），内核接口名有长度限制。
func Create(name string) (*Device, error) {
	var (
		fd  int
		err error
	)
	for _, devPath := range []string{"/dev/net/tun", "/dev/tun"} {
		fd, err = unix.Open(devPath, unix.O_RDWR, 0)
		if err == nil {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("打开 tun 设备节点失败（需 root 且内核启用 CONFIG_TUN）: %w", err)
	}

	var req ifreq
	copy(req.Name[:], name)
	// IFF_TUN: 三层网卡；IFF_NO_PI: 不带包头，交给内核协议栈处理。
	req.Flags = unix.IFF_TUN | unix.IFF_NO_PI

	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd),
		uintptr(unix.TUNSETIFF), uintptr(unsafe.Pointer(&req)))
	if errno != 0 {
		unix.Close(fd)
		return nil, fmt.Errorf("创建 tun 设备失败: %w", errno)
	}

	return &Device{FD: fd, Name: name}, nil
}

// Close 关闭 tun 设备。
func (d *Device) Close() error {
	if d == nil || d.FD < 0 {
		return nil
	}
	return unix.Close(d.FD)
}

// Configure 给 tun 设备配地址并拉起来。
//
// 使用 addr replace 保证幂等（残留网卡重启时不会因 File exists 失败）；
// IPv6 在部分禁用 IPv6 的 ROM/飞行模式下可能失败，降级为仅 IPv4 而不中止整个启动。
func (d *Device) Configure(ipv4, ipv6 string) error {
	if err := d.run("addr", "replace", ipv4, "dev", d.Name); err != nil {
		// 极老内核 ip 工具不支持 addr replace 时回退 addr add。
		if err2 := d.run("addr", "add", ipv4, "dev", d.Name); err2 != nil {
			return fmt.Errorf("配置 tun IPv4 地址失败: %w", err)
		}
	}
	if ipv6 != "" {
		if err := d.run("addr", "replace", ipv6, "dev", d.Name); err != nil {
			_ = d.run("addr", "add", ipv6, "dev", d.Name)
		}
	}
	if err := d.run("link", "set", d.Name, "up"); err != nil {
		return fmt.Errorf("拉起 tun 设备失败: %w", err)
	}
	// 关闭反向路径过滤（strict rp_filter 在策略路由下会误丢 tun 回包）。
	_ = os.WriteFile("/proc/sys/net/ipv4/conf/"+d.Name+"/rp_filter", []byte("0\n"), 0644)
	_ = os.WriteFile("/proc/sys/net/ipv4/conf/all/rp_filter", []byte("0\n"), 0644)
	return nil
}

// SetupRoutes 建立策略路由，把所有流量导向 tun。
//
// 启动前先清理旧规则与路由表，保证即使上次进程被 SIGKILL 强杀也能幂等恢复，
// 不会累加重复的 ip rule 或因 File exists 报错。
func (d *Device) SetupRoutes() error {
	d.TeardownRoutes()

	if err := d.run("route", "replace", "default", "dev", d.Name, "table", routeTable); err != nil {
		if err2 := d.run("route", "add", "default", "dev", d.Name, "table", routeTable); err2 != nil {
			return fmt.Errorf("添加默认路由失败: %w", err)
		}
	}
	if err := d.run("rule", "add", "priority", routePriority, "lookup", routeTable); err != nil {
		_ = d.run("route", "flush", "table", routeTable)
		return fmt.Errorf("添加路由规则失败: %w", err)
	}
	if err := d.run("-6", "route", "replace", "default", "dev", d.Name, "table", routeTable); err == nil {
		_ = d.run("-6", "rule", "add", "priority", routePriority, "lookup", routeTable)
	}
	return nil
}

// TeardownRoutes 撤销策略路由，恢复手机原本的路由表。
//
// 循环删除所有匹配的规则（清理历史重复残留），同时兼容旧版 (100, 100)。
func (d *Device) TeardownRoutes() {
	teardownTable(d.run, routePriority, routeTable)
	teardownTable(d.run, legacyRoutePriority, legacyRouteTable)
}

// CleanupAll 无需打开 tun 设备即可强制清理残留策略路由与网卡。
func CleanupAll(tunName string) {
	d := &Device{Name: tunName}
	d.TeardownRoutes()
	if tunName != "" {
		_ = d.run("link", "del", tunName)
	}
}

func teardownTable(run func(...string) error, pref, table string) {
	for i := 0; i < 8; i++ {
		if err := run("rule", "del", "priority", pref, "lookup", table); err != nil {
			break
		}
	}
	for i := 0; i < 8; i++ {
		if err := run("-6", "rule", "del", "priority", pref, "lookup", table); err != nil {
			break
		}
	}
	_ = run("route", "flush", "table", table)
	_ = run("-6", "route", "flush", "table", table)
}

// run 执行一条 ip 命令。
func (d *Device) run(args ...string) error {
	// Android 的 ip 在 /system/bin/ip，直接写绝对路径更稳。
	path := "ip"
	if _, err := os.Stat("/system/bin/ip"); err == nil {
		path = "/system/bin/ip"
	}
	cmd := exec.Command(path, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v (%s)", path, strings.Join(args, " "), err,
			strings.TrimSpace(string(out)))
	}
	return nil
}
