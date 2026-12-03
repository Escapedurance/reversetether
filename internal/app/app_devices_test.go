package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Escapedurance/reversetether/internal/adb"
	"github.com/Escapedurance/reversetether/internal/logs"
)

// logHasSince 判断某时间点之后是否有日志包含指定片段。
func logHasSince(hub *logs.Hub, since time.Time, sub string) bool {
	for _, e := range hub.Since(since) {
		if strings.Contains(e.Message, sub) {
			return true
		}
	}
	return false
}

// readyDevice 造一台已就绪、但不带详情的设备。
// adb devices -l 只带 model，Android 版本、ABI、root 状态都得另外查。
func readyDevice(serial string) adb.Device {
	return adb.Device{Serial: serial, State: "device"}
}

// fullSnapshot 造一份完整可用的设备详情。
func fullSnapshot(serial string) adb.DeviceSnapshot {
	return adb.DeviceSnapshot{
		Device:  adb.Device{Serial: serial, State: "device", Model: "Pixel"},
		Android: "14",
		ABI:     "arm64-v8a",
		Rooted:  true,
	}
}

func TestRefreshDevicesEmptyListReturnsNonNil(t *testing.T) {
	f := newFakeDevice()
	f.devices = nil
	m := managerWith(f)

	got := m.RefreshDevices()
	if got == nil {
		t.Fatal("没有设备时应当返回空切片而不是 nil，否则界面渲染要额外判空")
	}
	if len(got) != 0 {
		t.Errorf("期望空列表，实际 %d 条", len(got))
	}
	if m.Serial() != "" {
		t.Errorf("没有设备时不该选中任何序列号，实际 %q", m.Serial())
	}
}

func TestRefreshDevicesFallsBackToCacheWhenAdbBroken(t *testing.T) {
	f := newFakeDevice()
	m := managerWith(f)
	// 上一次刷新留下的缓存。
	m.devices = []adb.Device{{Serial: "cached", State: "device"}}
	f.openErr = errors.New("未找到 adb，请安装 Android SDK 或把 adb 放到程序目录")

	since := time.Now().Add(-time.Second)
	got := m.RefreshDevices()

	if len(got) != 1 || got[0].Serial != "cached" {
		t.Fatalf("adb 不可用时应返回缓存，实际 %+v", got)
	}
	// 只返回缓存而不说原因的话，用户只看到「未检测到设备」，
	// 根本不知道是 adb 没装。日志里必须有依据。
	if !logHasSince(m.Hub(), since, "设备检测失败") {
		t.Error("adb 不可用时应当写日志说明原因")
	}
}

func TestRefreshDevicesWarnIsThrottled(t *testing.T) {
	f := newFakeDevice()
	m := managerWith(f)
	f.openErr = errors.New("未找到 adb")

	since := time.Now().Add(-time.Second)
	// 刷新是每 8 秒一次，不节流会把日志面板刷满。
	for i := 0; i < 5; i++ {
		m.RefreshDevices()
	}

	n := 0
	for _, e := range m.Hub().Since(since) {
		if strings.Contains(e.Message, "设备检测失败") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("一分钟内应当只写一条告警，实际 %d 条", n)
	}
}

func TestRefreshDevicesSkipsNotReadyDevice(t *testing.T) {
	f := newFakeDevice()
	f.devices = []adb.Device{{Serial: "a", State: "unauthorized"}}
	m := managerWith(f)

	got := m.RefreshDevices()
	if len(got) != 1 {
		t.Fatalf("未授权的设备也要出现在列表里（用户才知道该点允许），实际 %d 条", len(got))
	}
	// 未就绪的设备 shell 不可用，不该去查详情和安装状态。
	if n := f.callCount("Snapshot"); n != 0 {
		t.Errorf("未就绪设备不该读详情，实际调用 %d 次", n)
	}
	if n := f.callCount("HasPackage"); n != 0 {
		t.Errorf("未就绪设备不该查安装状态，实际调用 %d 次", n)
	}
}

func TestRefreshDevicesFillsDetails(t *testing.T) {
	f := newFakeDevice()
	f.devices = []adb.Device{readyDevice("a")}
	f.snapshot = fullSnapshot("a")
	f.snapshotSet = true
	m := managerWith(f)

	got := m.RefreshDevices()
	if len(got) != 1 {
		t.Fatalf("期望 1 台设备，实际 %d", len(got))
	}
	if got[0].Model != "Pixel" || got[0].Android != "14" || got[0].ABI != "arm64-v8a" {
		t.Errorf("详情没被填上: %+v", got[0])
	}
	if !got[0].Rooted {
		t.Error("root 状态没被填上")
	}
	if m.Serial() != "a" {
		t.Errorf("唯一设备应当被自动选中，实际 %q", m.Serial())
	}
}

