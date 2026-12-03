package app

import (
	"strings"
	"testing"
	"time"

	"github.com/Escapedurance/reversetether/internal/adb"
	"github.com/Escapedurance/reversetether/internal/api"
)

// fakeSession 是 session 的进程内实现，用来在不建真实隧道的情况下
// 检查 State() 有没有把会话信息如实搬到快照里。
type fakeSession struct {
	stats      api.Stats
	uptime     int64
	proxyAddr  string
	socksAddr  string
	phoneProxy string
	link       api.LinkStatus

	stops int
}

func (s *fakeSession) Stop() error { s.stops++; return nil }
func (s *fakeSession) Stats() api.Stats {
	return s.stats
}
func (s *fakeSession) Uptime() int64              { return s.uptime }
func (s *fakeSession) ProxyAddr() string          { return s.proxyAddr }
func (s *fakeSession) SOCKSAddr() string          { return s.socksAddr }
func (s *fakeSession) PhoneProxy() string         { return s.phoneProxy }
func (s *fakeSession) LinkStatus() api.LinkStatus { return s.link }

// stateWithDevice 造一个「枚举到一台设备并已选中」的管理器。
func stateWithDevice(d adb.Device, hasAPK bool) *Manager {
	m := New()
	m.devices = []adb.Device{d}
	m.selected = d.Serial
	m.apkInstalled[d.Serial] = hasAPK
	m.apkChecked[d.Serial] = true
	return m
}

// detailedDevice 是一台已授权、详情完整的设备。
func detailedDevice(serial string) adb.Device {
	return adb.Device{Serial: serial, State: "device", Model: "Fake", Android: "14", ABI: "arm64-v8a"}
}

func TestStateBeforeAnythingHappened(t *testing.T) {
	m := New()
	st := m.State()

	if st.Running {
		t.Error("什么都没启动时 Running 应为 false")
	}
	if st.Device != nil {
		t.Errorf("没有设备时 Device 应为 nil，实际 %+v", st.Device)
	}
	if st.Version != Version {
		t.Errorf("Version = %q，期望 %q", st.Version, Version)
	}
	if st.ServerTime.IsZero() {
		t.Error("ServerTime 不能是零值：前端靠它判断后端是否还活着")
	}
	if len(st.Available) != 2 {
		t.Fatalf("应当返回两种模式，实际 %d 个", len(st.Available))
	}
	// 没设备时全隧道必须不可用，且原因要能指导用户下一步。
	if st.Available[1].Available {
		t.Error("没有设备时全隧道不应标为可用")
	}
	if !strings.Contains(st.Available[1].Unavailable, "未检测到设备") {
		t.Errorf("不可用原因不够具体: %q", st.Available[1].Unavailable)
	}
}

// TestStateResolvesSelectedDevice 锁住一个曾经踩过的坑：
// cfg.Serial 启动时是空的，只有 m.selected 被 RefreshDevices 写过，
// 不同步过来的话界面会同时显示「识别到设备」和「未检测到设备」。
func TestStateResolvesSelectedDevice(t *testing.T) {
	d := detailedDevice("fake-1")
	d.Rooted = true
	m := stateWithDevice(d, false)

	st := m.State()
	if st.Device == nil {
		t.Fatal("已选中设备时 Device 不能为 nil")
	}
	if st.Device.Serial != "fake-1" {
		t.Errorf("选中设备 = %q，期望 fake-1", st.Device.Serial)
	}
	if !st.Rooted {
		t.Error("Rooted 应当跟选中设备一致")
	}
	if st.Config.Serial != "fake-1" {
		t.Errorf("Config.Serial 没同步选中设备，实际 %q", st.Config.Serial)
	}
	if len(st.Devices) != 1 || st.Devices[0].Model != "Fake" {
		t.Errorf("设备信息没转换对: %+v", st.Devices)
	}
	if !st.Devices[0].Ready {
		t.Error("state=device 的设备应当标记为 Ready")
	}
}

func TestStateSelectedDeviceMissing(t *testing.T) {
	// 设备被拔掉后 m.selected 还留着旧序列号：不能指向一台不存在的设备。
	m := stateWithDevice(detailedDevice("fake-1"), false)
	m.selected = "gone"

	st := m.State()
	if st.Device != nil {
		t.Errorf("选中设备已不在列表里，Device 应为 nil，实际 %+v", st.Device)
	}
}

func TestStateCarriesSessionSnapshot(t *testing.T) {
	m := stateWithDevice(detailedDevice("fake-1"), false)
	sess := &fakeSession{
		stats:      api.Stats{Active: 3, Total: 9, BytesUp: 1000, BytesDown: 2000, Failures: 1},
		uptime:     42,
		proxyAddr:  "127.0.0.1:31418",
		socksAddr:  "127.0.0.1:31419",
		phoneProxy: "127.0.0.1:31418",
		link:       api.LinkStatus{OK: true, Message: "链路正常", ReverseAlive: true},
	}
	m.running = true
	m.session = sess
	// 让第一次采样就跨过 0.5 秒窗口，否则速率会走「沿用上次值」分支。
	m.lastSample = time.Now().Add(-2 * time.Second)

	st := m.State()
	if !st.Running {
		t.Error("运行中 Running 应为 true")
	}
	if st.Stats.Active != 3 || st.Stats.Total != 9 || st.Stats.Failures != 1 {
		t.Errorf("统计没搬过来: %+v", st.Stats)
	}
	if st.Stats.UpSpeed <= 0 || st.Stats.DownSpeed <= 0 {
		t.Errorf("首次采样应当算出速率，实际 up=%d down=%d", st.Stats.UpSpeed, st.Stats.DownSpeed)
	}
	if st.UptimeSecs != 42 {
		t.Errorf("UptimeSecs = %d，期望 42", st.UptimeSecs)
	}
	if st.ProxyAddr != sess.proxyAddr || st.SOCKSAddr != sess.socksAddr || st.PhoneProxy != sess.phoneProxy {
		t.Errorf("代理地址没搬全: %+v", st)
	}
	if !st.LinkStatus.OK || st.LinkStatus.Message != "链路正常" {
		t.Errorf("链路状态没搬过来: %+v", st.LinkStatus)
	}
}

