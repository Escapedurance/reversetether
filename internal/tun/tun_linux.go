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

// Create 打开 /dev/net/tun 并创建一个 tun 设备。
//
// name 建议短一点（≤15 字节），内核接口名有长度限制。
func Create(name string) (*Device, error) {
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("打开 /dev/net/tun 失败（需要 root 权限）: %w", err)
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

// Configure 给 tun 设备配地址并拉起来，然后建立策略路由让手机流量全部走 tun。
//
// 路由用独立的路由表 + ip rule 实现：
//
//	ip rule add priority 100 lookup 100
//	ip route add default dev tun0 table 100
//
// 这样不动手机原本的默认路由，停止时删掉 rule 和 table 就能完全还原。
func (d *Device) Configure(ipv4, ipv6 string) error {
	if err := d.run("addr", "add", ipv4, "dev", d.Name); err != nil {
		return fmt.Errorf("配置 tun IPv4 地址失败: %w", err)
	}
	if ipv6 != "" {
		if err := d.run("addr", "add", ipv6, "dev", d.Name); err != nil {
			return fmt.Errorf("配置 tun IPv6 地址失败: %w", err)
		}
	}
	if err := d.run("link", "set", d.Name, "up"); err != nil {
		return fmt.Errorf("拉起 tun 设备失败: %w", err)
	}
	return nil
}

// SetupRoutes 建立策略路由，把所有流量导向 tun。
func (d *Device) SetupRoutes() error {
	if err := d.run("rule", "add", "priority", "100", "lookup", "100"); err != nil {
		return fmt.Errorf("添加路由规则失败: %w", err)
	}
	if err := d.run("route", "add", "default", "dev", d.Name, "table", "100"); err != nil {
		return fmt.Errorf("添加默认路由失败: %w", err)
	}
	if err := d.run("-6", "rule", "add", "priority", "100", "lookup", "100"); err != nil {
		// IPv6 规则失败不影响 IPv4 通路，记一笔继续。
		_ = err
	}
	if err := d.run("-6", "route", "add", "default", "dev", d.Name, "table", "100"); err != nil {
		_ = err
	}
	return nil
}

// TeardownRoutes 撤销策略路由，恢复手机原本的路由表。
func (d *Device) TeardownRoutes() {
	_ = d.run("rule", "del", "priority", "100", "lookup", "100")
	_ = d.run("-6", "rule", "del", "priority", "100", "lookup", "100")
	_ = d.run("route", "flush", "table", "100")
	_ = d.run("-6", "route", "flush", "table", "100")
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
