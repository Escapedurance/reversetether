package adb

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// rootMethod 表示设备上实际可用的 root 命令调用方式。
//
// 不同 root 方案和 ROM 差异很大：
//   - adb root / eng ROM / LineageOS root debugging：shell 本身已是 uid=0，无需 su；
//   - Magisk / KernelSU / APatch：su -c <cmd>；
//   - SuperSU / 部分旧版 ROM / 模拟器：su 0 sh -c <cmd> 或 su root sh -c <cmd>。
type rootMethod int

const (
	rootMethodUnknown rootMethod = iota
	rootMethodNone
	rootMethodDirect
	rootMethodSuDashC
	rootMethodSuZeroSh
	rootMethodSuRootSh
)

// rootCacheTTL 是 root 检测结果的缓存时长。
const rootCacheTTL = 30 * time.Second

// HasRoot 判断设备是否有 root。支持 adb root 直接 uid=0、Magisk/KernelSU/APatch
// 的 `su -c`、以及旧版 SuperSU/ROM 的 `su 0 sh -c` / `su root sh -c`。
//
// 结果与可用的 root 调用方式都会缓存一段时间，避免周期性刷新时反复起 adb shell。
func (c *Client) HasRoot() bool {
	c.rootMu.Lock()
	if time.Since(c.rootChecked) < rootCacheTTL && c.rootKnown {
		rooted := c.rooted
		c.rootMu.Unlock()
		return rooted
	}
	c.rootMu.Unlock()

	method := c.probeRootMethod()
	rooted := method != rootMethodNone

	c.rootMu.Lock()
	c.rooted = rooted
	c.rootMethod = method
	c.rootKnown = true
	c.rootChecked = time.Now()
	c.rootMu.Unlock()
	return rooted
}

// ClearRootCache 清空 root 探测缓存。
//
// 供用户刚在 Magisk/KernelSU 弹窗里给 shell 授予 root 权限后立刻重测。
func (c *Client) ClearRootCache() {
	c.rootMu.Lock()
	c.rootKnown = false
	c.rootMethod = rootMethodUnknown
	c.rootChecked = time.Time{}
	c.rootMu.Unlock()
}

// currentRootMethod 返回当前缓存的 root 调用方式；未知时现场探测一次。
func (c *Client) currentRootMethod() rootMethod {
	c.rootMu.Lock()
	m := c.rootMethod
	known := c.rootKnown && time.Since(c.rootChecked) < rootCacheTTL
	c.rootMu.Unlock()
	if known && m != rootMethodUnknown {
		return m
	}
	c.HasRoot()
	c.rootMu.Lock()
	m = c.rootMethod
	c.rootMu.Unlock()
	return m
}

// probeRootMethod 依次探测多种 root 获取方式，返回第一种拿到 uid=0 的策略。
func (c *Client) probeRootMethod() rootMethod {
	probes := []struct {
		method rootMethod
		args   []string
	}{
		// 1. adb root / eng ROM / LineageOS root debugging：shell 本身已是 uid=0。
		{rootMethodDirect, []string{"id"}},
		// 2. Magisk / KernelSU / APatch / 常见 su。
		{rootMethodSuDashC, []string{"su", "-c", "id"}},
		// 3. 部分旧版 SuperSU / 模拟器 / 定制 ROM。
		{rootMethodSuZeroSh, []string{"su", "0", "sh", "-c", "id"}},
		// 4. 少数只认用户名的 su 实现。
		{rootMethodSuRootSh, []string{"su", "root", "sh", "-c", "id"}},
	}
	for _, p := range probes {
		out, err := c.Shell(p.args...)
		if err == nil && strings.Contains(out, "uid=0") {
			return p.method
		}
	}
	return rootMethodNone
}

// buildRootShellArgs 根据探测到的 root 策略构造 adb shell 参数。
func buildRootShellArgs(method rootMethod, command string) []string {
	switch method {
	case rootMethodDirect:
		return []string{"sh", "-c", command}
	case rootMethodSuZeroSh:
		return []string{"su", "0", "sh", "-c", command}
	case rootMethodSuRootSh:
		return []string{"su", "root", "sh", "-c", command}
	default:
		// 默认回落 su -c（兼容直接调用 RunRoot 的场景）。
		return []string{"su", "-c", command}
	}
}