// TestStateSpeedUsesByteDelta 验证速率是按两次采样的字节差算的，
// 而不是直接拿累计值或固定返回 0（早期漏了这步，界面永远显示 0）。
func TestStateSpeedUsesByteDelta(t *testing.T) {
	m := stateWithDevice(detailedDevice("fake-1"), false)
	sess := &fakeSession{stats: api.Stats{BytesUp: 100, BytesDown: 200}}
	m.running = true
	m.session = sess
	m.lastSample = time.Now().Add(-2 * time.Second)

	st1 := m.State()
	if st1.Stats.UpSpeed <= 0 {
		t.Fatalf("第一次采样就该出速率，实际 %d", st1.Stats.UpSpeed)
	}

	// 再涨 1000 字节，并把上次采样时间往前推 1 秒，模拟一次正常间隔的采样。
	sess.stats.BytesUp = 1100
	sess.stats.BytesDown = 2200
	m.lastSample = time.Now().Add(-1 * time.Second)

	st2 := m.State()
	if st2.Stats.UpSpeed < 900 || st2.Stats.UpSpeed > 1100 {
		t.Errorf("上行速率 = %d，期望约 1000（1000 字节 / 1 秒）", st2.Stats.UpSpeed)
	}
	if st2.Stats.DownSpeed < 1800 || st2.Stats.DownSpeed > 2200 {
		t.Errorf("下行速率 = %d，期望约 2000", st2.Stats.DownSpeed)
	}
}

// TestStateSpeedHoldsWhenPolledTooFast 覆盖界面高频轮询：
// 间隔不足 0.5 秒时必须沿用上次速率，不能把界面刷成 0。
func TestStateSpeedHoldsWhenPolledTooFast(t *testing.T) {
	m := stateWithDevice(detailedDevice("fake-1"), false)
	m.running = true
	m.session = &fakeSession{stats: api.Stats{BytesUp: 5000}}
	m.lastSample = time.Now()
	m.lastUpSpeed = 1234
	m.lastDownSpeed = 5678

	st := m.State()
	if st.Stats.UpSpeed != 1234 || st.Stats.DownSpeed != 5678 {
		t.Errorf("采样太密时应沿用上次速率，实际 up=%d down=%d", st.Stats.UpSpeed, st.Stats.DownSpeed)
	}
}

func TestStateKeepsLastError(t *testing.T) {
	m := New()
	m.lastErr = "设备未 root，也没有安装手机端 App"
	st := m.State()
	if st.LastError != m.lastErr {
		t.Errorf("LastError = %q，期望透传 %q", st.LastError, m.lastErr)
	}
}

// TestStateTunnelAvailability 覆盖全隧道可用性的四种判定。
func TestStateTunnelAvailability(t *testing.T) {
	offline := detailedDevice("fake-1")
	offline.State = "offline" // 连着但没授权 USB 调试

	cases := []struct {
		name    string
		device  *adb.Device
		rooted  bool
		hasAPK  bool
		want    bool
		wantMsg string
	}{
		{name: "有 root", rooted: true, want: true},
		{name: "没 root 但装了 App", hasAPK: true, want: true},
		{
			name: "没 root 也没 App", want: false,
			wantMsg: "设备未 root，也没有安装手机端 App",
		},
		{
			name: "设备未就绪", device: &offline, want: false,
			wantMsg: "设备尚未就绪",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := detailedDevice("fake-1")
			d.Rooted = c.rooted
			if c.device != nil {
				d = *c.device
			}
			m := stateWithDevice(d, c.hasAPK)

			st := m.State()
			if got := st.Available[1].Available; got != c.want {
				t.Errorf("可用性 = %v，期望 %v（原因 %q）", got, c.want, st.Available[1].Unavailable)
			}
			if c.wantMsg != "" && !strings.Contains(st.Available[1].Unavailable, c.wantMsg) {
				t.Errorf("原因 = %q，期望包含 %q", st.Available[1].Unavailable, c.wantMsg)
			}
			if c.want && st.Available[1].Unavailable != "" {
				t.Errorf("可用时不该带原因，实际 %q", st.Available[1].Unavailable)
			}
		})
	}
}

// TestStateDevicesIsCopy 保证 State 不会把内部切片直接交出去：
// 界面拿到后改动它不能影响管理器的状态。
func TestStateDevicesIsCopy(t *testing.T) {
	m := stateWithDevice(detailedDevice("fake-1"), false)
	st := m.State()
	st.Devices[0].Model = "被界面改了"

	if got := m.Devices()[0].Model; got != "Fake" {
		t.Errorf("内部设备列表被外部改动污染: %q", got)
	}
}
