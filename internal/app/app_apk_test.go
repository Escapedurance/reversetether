package app

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Escapedurance/reversetether/internal/api"
)

// withFastAPK 把 startAPK 的等待节奏压到几乎为零，并强制直连。
//
// 真实节奏下「App 没起来」要轮询 15 × 400ms，再加上关旧实例的 600ms
// 和等中继监听的 300ms，一条用例就 7 秒，整套跑下来没人愿意等。
func withFastAPK(t *testing.T) {
	t.Helper()
	t.Setenv("RVT_NO_UPSTREAM", "1")

	oldReady, oldEvery, oldTries, oldGap := apkRelayReady, apkPollEvery, apkPollTries, apkStopGap
	apkRelayReady = 20 * time.Millisecond
	apkPollEvery = time.Millisecond
	apkPollTries = 15
	apkStopGap = 0
	t.Cleanup(func() {
		apkRelayReady, apkPollEvery, apkPollTries, apkStopGap = oldReady, oldEvery, oldTries, oldGap
	})
}

// apkDevice 造一台「装着 App、但没有 root」的设备。
func apkDevice() *fakeDevice {
	f := newFakeDevice()
	f.root = false
	f.hasPackage = true
	return f
}

// hubMessages 把日志总线里的内容拼成一串，便于用子串断言。
func hubMessages(m *Manager) string {
	var b strings.Builder
	for _, e := range m.Hub().Since(time.Time{}) {
		b.WriteString(string(e.Level))
		b.WriteString(" ")
		b.WriteString(e.Message)
		b.WriteString("\n")
	}
	return b.String()
}

