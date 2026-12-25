package app

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/Escapedurance/reversetether/internal/adb"
	"github.com/Escapedurance/reversetether/internal/api"
)

// fakeDevice 是 device 的进程内实现，用来在没有手机的情况下跑通启停流程。
//
// 它把所有「对手机产生影响」的动作都记进 calls，测试据此断言
// 启动时该设的代理有没有设、回滚时该拆的端口反转有没有拆。
type fakeDevice struct {
	mu sync.Mutex

	serial  string
	devices []adb.Device

	root            bool
	hasPackage      bool
	apkRunning      bool
	rootProcRunning bool
	rootStartErr    error
	rootDieOnStart  bool
	rootLogOut      string
	lastRootCmd     string
	installAPKErr   error

	// noPhysicalNet 模拟飞行模式且没有 WiFi：手机侧没有任何物理网络，
	// 拿不到运营商/路由器下发的 DNS 服务器地址。
	noPhysicalNet bool

	proxy string

	reverse map[int]bool

	canReach bool

	// 故障注入。
	openErr       error
	reverseErr    error
	setProxyFail  bool
	clearFail     bool
	selectErr     error
	proxyReadFail bool
	// listErr 模拟「枚举设备这一步本身就失败」——adb 服务端卡死时
	// 命令会超时而不是返回空列表。它跟「确实没有设备」必须分开处理。
	listErr error

	// 手机端 App 的投射行为。
	//
	// 默认「拉起即运行」，对应用户在授权弹窗上点了确定；launchNoStart 模拟
	// 弹窗没被点（或点了拒绝），此时 APKRunning 一直为 false。
	launchErr     error
	launchNoStart bool
	launchPort    int
	launchDNS     string
	launchKey     string

	// snapshot 覆盖 Snapshot 的返回值；snapshotSet 为 false 时用 devices[0] 的默认值。
	snapshot    adb.DeviceSnapshot
	snapshotSet bool

	shellFn func(args ...string) (string, error)

	calls []string
}

func newFakeDevice() *fakeDevice {
	return &fakeDevice{
		serial:   "fake-1",
		devices:  []adb.Device{{Serial: "fake-1", State: "device", Model: "Fake", Android: "14", ABI: "arm64-v8a"}},
		reverse:  map[int]bool{},
		canReach: true,
	}
}

func (f *fakeDevice) record(name string) {
	f.calls = append(f.calls, name)
}

// hasCall 判断某个动作是否被调用过（允许重复）。
func (f *fakeDevice) hasCall(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == name {
			return true
		}
	}
	return false
}

func (f *fakeDevice) callCount(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == name {
			n++
		}
	}
	return n
}

// callIndex 返回某个动作第一次出现的下标，没出现过返回 -1。
//
// 用来断言两条命令的先后：先用 force-stop 把旧实例杀掉，再去拉起新的，
// 顺序反了会让刚启动的隧道被自己关掉。
func (f *fakeDevice) callIndex(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, c := range f.calls {
		if c == name {
			return i
		}
	}
	return -1
}

func (f *fakeDevice) Serial() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.serial
}

func (f *fakeDevice) Select() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Select")
	return f.selectErr
}

func (f *fakeDevice) Devices() ([]adb.Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// 必须返回副本：真实的 Client.Devices() 每次都重新解析 adb 输出，
	// 调用方往里写详情不会回灌到下一次枚举。若这里直接返回 f.devices，
	// RefreshDevices 的「补详情」会顺手改掉源数据，把「重复读详情」的
	// 缺陷掩盖过去。
	if f.devices == nil {
		return nil, f.listErr
	}
	out := make([]adb.Device, len(f.devices))
	copy(out, f.devices)
	return out, f.listErr
}

func (f *fakeDevice) Snapshot() adb.DeviceSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Snapshot")
	if f.snapshotSet {
		return f.snapshot
	}
	return adb.DeviceSnapshot{
		Device:  f.devices[0],
		Android: "14",
		ABI:     "arm64-v8a",
		Rooted:  f.root,
	}
}

func (f *fakeDevice) WaitForDevice(seconds int, onStep func(string)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("WaitForDevice")
	if onStep != nil {
		onStep("设备已就绪")
	}
	return nil
}

func (f *fakeDevice) Shell(args ...string) (string, error) {
	f.mu.Lock()
	f.record("Shell")
	fn := f.shellFn
	rootLog := f.rootLogOut
	f.mu.Unlock()
	if fn != nil {
		return fn(args...)
	}
	if len(args) > 0 && args[0] == "tail" && rootLog != "" {
		return rootLog, nil
	}
	return "", nil
}