func TestRefreshDevicesDoesNotRereadDetailsWhenUnchanged(t *testing.T) {
	f := newFakeDevice()
	f.devices = []adb.Device{readyDevice("a")}
	f.snapshot = fullSnapshot("a")
	f.snapshotSet = true
	m := managerWith(f)

	first := m.RefreshDevices()
	// 设备属性和列表都没变，第二次不该再跑 adb shell：
	// 每次 Snapshot 都要 getprop 加一次 su 探测，而刷新是 8 秒一轮，
	// 反复重查会把脆弱的 ADB 通道压垮（实测某些机型十几秒就整条失效）。
	second := m.RefreshDevices()

	if n := f.callCount("Snapshot"); n != 1 {
		t.Errorf("列表未变时不该重复读详情，实际读了 %d 次", n)
	}
	// 省掉 adb 调用不等于把详情丢掉：枚举出来的原始列表只有 model，
	// 不把缓存值补回去的话，界面上的系统版本和 ABI 会一次有一次没有。
	for name, list := range map[string][]adb.Device{"第一次": first, "第二次": second} {
		if len(list) != 1 {
			t.Fatalf("%s: 期望 1 台设备，实际 %d", name, len(list))
		}
		d := list[0]
		if d.Model != "Pixel" || d.Android != "14" || d.ABI != "arm64-v8a" || !d.Rooted {
			t.Errorf("%s返回的详情不完整: %+v", name, d)
		}
	}
}

func TestRefreshDevicesStopsRetryingFailingDetail(t *testing.T) {
	f := newFakeDevice()
	f.devices = []adb.Device{readyDevice("a")}
	// 读不到 Android 版本和 ABI，模拟 su 探测失败。
	f.snapshot = adb.DeviceSnapshot{Device: adb.Device{Serial: "a"}, Err: "getprop 超时"}
	f.snapshotSet = true
	m := managerWith(f)

	for i := 0; i < 6; i++ {
		m.RefreshDevices()
	}

	// 前 3 次各读一次，之后应当放弃，避免对着读不到的设备一直打 adb。
	if n := f.callCount("Snapshot"); n != 3 {
		t.Errorf("读不到详情时最多重试 3 次，实际 %d 次", n)
	}
}

func TestRefreshDevicesRechecksAPKOnListChange(t *testing.T) {
	f := newFakeDevice()
	f.devices = []adb.Device{readyDevice("a")}
	f.snapshot = fullSnapshot("a")
	f.snapshotSet = true
	m := managerWith(f)

	m.RefreshDevices()
	first := f.callCount("HasPackage")

	// 同一份列表：安装状态走缓存，不该重复查 pm。
	m.RefreshDevices()
	if n := f.callCount("HasPackage"); n != first {
		t.Errorf("列表未变时不该重复查安装状态，%d -> %d", first, n)
	}

	// 插了第二台设备：缓存要失效，两台都要重新查。
	f.devices = []adb.Device{readyDevice("a"), readyDevice("b")}
	m.RefreshDevices()
	if n := f.callCount("HasPackage"); n <= first {
		t.Errorf("列表变化后应当重新查询安装状态，实际仍是 %d 次", n)
	}
}

func TestRefreshDevicesReselectsWhenSelectedGone(t *testing.T) {
	f := newFakeDevice()
	f.devices = []adb.Device{readyDevice("a")}
	f.snapshot = fullSnapshot("a")
	f.snapshotSet = true
	m := managerWith(f)

	// 之前选中的设备已拔掉。
	m.selected = "unplugged"
	got := m.RefreshDevices()

	if len(got) != 1 || m.Serial() != "a" {
		t.Fatalf("选中的设备不在了应该改选在场的设备，实际 selected=%q", m.Serial())
	}
}

func TestRefreshDevicesKeepsSelectionWhenStillPresent(t *testing.T) {
	f := newFakeDevice()
	f.devices = []adb.Device{readyDevice("a"), readyDevice("b")}
	f.snapshot = fullSnapshot("a")
	f.snapshotSet = true
	m := managerWith(f)
	// 两台设备时用户已经手选过第二台，刷新不能把它抢回第一台。
	m.selected = "b"

	m.RefreshDevices()
	if m.Serial() != "b" {
		t.Errorf("多设备时应保持用户选择，实际 %q", m.Serial())
	}
}

func TestSetSerialSelectsSpecifiedDevice(t *testing.T) {
	f := newFakeDevice()
	f.devices = []adb.Device{readyDevice("a"), readyDevice("b")}
	m := managerWith(f)
	m.RefreshDevices()

	m.SetSerial("b")
	if m.Serial() != "b" {
		t.Errorf("SetSerial 未生效，实际 %q", m.Serial())
	}
}

func TestConfigDefaultsAreUsable(t *testing.T) {
	// 界面一启动就要能拿到一份可用配置，否则首个 Start 会带 0 端口。
	cfg := New().Config()
	if cfg.Port <= 0 || cfg.Proxy <= 0 {
		t.Errorf("默认配置端口不可用: %+v", cfg)
	}
	if cfg.Mode == "" {
		t.Error("默认模式不该为空")
	}
}
