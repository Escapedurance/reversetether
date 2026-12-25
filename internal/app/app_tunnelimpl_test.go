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
	if len(f.launchKey) != 64 {
		t.Fatalf("期望向手机端透传 64 位十六进制会话密钥，实际长度=%d", len(f.launchKey))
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

// TestRootModeRejected 验证已移除的 root 模式会被拒绝。
func TestRootModeRejected(t *testing.T) {
	f := newFakeDevice()
	f.root = true
	m := managerWith(f)
	port := freePorts(t, 1)

	err := m.Start(api.StartRequest{
		Mode: api.Mode("root"),
		Port: port, Serial: "fake-1",
	})
	if err == nil {
		t.Fatal("已移除的 root 模式应当报错")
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