func (f *fakeDevice) Push(local, remote string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Push")
	return nil
}

func (f *fakeDevice) Chmod(remote string, mode string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Chmod")
	return nil
}

func (f *fakeDevice) HasRoot() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.root
}

func (f *fakeDevice) ClearRootCache() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("ClearRootCache")
}

func (f *fakeDevice) StartRootBackground(command, logFile string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("StartRootBackground")
	f.lastRootCmd = command
	if f.rootStartErr != nil {
		return "su: permission denied", f.rootStartErr
	}
	if !f.rootDieOnStart {
		f.rootProcRunning = true
	}
	return "", nil
}

func (f *fakeDevice) RootProcessRunning(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rootProcRunning
}

func (f *fakeDevice) CleanupRootRoutes(tunName string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("CleanupRootRoutes")
}

func (f *fakeDevice) Prop(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return "arm64-v8a"
}

func (f *fakeDevice) Reverse(port int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(fmt.Sprintf("Reverse:%d", port))
	if f.reverseErr != nil {
		return f.reverseErr
	}
	f.reverse[port] = true
	return nil
}

func (f *fakeDevice) HasReverse(port int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reverse[port]
}

func (f *fakeDevice) RemoveReverse(port int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(fmt.Sprintf("RemoveReverse:%d", port))
	delete(f.reverse, port)
}

func (f *fakeDevice) SetGlobalProxy(host string, port int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("SetGlobalProxy")
	if f.setProxyFail {
		return errors.New("settings 服务未就绪")
	}
	f.proxy = fmt.Sprintf("%s:%d", host, port)
	return nil
}

func (f *fakeDevice) GlobalProxy() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.proxy
}

func (f *fakeDevice) GlobalProxyChecked() (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.proxyReadFail {
		// 模拟 settings 服务没就绪：命令失败，读不到值。
		return "", false
	}
	return f.proxy, true
}

func (f *fakeDevice) ClearGlobalProxy() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("ClearGlobalProxy")
	if !f.clearFail {
		f.proxy = ""
	}
}

func (f *fakeDevice) HasPackage(pkg string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("HasPackage")
	return f.hasPackage
}

func (f *fakeDevice) InstallAPK(localPath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("InstallAPK")
	if f.installAPKErr != nil {
		return f.installAPKErr
	}
	f.hasPackage = true
	return nil
}

func (f *fakeDevice) LaunchTetherApp(pkg string, port int, dns string, keyHex string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("LaunchTetherApp")
	f.launchPort = port
	f.launchDNS = dns
	f.launchKey = keyHex
	if f.launchErr != nil {
		return "Error: Activity class {com.rvt.tether/.Main} does not exist.", f.launchErr
	}
	if !f.launchNoStart {
		// 授权通过后 VpnService 起进程，随后 APKRunning 才能看到它。
		f.apkRunning = true
	}
	return "", nil
}

func (f *fakeDevice) APKRunning(pkg string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.apkRunning
}

func (f *fakeDevice) ForceStopPackage(pkg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("ForceStopPackage")
	f.apkRunning = false
}

func (f *fakeDevice) ForceStopPackageChecked(pkg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("ForceStopPackageChecked")
	f.apkRunning = false
	return nil
}

func (f *fakeDevice) APKTunnelUp(pkg string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return false
}

func (f *fakeDevice) KillRoot(pattern string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("KillRoot")
}

func (f *fakeDevice) HasDefaultNetwork() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return true
}

func (f *fakeDevice) HasPhysicalNetwork() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.noPhysicalNet
}

func (f *fakeDevice) CanReachHostPort(port int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.canReach
}

// managerWith 构造一个注入了假设备的管理器。
func managerWith(f *fakeDevice) *Manager {
	m := New()
	m.openDevice = func(serial string) (device, error) {
		if f.openErr != nil {
			return nil, f.openErr
		}
		return f, nil
	}
	return m
}

// freePorts 找一段连续 n 个空闲端口，返回起始端口。
//
// 代理模式要占「HTTP 端口」和「HTTP+1」两个连续端口，随机挑一个
// 很容易撞上已被占用的邻居，所以成段探测。
func freePorts(t *testing.T, n int) int {
	t.Helper()
	for attempt := 0; attempt < 50; attempt++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("探测端口失败: %v", err)
		}
		base := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()

		var held []net.Listener
		ok := true
		for i := 0; i < n; i++ {
			l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", base+i))
			if err != nil {
				ok = false
				break
			}
			held = append(held, l)
		}
		for _, l := range held {
			_ = l.Close()
		}
		if ok {
			return base
		}
	}
	t.Fatal("连续 50 次都没找到可用的连续端口")
	return 0
}

