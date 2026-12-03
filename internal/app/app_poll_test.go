package app

import (
	"errors"
	"testing"
	"time"

	"github.com/Escapedurance/reversetether/internal/adb"
)

// fastADBRecovery 把自愈窗口压到零，否则真实取值下一条用例要等 24 秒。
func fastADBRecovery(t *testing.T) {
	t.Helper()
	oldSettle, oldCooldown := adbRestartSettle, adbRestartCooldown
	adbRestartSettle = 0
	adbRestartCooldown = time.Minute
	t.Cleanup(func() {
		adbRestartSettle, adbRestartCooldown = oldSettle, oldCooldown
	})
}

// pollManager 造一个只用假设备的管理器，restarts 记录 adb 重启次数。
func pollManager(f *fakeDevice) (*Manager, *int) {
	m := New()
	m.openDevice = func(string) (device, error) { return f, nil }
	restarts := 0
	m.restartADB = func() error {
		restarts++
		return nil
	}
	return m, &restarts
}

// TestPollDevicesDoesNotRestartWithDevice：能看到设备时绝不该动 adb 服务端。
//
// 重启会拆掉 reverse 隧道，正常插着手机时误触发就是「共享莫名其妙断了」。
func TestPollDevicesDoesNotRestartWithDevice(t *testing.T) {
	fastADBRecovery(t)
	f := newFakeDevice()
	m, restarts := pollManager(f)

	for i := 0; i < 5; i++ {
		if list := m.PollDevices(); len(list) == 0 {
			t.Fatalf("第 %d 轮：应当看到设备", i+1)
		}
	}
	if *restarts != 0 {
		t.Errorf("有设备时重启了 %d 次 adb，期望 0 次", *restarts)
	}
}

// TestPollDevicesRestartsAfterConsecutiveEmptyPolls 覆盖本次的真实故障：
// 手机在设备管理器里好好的，adb devices 却一直是空的。
func TestPollDevicesRestartsAfterConsecutiveEmptyPolls(t *testing.T) {
	fastADBRecovery(t)
	f := newFakeDevice()
	f.devices = nil
	m, restarts := pollManager(f)
	// Windows 上 time.Now 的粒度可能到毫秒级，取同一个 tick 时
	// Since 的严格 After 判断会把刚写的日志漏掉，所以往回让一秒。
	since := time.Now().Add(-time.Second)

	for i := 1; i < adbEmptyPollsBeforeRestart; i++ {
		m.PollDevices()
		if *restarts != 0 {
			t.Fatalf("第 %d 轮就重启了，阈值是 %d 轮", i, adbEmptyPollsBeforeRestart)
		}
	}

	m.PollDevices()
	if *restarts != 1 {
		t.Fatalf("连续空轮后应重启一次 adb，实际 %d 次", *restarts)
	}
	if !logHasSince(m.hub, since, "已自动重启 adb 服务端") {
		t.Error("自愈动作应当写进日志，否则用户不知道程序做过什么")
	}
}

// TestPollDevicesHonorsCooldown：重启无效时不能每 8 秒杀死一次服务端。
//
// 手机真的没插时，无节制的 kill-server 会把别的 adb 使用者（Android Studio）
// 一起打断。
func TestPollDevicesHonorsCooldown(t *testing.T) {
	fastADBRecovery(t)
	adbRestartCooldown = time.Hour
	f := newFakeDevice()
	f.devices = nil
	m, restarts := pollManager(f)

	for i := 0; i < adbEmptyPollsBeforeRestart*3; i++ {
		m.PollDevices()
	}
	if *restarts != 1 {
		t.Errorf("冷却期内重启了 %d 次，期望只有 1 次", *restarts)
	}
}

// TestPollDevicesSkipsRestartWhileRunning：共享期间不能重启服务端。
func TestPollDevicesSkipsRestartWhileRunning(t *testing.T) {
	fastADBRecovery(t)
	f := newFakeDevice()
	f.devices = nil
	m, restarts := pollManager(f)
	m.mu.Lock()
	m.running = true
	m.mu.Unlock()

	for i := 0; i < adbEmptyPollsBeforeRestart*3; i++ {
		m.PollDevices()
	}
	if *restarts != 0 {
		t.Errorf("共享运行中重启了 %d 次 adb，期望 0 次", *restarts)
	}
}

// TestPollDevicesSkipsRestartWhenDeviceListed：列表里有设备就说明服务端是活的。
//
// 设备处于 offline / unauthorized 时列表同样非空 —— 那种情况该提示用户
// 去手机上点「允许调试」，重启服务端没用，只会打断别的 adb 会话。
func TestPollDevicesSkipsRestartWhenDeviceListed(t *testing.T) {
	fastADBRecovery(t)
	f := newFakeDevice()
	f.devices = []adb.Device{{Serial: "fake-1", State: "offline", Model: "Fake"}}
	m, restarts := pollManager(f)

	for i := 0; i < adbEmptyPollsBeforeRestart*3; i++ {
		m.PollDevices()
	}
	if *restarts != 0 {
		t.Errorf("设备已列出（offline）却重启了 %d 次 adb，期望 0 次", *restarts)
	}
}

