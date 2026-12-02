package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// errNoDevice 表示"当前没有可用设备"，属于可以等待自愈的情况
// （插上 USB、手机上点允许授权都会让它消失）。
var errNoDevice = errors.New("没有可用的 Android 设备")

// adbClient 封装本工程用到的少量 adb 操作。
type adbClient struct {
	path   string
	serial string
}

// findAdb 依次在 PATH、SDK 环境变量、各平台常见安装位置、
// 以及本程序所在目录附近查找 adb，找不到时返回带指引的错误。
func findAdb() (string, error) {
	name := "adb"
	if runtime.GOOS == "windows" {
		name = "adb.exe"
	}
	if p, err := exec.LookPath("adb"); err == nil {
		return p, nil
	}

	var dirs []string
	for _, env := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if v := os.Getenv(env); v != "" {
			dirs = append(dirs, filepath.Join(v, "platform-tools"))
		}
	}
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			dirs = append(dirs, filepath.Join(local, "Android", "Sdk", "platform-tools"))
		}
		dirs = append(dirs,
			filepath.Join(home, "AppData", "Local", "Android", "Sdk", "platform-tools"),
			`C:\Android\platform-tools`,
			`C:\platform-tools`,
			`C:\Program Files\Android\platform-tools`,
		)
	} else {
		dirs = append(dirs,
			filepath.Join(home, "Android", "Sdk", "platform-tools"),
			filepath.Join(home, "Library", "Android", "sdk", "platform-tools"),
			"/usr/lib/android-sdk/platform-tools",
			"/opt/android-sdk/platform-tools",
			"/usr/local/share/android-sdk/platform-tools",
		)
	}
	// 便携场景：adb.exe 和 rvt 放在一起，或放在其 platform-tools 子目录。
	if exe, err := os.Executable(); err == nil {
		d := filepath.Dir(exe)
		dirs = append(dirs, d, filepath.Join(d, "platform-tools"), filepath.Join(d, "..", "platform-tools"))
	}

	for _, d := range dirs {
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("未找到 adb：请安装 Android Platform Tools 并把 platform-tools 目录加入 PATH，" +
		"或设置环境变量 ANDROID_HOME 指向 SDK 根目录")
}

func newAdb(serial string) (*adbClient, error) {
	p, err := findAdb()
	if err != nil {
		return nil, err
	}
	return &adbClient{path: p, serial: serial}, nil
}

func (a *adbClient) run(args ...string) (string, error) {
	if a.serial != "" {
		args = append([]string{"-s", a.serial}, args...)
	}
	out, err := exec.Command(a.path, args...).CombinedOutput()
	return string(out), err
}

// ensureDevice 确认设备在线；serial 为空时自动选定唯一在线设备。
func (a *adbClient) ensureDevice() error {
	out, err := a.run("devices")
	if err != nil {
		return fmt.Errorf("执行 adb devices 失败: %v", err)
	}

	var ready, unauthorized, offline []string
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] == "List" {
			continue
		}
		switch fields[1] {
		case "device":
			ready = append(ready, fields[0])
		case "unauthorized":
			unauthorized = append(unauthorized, fields[0])
		case "offline":
			offline = append(offline, fields[0])
		}
	}

	if a.serial != "" {
		for _, d := range ready {
			if d == a.serial {
				return nil
			}
		}
		if len(unauthorized) > 0 || len(offline) > 0 {
			return fmt.Errorf("%w：设备 %s 未就绪（%s）", errNoDevice, a.serial,
				describeStates(unauthorized, offline))
		}
		return fmt.Errorf("%w：指定的设备 %s 不在线", errNoDevice, a.serial)
	}

	switch {
	case len(ready) > 1:
		return fmt.Errorf("检测到多台设备（%s），请用 -s 指定序列号", strings.Join(ready, ", "))
	case len(ready) == 1:
		a.serial = ready[0]
		return nil
	case len(unauthorized) > 0:
		return fmt.Errorf("%w：设备 %s 未授权，请在手机弹窗点「允许 USB 调试」后重试",
			errNoDevice, strings.Join(unauthorized, ", "))
	case len(offline) > 0:
		return fmt.Errorf("%w：设备 %s 处于 offline，请重新插拔 USB 或执行 adb kill-server",
			errNoDevice, strings.Join(offline, ", "))
	default:
		return fmt.Errorf("%w：请用 USB 连接手机并开启「开发者选项 → USB 调试」", errNoDevice)
	}
}