func TestNormalizeStartRequest(t *testing.T) {
	// 端口留 0 要落到默认值，模式留空默认为 apk。
	cfg := normalizeStartRequest(api.StartRequest{})
	if cfg.Mode != api.ModeAPK {
		t.Errorf("Mode = %q，期望默认 apk", cfg.Mode)
	}
	if cfg.Port != DefaultTunnelPort {
		t.Errorf("Port = %d，期望默认值 %d", cfg.Port, DefaultTunnelPort)
	}

	// 负的等待时间要夹到 0：直接拿去 sleep 会 panic。
	cfg = normalizeStartRequest(api.StartRequest{Mode: api.ModeAPK, WaitSec: -5})
	if cfg.WaitSec != 0 {
		t.Errorf("WaitSec = %d，期望被夹到 0", cfg.WaitSec)
	}

	// 显式指定时不能被默认值覆盖。
	cfg = normalizeStartRequest(api.StartRequest{
		Mode: api.ModeAPK, Port: 45678, WaitSec: 12, Serial: "abc",
	})
	if cfg.Mode != api.ModeAPK || cfg.Port != 45678 || cfg.WaitSec != 12 || cfg.Serial != "abc" {
		t.Errorf("显式配置被改写: %+v", cfg)
	}
}

func TestStartRejectsUnknownMode(t *testing.T) {
	m := New()
	err := m.Start(api.StartRequest{Mode: "bogus"})
	if err == nil {
		t.Fatal("未知模式应当报错")
	}
	if !strings.Contains(err.Error(), "未知模式") {
		t.Errorf("错误信息不含「未知模式」: %v", err)
	}
	if m.Running() {
		t.Error("失败后不应处于运行状态")
	}
	m.mu.Lock()
	lastErr := m.lastErr
	m.mu.Unlock()
	if lastErr == "" {
		t.Error("失败原因应当记录到 lastErr，否则界面无从显示")
	}
}

func TestStartRejectsWhenAlreadyRunning(t *testing.T) {
	m := New()
	m.running = true
	if err := m.Start(api.StartRequest{Mode: api.ModeAPK}); err == nil ||
		!strings.Contains(err.Error(), "已经在运行") {
		t.Fatalf("期望「已经在运行」错误，得到 %v", err)
	}
}

func TestStartRejectsConcurrentStart(t *testing.T) {
	m := New()
	m.starting = true
	if err := m.Start(api.StartRequest{Mode: api.ModeAPK}); err == nil ||
		!strings.Contains(err.Error(), "正在启动") {
		t.Fatalf("期望「正在启动」错误，得到 %v", err)
	}
}

func TestStartPropagatesDeviceOpenError(t *testing.T) {
	f := newFakeDevice()
	f.openErr = errors.New("找不到 adb")
	m := managerWith(f)

	if err := m.Start(api.StartRequest{Mode: api.ModeAPK}); err == nil ||
		!strings.Contains(err.Error(), "找不到 adb") {
		t.Fatalf("期望透传设备打开错误，得到 %v", err)
	}
	if m.Running() {
		t.Error("设备打不开时不应进入运行状态")
	}
}

// freePortsAt 检查从 base 开始的连续 n 个端口是否可以被重新监听。
func freePortsAt(base, n int) error {
	var held []net.Listener
	defer func() {
		for _, l := range held {
			_ = l.Close()
		}
	}()
	for i := 0; i < n; i++ {
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", base+i))
		if err != nil {
			return fmt.Errorf("端口 %d 仍被占用: %w", base+i, err)
		}
		held = append(held, l)
	}
	return nil
}

func TestStopTunnelAppClosesResidual(t *testing.T) {
	f := newFakeDevice()
	f.apkRunning = true

	if !stopTunnelApp(New().Hub(), f, "测试") {
		t.Fatal("检测到残留隧道 App 时应当返回 true")
	}
	if f.APKRunning(apkPackage) {
		t.Error("残留的隧道 App 应当被关闭")
	}
	if !f.hasCall("ForceStopPackage") {
		t.Error("应当调用 force-stop")
	}

	// 本来就没运行时不应产生任何 force-stop。
	f2 := newFakeDevice()
	if stopTunnelApp(New().Hub(), f2, "测试") {
		t.Error("没有残留时应当返回 false")
	}
	if f2.hasCall("ForceStopPackage") {
		t.Error("没有残留时不该调用 force-stop")
	}
}