// Push 把本地文件推送到设备路径。
func (c *Client) Push(local, remote string) error {
	out, err := c.Run("push", local, remote)
	if err != nil {
		return fmt.Errorf("推送到设备失败: %s", strings.TrimSpace(out))
	}
	return nil
}

// Chmod 修改设备上文件的权限。
func (c *Client) Chmod(remote string, mode string) error {
	out, err := c.Shell("chmod", mode, remote)
	if err != nil {
		return fmt.Errorf("修改权限失败: %s", strings.TrimSpace(out))
	}
	return nil
}

// RunRoot 以 root 身份在设备上执行命令，自动适配探测到的 su 方式。
func (c *Client) RunRoot(command string) (string, error) {
	method := c.currentRootMethod()
	if method == rootMethodNone {
		return "", errors.New("设备未获取 root 权限")
	}
	out, err := c.Shell(buildRootShellArgs(method, command)...)
	if err != nil {
		return out, fmt.Errorf("root 命令执行失败: %s", strings.TrimSpace(out))
	}
	return out, nil
}

// StartRootBackground 以 root 身份在设备后台启动常驻命令，脱离当前 adb shell。
//
// 显式关闭 stdin 并把 stdout/stderr 重定向到 logFile，避免 adb shell 阻塞等待子进程退出。
func (c *Client) StartRootBackground(command, logFile string) (string, error) {
	bg := fmt.Sprintf("nohup %s </dev/null >%s 2>&1 &", command, logFile)
	return c.RunRoot(bg)
}

// RootProcessRunning 判断设备上指定名称的进程是否在运行。
func (c *Client) RootProcessRunning(name string) bool {
	if !isSafeShellToken(name) {
		return false
	}
	if out, _ := c.Shell("pidof", name); strings.TrimSpace(out) != "" {
		return true
	}
	// 部分设备 pidof 不显示 root 进程或不可用，用 root 侧 pidof/pgrep 兜底。
	if out, err := c.RunRoot(fmt.Sprintf("pidof %s 2>/dev/null || pgrep -f %s 2>/dev/null", name, name)); err == nil {
		return strings.TrimSpace(out) != ""
	}
	return false
}

// KillRoot 按名字优雅终止设备上以 root 运行的进程（先 SIGTERM 留出清理路由的时间，再兜底 SIGKILL）。
func (c *Client) KillRoot(pattern string) {
	if !isSafeShellToken(pattern) {
		return
	}
	// 依次尝试 pkill、killall、pidof+kill，兼容缺少 pkill 的精简 Android ROM。
	termCmd := fmt.Sprintf(
		"pkill -TERM -f %s 2>/dev/null || killall -TERM %s 2>/dev/null || "+
			"for p in $(pidof %s 2>/dev/null); do kill -TERM $p 2>/dev/null; done; true",
		pattern, pattern, pattern)
	_, _ = c.RunRoot(termCmd)
}

// CleanupRootRoutes 强制清理 root 模式可能残留的策略路由与 tun 网卡。
//
// 即使 rvtdev 曾被 SIGKILL 强杀或崩溃，也能把手机路由表彻底恢复原状，
// 同时兼容新版（priority 500 / table 246）和旧版（priority 100 / table 100）规则。
func (c *Client) CleanupRootRoutes(tunName string) {
	if !isSafeShellToken(tunName) {
		return
	}
	cmd := fmt.Sprintf(
		"IP=/system/bin/ip; [ -x \"$IP\" ] || IP=ip; "+
			"for pref_tbl in '500 246' '100 100'; do "+
			"  set -- $pref_tbl; "+
			"  while $IP rule del priority $1 lookup $2 2>/dev/null; do :; done; "+
			"  while $IP -6 rule del priority $1 lookup $2 2>/dev/null; do :; done; "+
			"  $IP route flush table $2 2>/dev/null; "+
			"  $IP -6 route flush table $2 2>/dev/null; "+
			"done; "+
			"while $IP rule del priority 490 to 10.66.1.0/24 lookup main 2>/dev/null; do :; done; "+
			"$IP link del rvteth0 2>/dev/null; "+
			"$IP link del %s 2>/dev/null; true",
		tunName)
	_, _ = c.RunRoot(cmd)
}