func describeStates(unauthorized, offline []string) string {
	var parts []string
	if len(unauthorized) > 0 {
		parts = append(parts, "未授权 "+strings.Join(unauthorized, ","))
	}
	if len(offline) > 0 {
		parts = append(parts, "offline "+strings.Join(offline, ","))
	}
	return strings.Join(parts, "；")
}

// restartServer 重启 adb 服务端。
//
// 手机在系统层面完全正常（设备管理器里有 ADB Interface），adb 却列不出设备，
// 这种"假离线"多半是服务端状态陈旧：换过 USB 口、手机重新授权、后台服务被系统清理，
// 或者另一个版本的 adb 抢占过 5037 端口。重启一次几乎总能恢复。
func (a *adbClient) restartServer() error {
	_, _ = exec.Command(a.path, "kill-server").CombinedOutput()
	out, err := exec.Command(a.path, "start-server").CombinedOutput()
	if err != nil {
		return fmt.Errorf("重启 adb 服务端失败: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// pollDevice 在给定时间内反复探测设备，直到就绪或超时。
// 多设备冲突等配置问题不重试，立即返回。
func (a *adbClient) pollDevice(d time.Duration) error {
	deadline := time.Now().Add(d)
	for {
		err := a.ensureDevice()
		if err == nil || !errors.Is(err, errNoDevice) {
			return err
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// waitForDevice 依次尝试：直接探测 → 重启 adb 服务端再探测 → 轮询等待。
// seconds<=0 表示只做前两步，不长时间等待。
func (a *adbClient) waitForDevice(seconds int) error {
	err := a.pollDevice(time.Second)
	if err == nil {
		return nil
	}
	if !errors.Is(err, errNoDevice) {
		return err
	}

	logf("未检测到设备，重启 adb 服务端后重试...")
	if rerr := a.restartServer(); rerr == nil {
		err = a.pollDevice(3 * time.Second)
		if err == nil {
			logf("重启 adb 服务端后已检测到设备: %s", a.serial)
			return nil
		}
	}

	if seconds <= 0 {
		return err
	}
	logf("%v", err)
	logf("等待设备接入（最多 %d 秒，Ctrl-C 可中断）...", seconds)

	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(time.Second)
		if a.ensureDevice() == nil {
			logf("设备已接入: %s", a.serial)
			return nil
		}
	}
	return a.ensureDevice()
}

// installed 检查设备端是否已安装。
func (a *adbClient) installed() bool {
	out, err := a.run("shell", "pm", "list", "packages", appPackage)
	if err != nil {
		return false
	}
	return strings.Contains(out, "package:"+appPackage)
}

// install 安装或覆盖安装设备端 APK。
func (a *adbClient) install(apk string) error {
	out, err := a.run("install", "-r", "-g", apk)
	if err != nil || strings.Contains(out, "Failure") {
		return fmt.Errorf("安装 APK 失败: %s", strings.TrimSpace(out))
	}
	return nil
}

// reverse 建立 adb reverse：设备上的 127.0.0.1:port 转发到电脑的同一端口。
func (a *adbClient) reverse(port int) error {
	spec := fmt.Sprintf("tcp:%d", port)
	out, err := a.run("reverse", spec, spec)
	if err != nil {
		return fmt.Errorf("建立 adb reverse 失败（需要 Android 5.0+ 与 adb 3.0+）: %s", strings.TrimSpace(out))
	}
	return nil
}

// removeReverse 清理端口反转。
func (a *adbClient) removeReverse(port int) {
	_, _ = a.run("reverse", "--remove", fmt.Sprintf("tcp:%d", port))
}

// launch 拉起设备端界面并带上隧道参数。
func (a *adbClient) launch(port int, dns string) error {
	out, err := a.run("shell", "am", "start", "-n", appActivity,
		"--ei", "tunnel_port", fmt.Sprint(port),
		"--es", "tunnel_dns", dns,
		"--ez", "autostart", "true",
	)
	if err != nil || strings.Contains(out, "Error") {
		return fmt.Errorf("拉起设备端失败: %s", strings.TrimSpace(out))
	}
	return nil
}

// forceStop 停止设备端。
func (a *adbClient) forceStop() {
	_, _ = a.run("shell", "am", "force-stop", appPackage)
}

// version 返回 adb 版本号首行，用于在启动横幅里显示环境信息。
// 这里不带 -s：version 是 host 侧命令，不应绑定设备。
func (a *adbClient) version() string {
	out, err := exec.Command(a.path, "version").CombinedOutput()
	if err != nil {
		return "未知"
	}
	line := strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)[0]
	return strings.TrimSpace(line)
}
