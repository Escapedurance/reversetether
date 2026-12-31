package app

import (
	"testing"

	"github.com/Escapedurance/reversetether/internal/adb"
	"github.com/Escapedurance/reversetether/internal/api"
)

type stubMultiSession struct {
	serial  string
	port    int
	stats   api.Stats
	stopped bool
}

func (s *stubMultiSession) Stop() error                { s.stopped = true; return nil }
func (s *stubMultiSession) Stats() api.Stats           { return s.stats }
func (s *stubMultiSession) Uptime() int64              { return 42 }
func (s *stubMultiSession) LinkStatus() api.LinkStatus { return api.LinkStatus{OK: true} }
func (s *stubMultiSession) Port() int                  { return s.port }
func (s *stubMultiSession) Serial() string             { return s.serial }

func TestManagerMultiDeviceStateAndStopSerial(t *testing.T) {
	m := New()
	sA := &stubMultiSession{
		serial: "SER-A",
		port:   31416,
		stats:  api.Stats{Active: 3, Total: 10, BytesUp: 100, BytesDown: 200},
	}
	sB := &stubMultiSession{
		serial: "SER-B",
		port:   31417,
		stats:  api.Stats{Active: 5, Total: 20, BytesUp: 300, BytesDown: 400},
	}

	m.mu.Lock()
	m.devices = []adb.Device{
		{Serial: "SER-A", State: "device", Model: "PhoneA"},
		{Serial: "SER-B", State: "device", Model: "PhoneB"},
	}
	m.selected = "SER-A"
	m.sessions["SER-A"] = sA
	m.sessions["SER-B"] = sB
	m.session = sA
	m.running = true
	m.mu.Unlock()

	st := m.State()
	if !st.Running || st.ActiveCount != 2 {
		t.Fatalf("State Running=%v ActiveCount=%d, want true / 2", st.Running, st.ActiveCount)
	}
	if st.Stats.Active != 8 || st.Stats.BytesUp != 400 || st.Stats.BytesDown != 600 {
		t.Fatalf("聚合统计异常: %+v", st.Stats)
	}
	if len(st.Devices) != 2 || !st.Devices[0].Running || st.Devices[0].Port != 31416 || !st.Devices[1].Running || st.Devices[1].Port != 31417 {
		t.Fatalf("设备运行标记异常: %+v", st.Devices)
	}

	// 仅停止 SER-A，SER-B 应继续保持运行。
	if err := m.StopSerial("SER-A"); err != nil {
		t.Fatalf("StopSerial(SER-A): %v", err)
	}
	if !sA.stopped || sB.stopped {
		t.Fatalf("sA.stopped=%v sB.stopped=%v, want true/false", sA.stopped, sB.stopped)
	}
	st2 := m.State()
	if !st2.Running || st2.ActiveCount != 1 {
		t.Fatalf("停单台后 Running=%v ActiveCount=%d, want true / 1", st2.Running, st2.ActiveCount)
	}

	// 停止全部
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop(): %v", err)
	}
	if !sB.stopped {
		t.Fatalf("Stop() 后 sB 应已停止")
	}
	st3 := m.State()
	if st3.Running || st3.ActiveCount != 0 {
		t.Fatalf("Stop() 后 Running=%v ActiveCount=%d, want false / 0", st3.Running, st3.ActiveCount)
	}
}

func TestSanitizeBypassApps(t *testing.T) {
	got := adb.SanitizeBypassApps(" com.foo.bar , com.baz.qux;\ncom.foo.bar\nrm -rf / ")
	want := "com.foo.bar,com.baz.qux,rm,-rf"
	if got != want {
		t.Fatalf("SanitizeBypassApps = %q, want %q", got, want)
	}
	if got2 := adb.SanitizeBypassApps("com.ok.app;bad|cmd"); got2 != "com.ok.app" {
		t.Fatalf("带注入字符清洗结果 = %q, want com.ok.app", got2)
	}
}