// TestPollDevicesRestartFailureIsLogged：重启失败只记日志，不能把轮询打挂。
func TestPollDevicesRestartFailureIsLogged(t *testing.T) {
	fastADBRecovery(t)
	f := newFakeDevice()
	f.devices = nil
	m, restarts := pollManager(f)
	failing := 0
	m.restartADB = func() error {
		failing++
		return errors.New("adb 不存在")
	}
	// Windows 上 time.Now 的粒度可能到毫秒级，取同一个 tick 时
	// Since 的严格 After 判断会把刚写的日志漏掉，所以往回让一秒。
	since := time.Now().Add(-time.Second)

	for i := 0; i < adbEmptyPollsBeforeRestart; i++ {
		m.PollDevices()
	}
	if failing != 1 || *restarts != 0 {
		t.Fatalf("失败路径调用次数 = %d，期望 1", failing)
	}
	if !logHasSince(m.hub, since, "重启 adb 服务端失败") {
		t.Error("重启失败应当写日志")
	}
}

// TestPollDevicesRecoversDeviceAfterRestart：重启后这一轮就该看到设备。
func TestPollDevicesRecoversDeviceAfterRestart(t *testing.T) {
	fastADBRecovery(t)
	f := newFakeDevice()
	f.devices = nil
	m, _ := pollManager(f)
	// 第一次重启时把设备「插上」，模拟服务端状态刷新后枚举恢复。
	m.restartADB = func() error {
		f.mu.Lock()
		f.devices = []adb.Device{{Serial: "fake-1", State: "device", Model: "Fake"}}
		f.mu.Unlock()
		return nil
	}

	var list []adb.Device
	for i := 0; i < adbEmptyPollsBeforeRestart; i++ {
		list = m.PollDevices()
	}
	if len(list) != 1 {
		t.Fatalf("重启后本轮就该看到设备，实际 %d 台", len(list))
	}
	if m.Serial() != "fake-1" {
		t.Errorf("选中设备 = %q，期望 fake-1", m.Serial())
	}
}

// TestPollDevicesRestartsWhenADBUnresponsive 覆盖本次实测到的故障：
// adb 服务端进程还在、5037 端口还在监听，但它对任何请求都不回应。
//
// 这种状态下 `adb devices` 是超时而不是返回空列表，界面上如果只显示
// 「未检测到设备」，用户会去插拔数据线 —— 白费力气，因为问题在电脑上。
func TestPollDevicesRestartsWhenADBUnresponsive(t *testing.T) {
	fastADBRecovery(t)
	f := newFakeDevice()
	f.devices = nil
	f.listErr = errors.New("命令超时（8s）")
	m, restarts := pollManager(f)

	// 阈值比「没插手机」那一档更小：每轮都要等 8 秒超时，不能让用户干等。
	for i := 0; i < adbBrokenPollsBeforeRestart; i++ {
		m.PollDevices()
	}
	if *restarts != 1 {
		t.Fatalf("adb 无响应 %d 轮后应重启一次，实际 %d 次",
			adbBrokenPollsBeforeRestart, *restarts)
	}
}

// TestPollDevicesUnresponsiveRestartsFasterThanEmpty：adb 无响应要比重启「空列表」更急。
//
// 空列表通常只是手机没插；无响应则是电脑上出问题了，两者不该同等对待。
func TestPollDevicesUnresponsiveRestartsFasterThanEmpty(t *testing.T) {
	if adbBrokenPollsBeforeRestart >= adbEmptyPollsBeforeRestart {
		t.Fatalf("无响应的阈值 (%d) 不该大于等于空列表的阈值 (%d)",
			adbBrokenPollsBeforeRestart, adbEmptyPollsBeforeRestart)
	}
}

// TestPollDevicesKeepsCacheWhenADBUnresponsive：adb 问不出结果时不要清空已知设备。
//
// 手机可能好好插着，只是服务端卡了。此时界面上继续显示它，
// 比显示「未检测到设备」更接近真相。
func TestPollDevicesKeepsCacheWhenADBUnresponsive(t *testing.T) {
	fastADBRecovery(t)
	f := newFakeDevice()
	f.devices = []adb.Device{{Serial: "fake-1", State: "device", Model: "Fake"}}
	m, _ := pollManager(f)
	m.PollDevices()

	f.listErr = errors.New("命令超时（8s）")
	got := m.PollDevices()
	if len(got) != 1 || got[0].Serial != "fake-1" {
		t.Fatalf("adb 无响应时不该丢掉已知设备，实际 %v", got)
	}
}
