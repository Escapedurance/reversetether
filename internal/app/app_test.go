package app

import (
	"testing"
	"time"

	"github.com/Escapedurance/reversetether/internal/adb"
	"github.com/Escapedurance/reversetether/internal/api"
)

// TestComputeSpeedUsesElapsedTime 验证速率按真实时间差计算，而不是固定分母。
func TestComputeSpeedUsesElapsedTime(t *testing.T) {
	m := New()
	m.lastSample = time.Now().Add(-2 * time.Second)
	m.lastBytesUp = 0
	m.lastBytesDown = 0

	up, down := m.computeSpeed(2_000_000, 4_000_000)
	if up < 900_000 || up > 1_100_000 {
		t.Errorf("上行速率 = %d，期望约 1,000,000", up)
	}
	if down < 1_800_000 || down > 2_200_000 {
		t.Errorf("下行速率 = %d，期望约 2,000,000", down)
	}
}

// TestComputeSpeedRapidCallKeepsLastValue 验证高频调用不会把速率刷成 0。
//
// 界面每秒会拉多次 /api/state，若采样间隔不足 0.5 秒就重算，
// 分母趋近 0 会让显示值剧烈跳动甚至归零。
func TestComputeSpeedRapidCallKeepsLastValue(t *testing.T) {
	m := New()
	m.lastSample = time.Now().Add(-2 * time.Second)
	m.lastBytesUp = 0
	m.lastBytesDown = 0

	up1, down1 := m.computeSpeed(2_000_000, 2_000_000)

	// 立刻再来一次，且字节数大幅增长：必须沿用上次结果。
	up2, down2 := m.computeSpeed(90_000_000, 90_000_000)
	if up2 != up1 || down2 != down1 {
		t.Errorf("快速重采样返回 (%d,%d)，期望沿用 (%d,%d)", up2, down2, up1, down1)
	}
	if up2 == 0 || down2 == 0 {
		t.Error("快速重采样把速率刷成 0 了")
	}
}

// TestComputeSpeedClampsOnCounterReset 验证会话重启导致计数归零时不会出现负值。
func TestComputeSpeedClampsOnCounterReset(t *testing.T) {
	m := New()
	m.lastSample = time.Now().Add(-2 * time.Second)
	m.lastBytesUp = 5_000_000
	m.lastBytesDown = 5_000_000

	up, down := m.computeSpeed(100, 100)
	if up != 0 || down != 0 {
		t.Errorf("计数回退后速率 = (%d,%d)，期望 (0,0)", up, down)
	}
}

// TestStopWithoutSession 验证未启动时停止是幂等的，不报错也不 panic。
func TestStopWithoutSession(t *testing.T) {
	m := New()
	if m.Running() {
		t.Fatal("新建的管理器不应处于运行状态")
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("未运行时 Stop 返回错误: %v", err)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("重复 Stop 返回错误: %v", err)
	}
}

// TestConfigRoundTrip 验证默认配置与读写。
func TestConfigRoundTrip(t *testing.T) {
	m := New()
	def := m.Config()
	if def.Mode != api.ModeProxy {
		t.Errorf("默认模式 = %q，期望 proxy", def.Mode)
	}
	if def.Port != DefaultTunnelPort || def.Proxy != DefaultProxyPort {
		t.Errorf("默认端口 = %d/%d，期望 %d/%d", def.Port, def.Proxy, DefaultTunnelPort, DefaultProxyPort)
	}

	want := api.Config{Mode: api.ModeTunnel, Port: 40000, Proxy: 40001, DNS: "1.1.1.1", WaitSec: 30}
	m.SetConfig(want)
	if got := m.Config(); got != want {
		t.Errorf("配置 = %+v，期望 %+v", got, want)
	}

	m.SetSerial("abc123")
	if m.Serial() != "abc123" {
		t.Errorf("序列号 = %q", m.Serial())
	}
}

// TestDeviceListChanged 验证设备列表变化判定。
//
// 这个判定决定是否重新读取机型/root 等慢字段：漏判会让界面显示过期信息，
// 误判则会在 USB 抖动时反复起 adb 进程。
func TestDeviceListChanged(t *testing.T) {
	base := []adb.Device{{Serial: "A", State: "device"}, {Serial: "B", State: "offline"}}

	cases := []struct {
		name string
		next []adb.Device
		want bool
	}{
		{"完全一致", []adb.Device{{Serial: "A", State: "device"}, {Serial: "B", State: "offline"}}, false},
		{"序列号变化", []adb.Device{{Serial: "A", State: "device"}, {Serial: "C", State: "offline"}}, true},
		{"状态变化", []adb.Device{{Serial: "A", State: "device"}, {Serial: "B", State: "device"}}, true},
		{"数量变化", []adb.Device{{Serial: "A", State: "device"}}, true},
		{"全部空", nil, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := New()
			m.devices = base
			if got := m.deviceListChanged(c.next); got != c.want {
				t.Errorf("deviceListChanged = %v，期望 %v", got, c.want)
			}
		})
	}
}

// TestHasSerial 验证按序列号查找设备。
func TestHasSerial(t *testing.T) {
	list := []adb.Device{{Serial: "A"}, {Serial: "B"}}
	if !hasSerial(list, "B") {
		t.Error("应能找到 B")
	}
	if hasSerial(list, "C") {
		t.Error("不应找到 C")
	}
	if hasSerial(nil, "A") {
		t.Error("空列表不应命中")
	}
}

// TestAvailableModesWithoutDevice 验证没有设备时全隧道模式被标记为不可用且给出原因。
//
// 不能断言代理模式的状态：它取决于本机是否有 adb，测试环境不保证。
func TestAvailableModesWithoutDevice(t *testing.T) {
	infos := New().AvailableModes()
	if len(infos) != 2 {
		t.Fatalf("模式数量 = %d，期望 2", len(infos))
	}

	var tunnel *api.ModeInfo
	for i := range infos {
		if infos[i].ID == api.ModeTunnel {
			tunnel = &infos[i]
		}
	}
	if tunnel == nil {
		t.Fatal("缺少 tunnel 模式")
	}
	if tunnel.Available {
		t.Error("没有设备时 tunnel 模式不应可用")
	}
	if tunnel.Unavailable == "" {
		t.Error("不可用时应给出原因")
	}
}
