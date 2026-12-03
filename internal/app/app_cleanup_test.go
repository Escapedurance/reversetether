package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/Escapedurance/reversetether/internal/api"
)

// withFastCleanupRetry 把残留代理清理里的两处重试间隔压到 0。
//
// 真实间隔下「没有设备」要等 5 秒、「读不到代理」要等 1.5 秒，
// 这类分支每个用例都等满就没人愿意写测试了。
func withFastCleanupRetry(t *testing.T) {
	t.Helper()
	oldSel, oldRead := cleanupSelectRetry, cleanupProxyReadRetry
	cleanupSelectRetry = 0
	cleanupProxyReadRetry = 0
	t.Cleanup(func() {
		cleanupSelectRetry = oldSel
		cleanupProxyReadRetry = oldRead
	})
}

// cleanupManager 造一个只装了假设备的管理器，并屏蔽真实的 adb 与端口探测。
func cleanupManager(t *testing.T, f *fakeDevice) *Manager {
	t.Helper()
	withFastCleanupRetry(t)
	m := managerWith(f)
	m.ensureADBServer = func() error { return nil }
	// 默认没有任何本机端口在监听。
	m.portListening = func(string) bool { return false }
	return m
}

func TestCleanupSkipsWhenSessionRunning(t *testing.T) {
	f := newFakeDevice()
	opens := 0
	m := New()
	m.openDevice = func(string) (device, error) {
		opens++
		return f, nil
	}
	m.running = true

	cur, err := m.CleanupStaleProxy()
	if err != nil || cur != "" {
		t.Fatalf("运行中不应清理，得到 cur=%q err=%v", cur, err)
	}
	if opens != 0 {
		t.Error("已在运行时不该再去建立设备连接")
	}
}

func TestCleanupWithoutDeviceIsSilent(t *testing.T) {
	f := newFakeDevice()
	f.selectErr = errors.New("没有可用的 Android 设备")
	m := cleanupManager(t, f)

	cur, err := m.CleanupStaleProxy()
	if err != nil || cur != "" {
		t.Fatalf("没有设备时应当静默跳过，得到 cur=%q err=%v", cur, err)
	}
	if f.hasCall("ClearGlobalProxy") {
		t.Error("设备都没选中就不该去改手机设置")
	}
	if m.Serial() != "" {
		t.Errorf("选设备失败后不该记下序列号，实际 %q", m.Serial())
	}
}

func TestCleanupIgnoresEmptyProxy(t *testing.T) {
	f := newFakeDevice()
	m := cleanupManager(t, f)

	cur, err := m.CleanupStaleProxy()
	if err != nil || cur != "" {
		t.Fatalf("手机上没设代理时应当无事发生，得到 cur=%q err=%v", cur, err)
	}
	if f.hasCall("ClearGlobalProxy") {
		t.Error("本来就没有代理，不该发清除命令")
	}
	if m.Serial() != "fake-1" {
		t.Errorf("选中设备后应记录序列号，实际 %q", m.Serial())
	}
}

func TestCleanupClearsOurOwnStalePort(t *testing.T) {
	f := newFakeDevice()
	// 默认端口就是本程序可能写过的值。
	f.proxy = "127.0.0.1:31418"
	m := cleanupManager(t, f)

	cur, err := m.CleanupStaleProxy()
	if err != nil {
		t.Fatalf("清理失败: %v", err)
	}
	if cur != "127.0.0.1:31418" {
		t.Errorf("返回值应为被清掉的地址，实际 %q", cur)
	}
	if got := f.GlobalProxy(); got != "" {
		t.Errorf("残留代理应当被清除，实际 %q", got)
	}
}

func TestCleanupUsesConfiguredPort(t *testing.T) {
	f := newFakeDevice()
	f.proxy = "127.0.0.1:40555"
	m := cleanupManager(t, f)
	// 用户改过端口时，上次残留的也是那个端口，同样要认。
	m.SetConfig(api.Config{Mode: api.ModeProxy, Port: 31416, Proxy: 40555})

	cur, err := m.CleanupStaleProxy()
	if err != nil {
		t.Fatalf("清理失败: %v", err)
	}
	if cur != "127.0.0.1:40555" {
		t.Errorf("配置里的端口也该被识别为残留，实际 %q", cur)
	}
}

