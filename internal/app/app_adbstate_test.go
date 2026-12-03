package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/Escapedurance/reversetether/internal/adb"
)

// TestStateADBErrorEmptyWhenEnumerationOK：枚举正常时不该带任何 adb 故障信息。
func TestStateADBErrorEmptyWhenEnumerationOK(t *testing.T) {
	m := New()
	m.openDevice = func(string) (device, error) { return newFakeDevice(), nil }
	m.PollDevices()

	if got := m.State().ADBError; got != "" {
		t.Errorf("枚举正常时 ADBError 应为空，实际 %q", got)
	}
}

// TestStateADBErrorReportsUnresponsiveServer 覆盖本次用户报障的核心：
// 手机插着，Windows 设备管理器看得到，但程序说「未检测到设备」。
//
// 根因是 adb 服务端卡死——命令超时而不是返回空列表。
// 界面必须能区分这两种情况，否则用户会去插拔数据线（问题在电脑上）。
func TestStateADBErrorReportsUnresponsiveServer(t *testing.T) {
	f := newFakeDevice()
	f.devices = nil
	f.listErr = errors.New("命令超时（8s）")

	m := New()
	m.openDevice = func(string) (device, error) { return f, nil }
	m.PollDevices()

	st := m.State()
	if st.ADBError == "" {
		t.Fatal("adb 无响应时 State.ADBError 必须有内容")
	}
	if !strings.Contains(st.ADBError, "adb 服务端无响应") {
		t.Errorf("ADBError 应说明是 adb 服务端无响应，实际 %q", st.ADBError)
	}
	// 文案里不能把责任推给「没插手机」。
	if strings.Contains(st.ADBError, "未检测到设备") {
		t.Errorf("ADBError 不该复用「未检测到设备」的说法: %q", st.ADBError)
	}
}

// TestStateADBErrorClearedAfterRecovery：故障恢复后不能残留旧提示。
func TestStateADBErrorClearedAfterRecovery(t *testing.T) {
	f := newFakeDevice()
	f.devices = nil
	f.listErr = errors.New("命令超时（8s）")

	m := New()
	m.openDevice = func(string) (device, error) { return f, nil }
	m.PollDevices()
	if m.State().ADBError == "" {
		t.Fatal("前置条件不成立：故障期间应当有 ADBError")
	}

	f.mu.Lock()
	f.listErr = nil
	f.devices = []adb.Device{{Serial: "fake-1", State: "device", Model: "Fake"}}
	f.mu.Unlock()
	m.PollDevices()

	if got := m.State().ADBError; got != "" {
		t.Errorf("恢复后 ADBError 应清空，实际 %q", got)
	}
}

// TestStateReportsRestartingDuringRecovery：自动重启期间界面应能看到「正在自愈」。
func TestStateReportsRestartingDuringRecovery(t *testing.T) {
	fastADBRecovery(t)
	f := newFakeDevice()
	f.devices = nil
	f.listErr = errors.New("命令超时（8s）")

	m := New()
	m.openDevice = func(string) (device, error) { return f, nil }
	var restarting bool
	m.restartADB = func() error {
		restarting = m.State().ADBRestarting
		return nil
	}

	for i := 0; i < adbBrokenPollsBeforeRestart; i++ {
		m.PollDevices()
	}
	if !restarting {
		t.Error("重启 adb 服务端期间 State.ADBRestarting 应为 true")
	}
	if m.State().ADBRestarting {
		t.Error("重启结束后 State.ADBRestarting 应复位为 false")
	}
}

// TestStateADBErrorOnMissingADB：adb 找不到时也要说清楚是 adb 的问题。
func TestStateADBErrorOnMissingADB(t *testing.T) {
	m := New()
	m.openDevice = func(string) (device, error) { return nil, errors.New("找不到 adb 可执行文件") }
	m.PollDevices()

	st := m.State()
	if st.ADBError == "" {
		t.Fatal("找不到 adb 时 State.ADBError 必须有内容")
	}
	if !strings.Contains(st.ADBError, "adb") {
		t.Errorf("ADBError 应提到 adb，实际 %q", st.ADBError)
	}
}
