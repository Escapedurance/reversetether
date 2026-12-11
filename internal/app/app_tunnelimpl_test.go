package app

import (
	"strings"
	"testing"

	"github.com/Escapedurance/reversetether/internal/api"
)

// TestForcedAPKOnRootedDevice 覆盖「选了 App 模式、手机也有 root」：
// 即使有 root 也应走 VpnService，不推送设备端程序。
func TestForcedAPKOnRootedDevice(t *testing.T) {
	withFastAPK(t)

	f := newFakeDevice()
	f.root = true
	f.hasPackage = true
	m := managerWith(f)
	port := freePorts(t, 1)

	if err := m.Start(api.StartRequest{
		Mode: api.ModeAPK,
		Port: port, Serial: "fake-1", DNS: "10.1.2.3",
	}); err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	if got := f.callCount("LaunchTetherApp"); got != 1 {
		t.Fatalf("LaunchTetherApp 调用了 %d 次，期望 1 次（应走 App 模式）", got)
	}
	if f.callCount("Push") != 0 || f.callCount("Chmod") != 0 {
		t.Error("选了 App 模式却还在推送设备端程序")
	}
	if sess, ok := m.session.(*tunnelSession); !ok || !sess.apk {
		t.Error("会话没有标记为 apk 模式")
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("停止失败: %v", err)
	}
}

// TestRootWithoutPhysicalNetworkFails 覆盖「选了 Root 模式但没有物理网络」。
func TestRootWithoutPhysicalNetworkFails(t *testing.T) {
	f := newFakeDevice()
	f.root = true
	f.noPhysicalNet = true
	m := managerWith(f)
	port := freePorts(t, 1)

	err := m.Start(api.StartRequest{
		Mode: api.ModeRoot,
		Port: port, Serial: "fake-1",
	})
	if err == nil {
		t.Fatal("期望报错，实际启动成功")
	}
	if !strings.Contains(err.Error(), "物理网络") {
		t.Errorf("错误信息没提到物理网络/DNS: %v", err)
	}
	if m.Running() {
		t.Error("启动失败后不应处于运行状态")
	}
}

// TestAPKWithoutPackageFails 覆盖「选了 App 模式但手机没装 App 且本地无安装包」。
func TestAPKWithoutPackageFails(t *testing.T) {
	origFindAPK := findAPKFunc
	findAPKFunc = func() (string, bool) { return "", false }
	t.Cleanup(func() { findAPKFunc = origFindAPK })

	f := newFakeDevice()
	f.hasPackage = false
	m := managerWith(f)
	port := freePorts(t, 1)

	err := m.Start(api.StartRequest{
		Mode: api.ModeAPK,
		Port: port, Serial: "fake-1",
	})
	if err == nil {
		t.Fatal("期望报错，实际启动成功")
	}
	if !strings.Contains(err.Error(), apkPackage) {
		t.Errorf("错误信息没提到包名 %s: %v", apkPackage, err)
	}
}

// TestRootWithoutRootFails 覆盖「选了 Root 模式但设备没 root」。
func TestRootWithoutRootFails(t *testing.T) {
	f := apkDevice() // root=false, hasPackage=true
	m := managerWith(f)
	port := freePorts(t, 1)

	err := m.Start(api.StartRequest{
		Mode: api.ModeRoot,
		Port: port, Serial: "fake-1",
	})
	if err == nil {
		t.Fatal("期望报错，实际启动成功")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "root") {
		t.Errorf("错误信息没提到 root: %v", err)
	}
}

// TestRootTunnelStartsAndCleansConflicts 覆盖 root 全隧道正常启停：
// 启动前必须先清掉残留系统代理、残留 App VPN 与残留路由；停止时必须清理路由。
func TestRootTunnelStartsAndCleansConflicts(t *testing.T) {
	withFastAPK(t)
	origPollEvery, origPollTries, origStopGap := rootPollEvery, rootPollTries, rootStopGap
	origFindAgent := findDeviceAgentFunc
	rootPollEvery, rootPollTries, rootStopGap = 0, 2, 0
	findDeviceAgentFunc = func(string) (string, error) { return "fake-rvtdev", nil }
	t.Cleanup(func() {
		rootPollEvery, rootPollTries, rootStopGap = origPollEvery, origPollTries, origStopGap
		findDeviceAgentFunc = origFindAgent
	})

	f := newFakeDevice()
	f.root = true
	f.proxy = "127.0.0.1:31418"
	f.apkRunning = true
	m := managerWith(f)
	port := freePorts(t, 1)

	if err := m.Start(api.StartRequest{
		Mode: api.ModeRoot,
		Port: port, Serial: "fake-1", DNS: "223.5.5.5",
	}); err != nil {
		t.Fatalf("root 隧道启动失败: %v", err)
	}
	if !f.hasCall("ClearGlobalProxy") {
		t.Error("root 启动前未清除残留系统代理")
	}
	if !f.hasCall("ForceStopPackage") {
		t.Error("root 启动前未关闭运行中的手机端 App（会导致双隧道抢路由）")
	}
	if !f.hasCall("StartRootBackground") {
		t.Error("未调用 StartRootBackground 启动 rvtdev")
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("停止失败: %v", err)
	}
	if f.callCount("CleanupRootRoutes") < 2 {
		t.Errorf("CleanupRootRoutes 期望至少调用 2 次（启动前+停止后），实际 %d 次", f.callCount("CleanupRootRoutes"))
	}
}

// TestAutoInstallAPKOnNewPhone 覆盖「新手机未安装 App 时自动安装本地 rvt-tether.apk」。
func TestAutoInstallAPKOnNewPhone(t *testing.T) {
	withFastAPK(t)
	origFindAPK := findAPKFunc
	findAPKFunc = func() (string, bool) { return "构建设备端/rvt-tether.apk", true }
	t.Cleanup(func() { findAPKFunc = origFindAPK })

	f := newFakeDevice()
	f.root = false
	f.hasPackage = false
	m := managerWith(f)
	port := freePorts(t, 1)

	if err := m.Start(api.StartRequest{
		Mode: api.ModeAPK, Port: port, Serial: "fake-1", DNS: "223.5.5.5",
	}); err != nil {
		t.Fatalf("新手机自动安装 App 并启动失败: %v", err)
	}
	if f.callCount("InstallAPK") != 1 {
		t.Fatalf("期望调用 InstallAPK 1 次，实际 %d 次", f.callCount("InstallAPK"))
	}
	if f.callCount("LaunchTetherApp") != 1 {
		t.Fatalf("期望调用 LaunchTetherApp 1 次，实际 %d 次", f.callCount("LaunchTetherApp"))
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("停止失败: %v", err)
	}
}
