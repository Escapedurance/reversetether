package adb

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// EnsureServer 确保 adb 服务端已经启动。
//
// 程序启动时 server 通常不在。此时第一条真正的 adb 命令（比如 adb shell）
// 会一边拉起 daemon 一边执行，很容易拿到 "error: closed"。
// 先单独把 server 起起来，后续命令就不会撞上这个窗口期。
func EnsureServer() error {
	p, err := FindAdb()
	if err != nil {
		return err
	}
	// start-server 要先跟已有服务端握手。旧服务端卡死时它同样会被拖住，
	// 所以这里给短超时，超时就走「强杀 + 重起」这条路。
	out, err := runWithTimeout(p, []string{"start-server"}, serverKillTimeout)
	if err == nil {
		return nil
	}
	if killErr := killServerProcess(); killErr != nil {
		return fmt.Errorf("启动 adb 服务端失败: %s（清理卡死的旧服务端也失败: %v）",
			strings.TrimSpace(out), killErr)
	}
	waitServerPortFree()
	out, err = runWithTimeout(p, []string{"start-server"}, adbTimeout)
	if err != nil {
		return fmt.Errorf("启动 adb 服务端失败: %s", strings.TrimSpace(out))
	}
	return nil
}

func (c *Client) restartServer() error {
	return restartServerAt(c.path)
}

// RestartServer 重启 adb 服务端（host 侧操作，不绑定具体设备）。
//
// 界面闲置时也需要它：服务端会卡在「进程在、adb devices 永远为空」的状态，
// 设备管理器里 ADB Interface 明明还在。点「开始共享」时 WaitForDevice 会顺手
// 重启，但用户不点就永远显示「未检测到设备」。
func RestartServer() error {
	p, err := FindAdb()
	if err != nil {
		return err
	}
	return restartServerAt(p)
}

func restartServerAt(path string) error {
	// 先请它自己退出。卡死时这条命令也会超时，属正常情况。
	_, _ = runWithTimeout(path, []string{"kill-server"}, serverKillTimeout)

	// 端口还被占着就说明它没死透（卡死的服务端正是如此：进程在、5037 在监听，
	// 但对任何请求都不回应）。这时只能按端口把那个进程强杀 ——
	// 连 `adb kill-server` 都得跟它通信，对卡死的进程没有意义。
	if serverPortBusy() {
		if err := killServerProcess(); err != nil {
			return fmt.Errorf("adb 服务端卡死且无法结束: %w", err)
		}
		waitServerPortFree()
	}

	out, err := runWithTimeout(path, []string{"start-server"}, adbTimeout)
	if err != nil {
		return fmt.Errorf("重启 adb 服务端失败: %s", strings.TrimSpace(out))
	}
	return nil
}

// pollDevice 在给定时间内反复探测设备，直到就绪或超时。
func (c *Client) pollDevice(d time.Duration) error {
	deadline := time.Now().Add(d)
	for {
		err := c.Select()
		if err == nil || !errors.Is(err, ErrNoDevice) {
			return err
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// WaitForDevice 依次尝试：直接探测 → 重启 adb 服务端再探测 → 轮询等待。
// seconds<=0 表示只做前两步，不长时间等待。
//
// onStep 用于把过程播报给界面（例如"重启 adb 服务端后重试"）。
func (c *Client) WaitForDevice(seconds int, onStep func(string)) error {
	step := func(msg string) {
		if onStep != nil {
			onStep(msg)
		}
	}

	err := c.pollDevice(time.Second)
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrServerStuck) {
		// 服务端卡死：这不是「没插手机」，得先把服务端救活。
		step("adb 服务端无响应，正在重启它...")
		if rerr := c.restartServer(); rerr == nil {
			if err = c.pollDevice(8 * time.Second); err == nil {
				step("重启 adb 服务端后已检测到设备: " + c.serial)
				return nil
			}
		}
		if seconds <= 0 {
			return err
		}
		step(fmt.Sprintf("%v", err))
		step(fmt.Sprintf("等待设备接入（最多 %d 秒，可随时取消）...", seconds))
		return c.waitForDeviceLoop(seconds, step)
	}
	if !errors.Is(err, ErrNoDevice) {
		return err
	}

	step("未检测到设备，重启 adb 服务端后重试...")
	if rerr := c.restartServer(); rerr == nil {
		// 重启服务端后设备重新枚举需要时间，实测约 2 秒，
		// 这里给足 8 秒窗口，否则会误判成"设备不存在"。
		err = c.pollDevice(8 * time.Second)
		if err == nil {
			step("重启 adb 服务端后已检测到设备: " + c.serial)
			return nil
		}
	}

	if seconds <= 0 {
		return err
	}
	step(fmt.Sprintf("%v", err))
	step(fmt.Sprintf("等待设备接入（最多 %d 秒，可随时取消）...", seconds))

	return c.waitForDeviceLoop(seconds, step)
}

// waitForDeviceLoop 在给定时间内反复探测设备。
func (c *Client) waitForDeviceLoop(seconds int, step func(string)) error {
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(time.Second)
		if c.Select() == nil {
			step("设备已接入: " + c.serial)
			return nil
		}
		// 等待期间如果一直没有设备，隔一段时间再重启一次服务端，
		// 覆盖"adb 服务端状态陈旧"这种假离线。
		if time.Since(c.lastRestart) > 15*time.Second {
			step("仍未检测到设备，再次重启 adb 服务端...")
			_ = c.restartServer()
			c.lastRestart = time.Now()
		}
	}
	return c.Select()
}