// waitDial 反复尝试连接 addr，直到成功或超时。
//
// 中继是在 goroutine 里绑端口的，用例里不能假设它已经就绪。
func waitDial(t *testing.T, addr string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("中继没有监听 %s: %v", addr, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestStartAPKSuccess 覆盖免 root 隧道的主路径：
// 端口反转 → 中继监听 → 拉起 App → 会话可用 → 停止时全部回收。
func TestStartAPKSuccess(t *testing.T) {
	withFastAPK(t)

	f := apkDevice()
	m := managerWith(f)
	port := freePorts(t, 1)

	if err := m.Start(api.StartRequest{
		Mode: api.ModeAPK, Port: port, Serial: "fake-1", DNS: "10.1.2.3",
	}); err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	if !m.Running() {
		t.Fatal("启动成功后 Running 应当为 true")
	}

	// 手机侧必须有指向电脑端口的反转，否则 App 的流无处可去。
	if !f.HasReverse(port) {
		t.Errorf("端口反转没建在 %d 上", port)
	}
	// 拉起 App 时要带上端口和 DNS：App 靠这两个参数才知道往哪连、问谁要解析。
	if got := f.callCount("LaunchTetherApp"); got != 1 {
		t.Errorf("LaunchTetherApp 调用了 %d 次，期望 1 次", got)
	}
	if f.launchPort != port {
		t.Errorf("传给 App 的端口 = %d，期望 %d", f.launchPort, port)
	}
	if f.launchDNS != "10.1.2.3" {
		t.Errorf("传给 App 的 DNS = %q，期望 10.1.2.3", f.launchDNS)
	}

	// 会话要标成 apk 模式：停止时据此走 force-stop 而不是杀 root 进程。
	sess, ok := m.session.(*tunnelSession)
	if !ok {
		t.Fatalf("会话类型 = %T，期望 *tunnelSession", m.session)
	}
	if !sess.apk {
		t.Error("会话没有标记为 apk 模式，停止时会去杀不存在的 root 进程")
	}
	link := sess.LinkStatus()
	if !link.OK || link.Message == "" {
		t.Errorf("启动成功后初始链路状态异常: %+v", link)
	}

	// 中继要真在监听：接口探测端口存活就是看这个。
	waitDial(t, fmt.Sprintf("127.0.0.1:%d", port), time.Second)

	if err := m.Stop(); err != nil {
		t.Fatalf("停止失败: %v", err)
	}
	if m.Running() {
		t.Error("停止后 Running 应当为 false")
	}
	if f.APKRunning(apkPackage) {
		t.Error("停止后手机端 App 应当被关闭")
	}
	if !f.hasCall("ForceStopPackageChecked") {
		t.Error("apk 模式停止时必须用带确认的 force-stop")
	}
	if f.HasReverse(port) {
		t.Error("停止后端口反转应当被拆除")
	}
	// 端口要放干净，否则用户立刻重试会撞上「端口被占用」。
	if err := freePortsAt(port, 1); err != nil {
		t.Errorf("停止后端口未释放: %v", err)
	}
}

// TestStartAPKClearsLeftoverProxy 验证进入隧道前先拆掉代理模式的系统代理。
//
// 两者并存时部分应用的请求会先被代理抢走，表现为「隧道通了但某些应用没网」。
func TestStartAPKClearsLeftoverProxy(t *testing.T) {
	withFastAPK(t)

	f := apkDevice()
	f.proxy = "127.0.0.1:31418"
	m := managerWith(f)

	if err := m.Start(api.StartRequest{
		Mode: api.ModeAPK, Port: freePorts(t, 1), Serial: "fake-1", DNS: "10.1.2.3",
	}); err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	defer m.Stop()

	if got := f.GlobalProxy(); got != "" {
		t.Errorf("残留的系统代理应当被清除，实际 %q", got)
	}
	if msg := hubMessages(m); !strings.Contains(msg, "已清除上次代理模式残留的系统代理") {
		t.Errorf("清理动作没有写进日志，用户无从知道代理被动过:\n%s", msg)
	}
}

// TestStartAPKStopsResidualApp 验证旧实例先被关掉再拉起新的。
//
// 顺序很关键：先关后拉，否则刚启动的隧道会被自己 force-stop 掉。
func TestStartAPKStopsResidualApp(t *testing.T) {
	withFastAPK(t)

	f := apkDevice()
	f.apkRunning = true // 上次被强杀，tun 还挂着
	m := managerWith(f)

	if err := m.Start(api.StartRequest{
		Mode: api.ModeAPK, Port: freePorts(t, 1), Serial: "fake-1", DNS: "10.1.2.3",
	}); err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	defer m.Stop()

	stop := f.callIndex("ForceStopPackage")
	launch := f.callIndex("LaunchTetherApp")
	if stop < 0 {
		t.Fatal("检测到残留实例却没有 force-stop")
	}
	if launch < 0 {
		t.Fatal("没有拉起 App")
	}
	if stop > launch {
		t.Errorf("顺序错了：force-stop 在下标 %d，拉起在下标 %d", stop, launch)
	}
	if msg := hubMessages(m); !strings.Contains(msg, "已关闭残留的手机端 App") {
		t.Errorf("没有告知用户关掉了残留实例:\n%s", msg)
	}
}

// TestStartAPKPortBusy 验证端口被占时不建反转、不拉 App。
func TestStartAPKPortBusy(t *testing.T) {
	withFastAPK(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("占端口失败: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	f := apkDevice()
	m := managerWith(f)

	err = m.Start(api.StartRequest{Mode: api.ModeAPK, Port: port, Serial: "fake-1"})
	if err == nil {
		t.Fatal("端口被占用时应当报错")
	}
	if !strings.Contains(err.Error(), "隧道端口") {
		t.Errorf("错误信息没有指明是隧道端口: %v", err)
	}
	if m.Running() {
		t.Error("失败后不应处于运行状态")
	}
	if len(f.reverse) != 0 {
		t.Error("端口不可用时不该建端口反转")
	}
	if f.hasCall("LaunchTetherApp") {
		t.Error("端口不可用时不该拉起 App")
	}
}

// TestStartAPKReverseFails 验证建反转失败时直接放弃，不留半成品。
func TestStartAPKReverseFails(t *testing.T) {
	withFastAPK(t)

	f := apkDevice()
	f.reverseErr = errors.New("adb reverse 被拒绝")
	m := managerWith(f)
	port := freePorts(t, 1)

	err := m.Start(api.StartRequest{Mode: api.ModeAPK, Port: port, Serial: "fake-1"})
	if err == nil {
		t.Fatal("建端口反转失败时应当报错")
	}
	if !strings.Contains(err.Error(), "adb reverse 被拒绝") {
		t.Errorf("原始错误被吞掉了: %v", err)
	}
	if f.hasCall("LaunchTetherApp") {
		t.Error("没有端口反转时不该拉起 App：App 会连到不存在的端口")
	}
	if err := freePortsAt(port, 1); err != nil {
		t.Errorf("失败后端口未释放: %v", err)
	}
}

// TestStartAPKLaunchFails 验证 am start 失败时回收中继和端口反转。
func TestStartAPKLaunchFails(t *testing.T) {
	withFastAPK(t)

	f := apkDevice()
	f.launchErr = errors.New("exit status 255")
	m := managerWith(f)
	port := freePorts(t, 1)

	err := m.Start(api.StartRequest{Mode: api.ModeAPK, Port: port, Serial: "fake-1"})
	if err == nil {
		t.Fatal("拉起 App 失败时应当报错")
	}
	if !strings.Contains(err.Error(), "启动手机端 App 失败") {
		t.Errorf("错误信息缺少定位线索: %v", err)
	}
	// adb 的原始输出要一起带上，否则用户只看到 exit status 255。
	if !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("没有带上 adb 的输出: %v", err)
	}
	if f.HasReverse(port) {
		t.Error("失败后端口反转应当被拆除")
	}
	if err := freePortsAt(port, 1); err != nil {
		t.Errorf("失败后中继没有释放端口: %v", err)
	}
}

// TestStartAPKAppNotRunningStillStarts 覆盖「授权弹窗没点」：
// 此时不能算失败——用户可能过几秒才点确定，tun 一起来就能用。
func TestStartAPKAppNotRunningStillStarts(t *testing.T) {
	withFastAPK(t)

	f := apkDevice()
	f.launchNoStart = true
	m := managerWith(f)
	port := freePorts(t, 1)

	if err := m.Start(api.StartRequest{
		Mode: api.ModeAPK, Port: port, Serial: "fake-1", DNS: "10.1.2.3",
	}); err != nil {
		t.Fatalf("App 没起来也不该让启动失败: %v", err)
	}
	defer m.Stop()

	if !m.Running() {
		t.Error("会话仍应处于运行状态，等用户授权后自动接管")
	}
	msg := hubMessages(m)
	if !strings.Contains(msg, "还没起来") {
		t.Errorf("没有提示用户去点授权:\n%s", msg)
	}
	if !strings.Contains(msg, "VPN 授权") {
		t.Errorf("提示没有说清是 VPN 授权弹窗:\n%s", msg)
	}
}