func TestCleanupKeepsForeignProxy(t *testing.T) {
	f := newFakeDevice()
	// 用户自己在手机上手设的代理，与本程序无关。
	f.proxy = "10.1.2.3:8080"
	m := cleanupManager(t, f)

	cur, err := m.CleanupStaleProxy()
	if err != nil || cur != "" {
		t.Fatalf("不该动用户的代理，得到 cur=%q err=%v", cur, err)
	}
	if got := f.GlobalProxy(); got != "10.1.2.3:8080" {
		t.Errorf("用户代理被改动了: %q", got)
	}
	if f.hasCall("ClearGlobalProxy") {
		t.Error("不该对用户自己的代理发清除命令")
	}
}

func TestCleanupKeepsProxyWhenAnotherInstanceAlive(t *testing.T) {
	f := newFakeDevice()
	f.proxy = "127.0.0.1:31418"
	m := cleanupManager(t, f)

	var probed string
	m.portListening = func(addr string) bool {
		probed = addr
		return true // 端口上确实有人在服务
	}

	cur, err := m.CleanupStaleProxy()
	if err != nil || cur != "" {
		t.Fatalf("端口仍在监听时应当跳过，得到 cur=%q err=%v", cur, err)
	}
	if probed != "127.0.0.1:31418" {
		t.Errorf("应当探测手机指向的地址，实际探测 %q", probed)
	}
	if got := f.GlobalProxy(); got != "127.0.0.1:31418" {
		t.Errorf("这是另一个实例在用的代理，不该清除，实际 %q", got)
	}
	if f.hasCall("ClearGlobalProxy") {
		t.Error("判定为其他实例在用后不该发清除命令")
	}
}

func TestCleanupStopsResidualTunnelApp(t *testing.T) {
	f := newFakeDevice()
	f.apkRunning = true
	// 代理是干净的，只剩隧道 App 残留。
	f.proxy = ""
	m := cleanupManager(t, f)

	if _, err := m.CleanupStaleProxy(); err != nil {
		t.Fatalf("清理失败: %v", err)
	}
	if f.APKRunning(apkPackage) {
		t.Error("上次退出残留的隧道 App 应当被关闭")
	}
	if !f.hasCall("ForceStopPackage") {
		t.Error("应当调用 force-stop 关闭残留 App")
	}
}

func TestCleanupReportsProxyReadFailure(t *testing.T) {
	f := newFakeDevice()
	f.proxyReadFail = true
	m := cleanupManager(t, f)

	cur, err := m.CleanupStaleProxy()
	if err == nil {
		t.Fatal("读不到系统代理时应当报错，而不是当成「没有代理」跳过")
	}
	if !strings.Contains(err.Error(), "读取手机系统代理失败") {
		t.Errorf("错误信息缺少定位线索: %v", err)
	}
	if cur != "" {
		t.Errorf("没读到值就不该报告清理了某个地址，实际 %q", cur)
	}
	if f.hasCall("ClearGlobalProxy") {
		t.Error("不知道当前值就不该盲目清除")
	}
}

func TestCleanupReportsUnverifiedClear(t *testing.T) {
	f := newFakeDevice()
	f.proxy = "127.0.0.1:31418"
	f.clearFail = true // 清除命令执行了，但值没变
	m := cleanupManager(t, f)

	cur, err := m.CleanupStaleProxy()
	if err == nil {
		t.Fatal("清除后读回仍是原值时必须报错")
	}
	if !strings.Contains(err.Error(), "读回仍是") {
		t.Errorf("错误信息没有说明读回结果: %v", err)
	}
	if cur != "127.0.0.1:31418" {
		t.Errorf("应当返回未能清掉的地址，实际 %q", cur)
	}
}
