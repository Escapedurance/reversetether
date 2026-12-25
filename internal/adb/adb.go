// Package adb 封装本工程用到的少量 adb 操作。
//
// 只依赖 adb 命令行，不引入 adb 协议库：工程需要的操作很有限，
// 命令行方式在 Windows/macOS/Linux 上行为一致，也便于用户手工复现。
package adb

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ErrNoDevice 表示"当前没有可用设备"，属于可以等待自愈的情况
// （插上 USB、手机上点允许授权都会让它消失）。
var ErrNoDevice = errors.New("没有可用的 Android 设备")

// ErrServerStuck 表示 adb 服务端本身不响应。
//
// 和 ErrNoDevice 是两回事：前者是电脑上的 adb 进程卡死，重启它就能恢复；
// 后者是手机没插或没授权，用户需要动手。混淆两者会让程序在服务端卡死时
// 直接放弃，而不是去把它重启。
var ErrServerStuck = errors.New("adb 服务端无响应")

// Device 描述一台 adb 设备。
type Device struct {
	Serial  string `json:"serial"`
	State   string `json:"state"`
	Model   string `json:"model"`
	Android string `json:"android"`
	ABI     string `json:"abi"`
	Rooted  bool   `json:"rooted"`
}

// Ready 表示设备状态正常可用。
func (d Device) Ready() bool { return d.State == "device" }

// StateNoSerial 表示 adb 能看到设备，但读不到它的序列号。
//
// 这种 transport 的 shell 完全不可用（get-serialno 返回 unknown），
// 通常是手机端 adbd 异常，需要关闭再打开 USB 调试来恢复。
const StateNoSerial = "noserial"

// rootMethod 表示设备上实际可用的 root 命令调用方式。
//
// 不同 root 方案和 ROM 差异很大：
//   - adb root / eng ROM / LineageOS root debugging：shell 本身已是 uid=0，无需 su；
//   - Magisk / KernelSU / APatch：su -c <cmd>；
//   - SuperSU / 部分旧版 ROM / 模拟器：su 0 sh -c <cmd> 或 su root sh -c <cmd>。
type rootMethod int

const (
	rootMethodUnknown rootMethod = iota
	rootMethodNone
	rootMethodDirect
	rootMethodSuDashC
	rootMethodSuZeroSh
	rootMethodSuRootSh
)

// Client 是一个绑定了序列号的 adb 客户端。
type Client struct {
	path   string
	serial string

	// root 检测结果缓存，避免周期性刷新时反复起 adb shell。
	rootMu      sync.Mutex
	rooted      bool
	rootKnown   bool
	rootMethod  rootMethod
	rootChecked time.Time

	// lastRestart 记录上次重启 adb 服务端的时间。
	lastRestart time.Time

	// 系统属性缓存。
	propMu      sync.Mutex
	propCache   map[string]string
	propChecked time.Time
}

// rootCacheTTL 是 root 检测结果的缓存时长。
const rootCacheTTL = 30 * time.Second

// FindAdb 依次在本程序所在目录、PATH、SDK 环境变量、各平台常见安装位置
// 查找 adb，找不到时返回带指引的错误。
//
// 优先查程序自身目录，是为了让发布包自包含：把整个文件夹拷到另一台电脑，
// 里面有 adb.exe 就能直接用，不需要先装 Android SDK。
func FindAdb() (string, error) {
	name := "adb"
	if runtime.GOOS == "windows" {
		name = "adb.exe"
	}

	if exe, err := os.Executable(); err == nil {
		local := filepath.Join(filepath.Dir(exe), name)
		if st, err := os.Stat(local); err == nil && !st.IsDir() {
			return local, nil
		}
	}

	if p, err := exec.LookPath("adb"); err == nil {
		return p, nil
	}

	var dirs []string
	for _, env := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if v := os.Getenv(env); v != "" {
			dirs = append(dirs, filepath.Join(v, "platform-tools"))
		}
	}
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			dirs = append(dirs, filepath.Join(local, "Android", "Sdk", "platform-tools"))
		}
		dirs = append(dirs,
			filepath.Join(home, "AppData", "Local", "Android", "Sdk", "platform-tools"),
			`C:\Android\platform-tools`,
			`C:\platform-tools`,
			`C:\Program Files\Android\platform-tools`,
		)
	} else {
		dirs = append(dirs,
			filepath.Join(home, "Android", "Sdk", "platform-tools"),
			filepath.Join(home, "Library", "Android", "sdk", "platform-tools"),
			"/usr/lib/android-sdk/platform-tools",
			"/opt/android-sdk/platform-tools",
			"/usr/local/share/android-sdk/platform-tools",
		)
	}
	// 便携场景：adb.exe 和 rvt 放在一起，或放在其 platform-tools 子目录。
	if exe, err := os.Executable(); err == nil {
		d := filepath.Dir(exe)
		dirs = append(dirs, d, filepath.Join(d, "platform-tools"), filepath.Join(d, "..", "platform-tools"))
	}

	for _, d := range dirs {
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("未找到 adb：请安装 Android Platform Tools 并把 platform-tools 目录加入 PATH，" +
		"或设置环境变量 ANDROID_HOME 指向 SDK 根目录")
}

// New 创建一个 adb 客户端。serial 为空时自动选定唯一在线设备。
func New(serial string) (*Client, error) {
	p, err := FindAdb()
	if err != nil {
		return nil, err
	}
	return &Client{path: p, serial: serial}, nil
}

// Path 返回 adb 可执行文件路径。
func (c *Client) Path() string { return c.path }

// Serial 返回当前绑定的设备序列号。
func (c *Client) Serial() string { return c.serial }

// SetSerial 绑定序列号。
func (c *Client) SetSerial(s string) { c.serial = s }

// Run 执行一条 adb 命令并返回合并输出。
func (c *Client) Run(args ...string) (string, error) {
	if c.serial != "" {
		args = append([]string{"-s", c.serial}, args...)
	}
	return runWithTimeout(c.path, args, adbTimeout)
}

// adbTimeout 是单条 adb 命令的超时时间。
//
// 设备在 USB 枚举过程中、或 adb 服务端异常时，命令可能长时间不返回。
// 没有超时的话，界面刷新会被这些命令拖死。
const adbTimeout = 15 * time.Second

// installTimeout 是安装手机端 APK 的超时时间（36MB 安装包在 USB 2.0 上可能需要几十秒）。
const installTimeout = 90 * time.Second

// devicesTimeout 是枚举设备的超时时间。
//
// 比通用超时短：服务端健康时 `adb devices` 是毫秒级的，只有服务端卡死
// 才需要等到超时。界面每 8 秒刷一次设备，15 秒的等待会让「未检测到设备」
// 这个提示迟到十几秒才出现。
const devicesTimeout = 8 * time.Second

// serverKillTimeout 是关闭 adb 服务端的超时时间。
//
// 服务端卡死时 `adb kill-server` 也会超时（它得先跟服务端通信），
// 所以这里给个短超时，超时就直接走强杀路径。
const serverKillTimeout = 4 * time.Second

// runWithTimeout 执行一条命令并在超时后强制结束。
//
// 所有 adb 调用都走这里，因此窗口隐藏只需要在这一处设置。
// runMu 把本进程内所有 adb 命令串行化。
//
// 设备状态刷新、残留代理清理、链路健康检查、端口反转守护分属不同 goroutine，
// 并发起来会在同一瞬间开出好几个 adb 客户端。部分机型（实测小米 15）
// 的 ADB 通道扛不住，adb server 会直接崩掉，之后每次调用都要重新拉起
// daemon —— 表现出来就是「设备时有时无、刚插上又找不到」。
// 串行执行把并发度压到 1，代价是单条命令慢一点。
var runMu sync.Mutex

// runWithTimeout 执行一条命令并在超时后强制结束。
//
// 所有 adb 调用都走这里，因此窗口隐藏和串行化只需要在这一处处理。
func runWithTimeout(path string, args []string, timeout time.Duration) (string, error) {
	runMu.Lock()
	defer runMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, path, args...)
	prepareCmd(cmd)

	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return string(out), fmt.Errorf("命令超时（%s）", timeout)
	}
	return string(out), err
}

// Shell 在设备上执行一条命令。
func (c *Client) Shell(args ...string) (string, error) {
	return c.Run(append([]string{"shell"}, args...)...)
}

// Version 返回 adb 版本号首行。
// 这里不带 -s：version 是 host 侧命令，不应绑定设备。
func (c *Client) Version() string {
	out, err := runWithTimeout(c.path, []string{"version"}, adbTimeout)
	if err != nil {
		return "未知"
	}
	line := strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)[0]
	return strings.TrimSpace(line)
}

// Devices 列出全部 adb 设备及其状态。
//
// 第二个返回值区分两种完全不同的情况：
//   - list 为空、err 为 nil：adb 正常应答了，确实没有设备；
//   - err 不为 nil：连 adb 都没能问出结果（服务端卡死、命令超时、
//     adb 不存在）。这种情况必须跟「没插手机」分开处理 —— 前者要重启
//     adb 服务端，后者只需要等用户插线。
//
// 只做轻量枚举，不带设备属性查询——属性要逐台执行 shell 命令，
// 放在周期刷新里会拖慢界面。详细属性由 Info 提供。
func (c *Client) Devices() ([]Device, error) {
	out, err := runWithTimeout(c.path, []string{"devices", "-l"}, devicesTimeout)
	// 判据是「有没有拿到输出」，而不是退出码。
	// adb 在 USB 抖动、daemon 刚拉起时经常输出完整列表却返回非零码，
	// 以前只要 err != nil 就整体丢弃，界面直接变成「未检测到设备」，
	// 而同一时刻手动执行 adb devices 明明能看到手机。
	if strings.TrimSpace(out) == "" {
		if err != nil {
			return nil, fmt.Errorf("询问 adb 设备失败: %w", err)
		}
		return nil, nil
	}
	return parseDevices(out), nil
}

// parseDevices 解析 `adb devices -l` 的输出。
//
// 单独抽出来是为了能直接喂样本测试：这条路径决定了界面显示什么，
// 而它平时只在真机连着时才会走到。
func parseDevices(out string) []Device {
	var list []Device
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of devices") {
			continue
		}

		// adb 在拿不到序列号时会输出 "(no serial number)  device ..."。
		// 这种 transport 看着是 device，实际 shell 完全不可用
		// （get-serialno 返回 unknown），不能当成正常设备。
		if strings.HasPrefix(line, "(no serial number)") {
			list = append(list, Device{Serial: "", State: StateNoSerial})
			continue
		}

		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		// 只认 adb 的合法状态，避免把 "* daemon not running..." 这类
		// 提示行误当成设备（它的第一个字段是 "*"）。
		state := fields[1]
		switch state {
		case "device", "offline", "unauthorized", "recovery", "sideload", "bootloader":
		default:
			continue
		}

		d := Device{Serial: fields[0], State: state}
		for _, f := range fields[2:] {
			if strings.HasPrefix(f, "model:") {
				d.Model = strings.TrimPrefix(f, "model:")
			}
		}
		list = append(list, d)
	}
	return list
}

// ReadyDevices 返回状态正常的设备列表。
func (c *Client) ReadyDevices() []Device {
	list, _ := c.Devices()
	var out []Device
	for _, d := range list {
		if d.Ready() {
			out = append(out, d)
		}
	}
	return out
}

// Select 自动绑定唯一在线设备；多设备时要求调用方指定序列号。
func (c *Client) Select() error {
	out, err := c.Run("devices")
	if err != nil {
		// 命令失败/超时意味着 adb 服务端没给出可信答案。
		// 这跟「没有设备」完全不同：前者要重启服务端，后者等用户插线。
		return fmt.Errorf("%w：%v", ErrServerStuck, err)
	}

	var ready, unauthorized, offline []string
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] == "List" {
			continue
		}
		switch fields[1] {
		case "device":
			ready = append(ready, fields[0])
		case "unauthorized":
			unauthorized = append(unauthorized, fields[0])
		case "offline":
			offline = append(offline, fields[0])
		}
	}

	if c.serial != "" {
		for _, d := range ready {
			if d == c.serial {
				return nil
			}
		}
		if len(unauthorized) > 0 || len(offline) > 0 {
			return fmt.Errorf("%w：设备 %s 未就绪（%s）", ErrNoDevice, c.serial,
				describeStates(unauthorized, offline))
		}
		return fmt.Errorf("%w：指定的设备 %s 不在线", ErrNoDevice, c.serial)
	}

	switch {
	case len(ready) > 1:
		return fmt.Errorf("检测到多台设备（%s），请指定序列号", strings.Join(ready, ", "))
	case len(ready) == 1:
		c.serial = ready[0]
		return nil
	case len(unauthorized) > 0:
		return fmt.Errorf("%w：设备 %s 未授权，请在手机弹窗点「允许 USB 调试」后重试",
			ErrNoDevice, strings.Join(unauthorized, ", "))
	case len(offline) > 0:
		return fmt.Errorf("%w：设备 %s 处于 offline，请重新插拔 USB 或执行 adb kill-server",
			ErrNoDevice, strings.Join(offline, ", "))
	default:
		return fmt.Errorf("%w：请用 USB 连接手机并开启「开发者选项 → USB 调试」", ErrNoDevice)
	}
}

func describeStates(unauthorized, offline []string) string {
	var parts []string
	if len(unauthorized) > 0 {
		parts = append(parts, "未授权 "+strings.Join(unauthorized, ","))
	}
	if len(offline) > 0 {
		parts = append(parts, "offline "+strings.Join(offline, ","))
	}
	return strings.Join(parts, "；")
}

// restartServer 重启 adb 服务端。
//
// 手机在系统层面完全正常（设备管理器里有 ADB Interface），adb 却列不出设备，
// 这种"假离线"多半是服务端状态陈旧：换过 USB 口、手机重新授权、后台服务被系统清理，
// 或者另一个版本的 adb 抢占过 5037 端口。重启一次几乎总能恢复。
// EnsureServer 确保 adb 服务端已经启动。
//
// 程序启动时 server 通常不在。此时第一条真正的 adb 命令（比如 adb shell）
// 会一边拉起 daemon 一边执行，很容易拿到 "error: closed"。
// 先单独把 server 起起来，后续命令就不会撞上这个窗口期。
func EnsureServer() error {
	p, err := FindAdb()
	if err != nil {
		return err
	}
	// start-server 要先跟已有服务端握手。旧服务端卡死时它同样会被拖住，
	// 所以这里给短超时，超时就走「强杀 + 重起」这条路。
	out, err := runWithTimeout(p, []string{"start-server"}, serverKillTimeout)
	if err == nil {
		return nil
	}
	if killErr := killServerProcess(); killErr != nil {
		return fmt.Errorf("启动 adb 服务端失败: %s（清理卡死的旧服务端也失败: %v）",
			strings.TrimSpace(out), killErr)
	}
	waitServerPortFree()
	out, err = runWithTimeout(p, []string{"start-server"}, adbTimeout)
	if err != nil {
		return fmt.Errorf("启动 adb 服务端失败: %s", strings.TrimSpace(out))
	}
	return nil
}

func (c *Client) restartServer() error {
	return restartServerAt(c.path)
}

// RestartServer 重启 adb 服务端（host 侧操作，不绑定具体设备）。
//
// 界面闲置时也需要它：服务端会卡在「进程在、adb devices 永远为空」的状态，
// 设备管理器里 ADB Interface 明明还在。点「开始共享」时 WaitForDevice 会顺手
// 重启，但用户不点就永远显示「未检测到设备」。
func RestartServer() error {
	p, err := FindAdb()
	if err != nil {
		return err
	}
	return restartServerAt(p)
}

func restartServerAt(path string) error {
	// 先请它自己退出。卡死时这条命令也会超时，属正常情况。
	_, _ = runWithTimeout(path, []string{"kill-server"}, serverKillTimeout)

	// 端口还被占着就说明它没死透（卡死的服务端正是如此：进程在、5037 在监听，
	// 但对任何请求都不回应）。这时只能按端口把那个进程强杀 ——
	// 连 `adb kill-server` 都得跟它通信，对卡死的进程没有意义。
	if serverPortBusy() {
		if err := killServerProcess(); err != nil {
			return fmt.Errorf("adb 服务端卡死且无法结束: %w", err)
		}
		waitServerPortFree()
	}

	out, err := runWithTimeout(path, []string{"start-server"}, adbTimeout)
	if err != nil {
		return fmt.Errorf("重启 adb 服务端失败: %s", strings.TrimSpace(out))
	}
	return nil
}

// pollDevice 在给定时间内反复探测设备，直到就绪或超时。
func (c *Client) pollDevice(d time.Duration) error {
	deadline := time.Now().Add(d)
	for {
		err := c.Select()
		if err == nil || !errors.Is(err, ErrNoDevice) {
			return err
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// WaitForDevice 依次尝试：直接探测 → 重启 adb 服务端再探测 → 轮询等待。
// seconds<=0 表示只做前两步，不长时间等待。
//
// onStep 用于把过程播报给界面（例如"重启 adb 服务端后重试"）。
func (c *Client) WaitForDevice(seconds int, onStep func(string)) error {
	step := func(msg string) {
		if onStep != nil {
			onStep(msg)
		}
	}

	err := c.pollDevice(time.Second)
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrServerStuck) {
		// 服务端卡死：这不是「没插手机」，得先把服务端救活。
		step("adb 服务端无响应，正在重启它...")
		if rerr := c.restartServer(); rerr == nil {
			if err = c.pollDevice(8 * time.Second); err == nil {
				step("重启 adb 服务端后已检测到设备: " + c.serial)
				return nil
			}
		}
		if seconds <= 0 {
			return err
		}
		step(fmt.Sprintf("%v", err))
		step(fmt.Sprintf("等待设备接入（最多 %d 秒，可随时取消）...", seconds))
		return c.waitForDeviceLoop(seconds, step)
	}
	if !errors.Is(err, ErrNoDevice) {
		return err
	}

	step("未检测到设备，重启 adb 服务端后重试...")
	if rerr := c.restartServer(); rerr == nil {
		// 重启服务端后设备重新枚举需要时间，实测约 2 秒，
		// 这里给足 8 秒窗口，否则会误判成"设备不存在"。
		err = c.pollDevice(8 * time.Second)
		if err == nil {
			step("重启 adb 服务端后已检测到设备: " + c.serial)
			return nil
		}
	}

	if seconds <= 0 {
		return err
	}
	step(fmt.Sprintf("%v", err))
	step(fmt.Sprintf("等待设备接入（最多 %d 秒，可随时取消）...", seconds))

	return c.waitForDeviceLoop(seconds, step)
}

// waitForDeviceLoop 在给定时间内反复探测设备。
func (c *Client) waitForDeviceLoop(seconds int, step func(string)) error {
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(time.Second)
		if c.Select() == nil {
			step("设备已接入: " + c.serial)
			return nil
		}
		// 等待期间如果一直没有设备，隔一段时间再重启一次服务端，
		// 覆盖"adb 服务端状态陈旧"这种假离线。
		if time.Since(c.lastRestart) > 15*time.Second {
			step("仍未检测到设备，再次重启 adb 服务端...")
			_ = c.restartServer()
			c.lastRestart = time.Now()
		}
	}
	return c.Select()
}

// Reverse 建立 adb reverse：设备上的 127.0.0.1:port 转发到电脑的同一端口。
func (c *Client) Reverse(port int) error {
	spec := fmt.Sprintf("tcp:%d", port)
	out, err := c.Run("reverse", spec, spec)
	if err != nil {
		return fmt.Errorf("建立 adb reverse 失败（需要 Android 5.0+ 与 adb 3.0+）: %s", strings.TrimSpace(out))
	}
	return nil
}

// ListReverse 返回当前设备上已建立的端口反转列表。
//
// adb reverse 在设备重连或 adb 服务端重启后会自动失效，
// 因此需要在运行期间持续核对，不能只信建立时的返回值。
func (c *Client) ListReverse() []string {
	out, err := c.Run("reverse", "--list")
	if err != nil {
		return nil
	}
	var list []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		list = append(list, line)
	}
	return list
}

// HasReverse 判断某个端口的端口反转是否仍然存在。
func (c *Client) HasReverse(port int) bool {
	spec := fmt.Sprintf("tcp:%d", port)
	for _, line := range c.ListReverse() {
		// 行的格式是 "<transport> <local> <remote>"，例如 "UsbFfs tcp:31418 tcp:31418"。
		if strings.Contains(line, spec) {
			return true
		}
	}
	return false
}

// RemoveReverse 清理端口反转。
func (c *Client) RemoveReverse(port int) {
	_, _ = c.Run("reverse", "--remove", fmt.Sprintf("tcp:%d", port))
}

// SetGlobalProxy 把设备的系统代理指向电脑上的代理端口。
//
// 这是免 root 模式的关键：手机端不需要安装任何东西，
// 只要把系统全局代理指向 adb reverse 过来的端口，遵守系统代理的应用就会走电脑网络。
//
// 三条 settings 命令合并成一次 shell 调用：ADB 通道在部分机型上很脆弱，
// 每条命令都是一次 USB 往返，命令一多就可能把连接压垮。
func isSafeShellToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		safe := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '-' || c == '_' || c == ':' || c == '/'
		if !safe {
			return false
		}
	}
	return true
}

func (c *Client) SetGlobalProxy(host string, port int) error {
	if !isSafeShellToken(host) || port < 1 || port > 65535 {
		return fmt.Errorf("非法的代理参数: %q:%d", host, port)
	}
	value := fmt.Sprintf("%s:%d", host, port)
	cmd := fmt.Sprintf(
		"settings put global http_proxy %s; "+
			"settings put global global_proxy_host %s; "+
			"settings put global global_proxy_port %d",
		value, host, port)
	out, err := c.Shell(cmd)
	if err != nil {
		return fmt.Errorf("设置系统代理失败: %s", strings.TrimSpace(out))
	}
	return nil
}

// ClearGlobalProxy 清除系统代理设置，恢复手机原本的网络行为。
func (c *Client) ClearGlobalProxy() {
	// 四条命令合并成一次 shell 调用，减少 USB 往返次数。
	_, _ = c.Shell(
		"settings put global http_proxy :0; " +
			"settings delete global http_proxy; " +
			"settings delete global global_proxy_host; " +
			"settings delete global global_proxy_port")
}

// GlobalProxyChecked 读取系统代理，并区分两种「空」：
// 确实没有设置（value="" 且 ok=true），以及读取失败（ok=false）。
//
// 这个区分是必须的。程序启动时的残留清理如果读失败也当成「没设置」，
// 就会跳过清理，手机继续指向一个已经不存在的端口 —— 所有遵守系统代理的
// 应用直接断网，而手机本身的蜂窝/WiFi 完全正常，用户只会说「手机上不了网」。
func (c *Client) GlobalProxyChecked() (string, bool) {
	out, err := c.Shell("settings", "get", "global", "http_proxy")
	v := strings.TrimSpace(out)

	switch {
	case v == "null" || v == ":0":
		return "", true
	case v == "":
		return "", false
	case strings.Contains(v, "error") || strings.Contains(v, "daemon") || strings.Contains(v, "not found"):
		// adb 的报错文本（"error: closed" 等），不是代理值。
		return "", false
	}
	if err != nil {
		return "", false
	}
	return v, true
}

// GlobalProxy 读取当前系统代理设置，格式形如 "127.0.0.1:8080"；未设置时返回空串。
func (c *Client) GlobalProxy() string {
	out, err := c.Shell("settings", "get", "global", "http_proxy")
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(out)
	if v == "null" || v == ":0" {
		return ""
	}
	return v
}

// HasPackage 判断设备上是否安装了某个包。
//
// pm list packages 在部分 ROM 上会往 stderr 打提示，判据只看输出里有没有
// 目标包名，不看退出码。
func (c *Client) HasPackage(pkg string) bool {
	out, _ := c.Shell("pm", "list", "packages", pkg)
	if strings.Contains(out, "package:"+pkg) {
		return true
	}
	// 部分机型或刚开机阶段 pm list packages 可能偶发空输出，用 pm path 兜底确认一次。
	out2, _ := c.Shell("pm", "path", pkg)
	return strings.Contains(out2, "package:")
}

// InstallAPK 将本地 APK 覆盖安装到设备。
//
// 使用较长超时，避免 30MB+ 安装包在 USB 2.0 或低速闪存机型上误判超时。
func (c *Client) InstallAPK(localPath string) error {
	args := []string{"install", "-r", "-t", localPath}
	if c.serial != "" {
		args = append([]string{"-s", c.serial}, args...)
	}
	out, err := runWithTimeout(c.path, args, installTimeout)
	if err != nil {
		return fmt.Errorf("安装手机端 App 失败: %s", strings.TrimSpace(out))
	}
	if strings.Contains(out, "Failure") {
		return fmt.Errorf("安装手机端 App 失败: %s", strings.TrimSpace(out))
	}
	return nil
}

// LaunchTetherApp 拉起手机端隧道应用并自动开始连接。
//
// dns 必须是手机能访问到的上游 DNS（例如电脑探测到的 223.5.5.5），
// 不能填 tun 自己的地址：那样所有查询都发给 tun 自身、无人应答，
// 表现为应用全部"没有网络"，而链路看起来是连上的。
// keyHex 为可选的 64 字符十六进制 256-bit 会话密钥，用于启用 RVTS (AES-256-GCM) 加密认证。
func (c *Client) LaunchTetherApp(pkg string, port int, dns string, keyHex string) (string, error) {
	cmd := fmt.Sprintf(
		"am start -n %s/.MainActivity --ei tunnel_port %d --es tunnel_dns %s --ez autostart true",
		pkg, port, dns)
	if keyHex != "" {
		cmd += fmt.Sprintf(" --es tunnel_key %s", keyHex)
	}
	out, err := c.Shell(cmd)
	return out, err
}

// APKRunning 判断手机端应用的进程是否存活。
func (c *Client) APKRunning(pkg string) bool {
	out, _ := c.Shell("pidof", pkg)
	return strings.TrimSpace(out) != ""
}

// ForceStopPackage 强制停止应用，连带关闭它建立的 VpnService 与 tun。
func (c *Client) ForceStopPackage(pkg string) {
	_, _ = c.Shell("am", "force-stop", pkg)
}

// ForceStopPackageChecked 强制停止应用，并等到进程真的消失再返回。
//
// 停止共享时必须用这个版本：force-stop 是异步的，命令返回的一瞬间进程
// 往往还在收尾，如果这时整个程序直接退出，手机上的 VpnService 可能继续
// 挂着 —— 用户看到的就是"电脑端关了，手机 VPN 还连着、但完全没网"。
func (c *Client) ForceStopPackageChecked(pkg string) error {
	if out, err := c.Shell("am", "force-stop", pkg); err != nil {
		return fmt.Errorf("force-stop 执行失败: %v %s", err, strings.TrimSpace(out))
	}
	for i := 0; i < 10; i++ {
		if !c.APKRunning(pkg) {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("应用进程仍在运行")
}

// APKTunnelUp 判断手机端 App 是否真的建立了 tun，而不是仅仅开着界面。
//
// 只看进程存活是不够的：用户可能只是把 App 打开了，没点「启动隧道」，
// 这时它一个包都不接管，杀掉它反而像"应用自己闪退"。真正会和代理模式
// 冲突的只有 tun 建立之后。
func (c *Client) APKTunnelUp(pkg string) bool {
	if !c.APKRunning(pkg) {
		return false
	}

	// 首选直接读接口表。注意必须用 `ip -o link`：Android 17 上
	// `ip link show` 会被 SELinux 拒掉（request send failed: Permission denied），
	// 带 -o 不带 show 反而正常返回。
	if out, _ := c.Shell("ip", "-o", "link"); strings.Contains(out, "mtu ") {
		return hasTunInterface(out)
	}

	// 退化路径：接口表读不到时看路由决策的出口是不是 tun。
	out, _ := c.Shell("ip", "route", "get", "1.1.1.1")
	return strings.Contains(out, "dev tun")
}

// hasTunInterface 从 `ip -o link` 的输出里找 tun 接口。
//
// 每行形如 "7: tun0: <POINTOPOINT,MULTICAST,NOARP,UP,LOWER_UP> mtu 1500 ..."。
// 只认 tun + 数字，避免把 tunl0 之类的其它接口算进来。
func hasTunInterface(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		idx := strings.Index(line, ": tun")
		if idx < 0 {
			continue
		}
		rest := line[idx+len(": tun"):]
		if rest != "" && rest[0] >= '0' && rest[0] <= '9' {
			return true
		}
	}
	return false
}

// HasDefaultNetwork 判断手机当前是否有可用的默认网络（移动数据或 WiFi）。
//
// 这一条很关键：Android 应用联网前会先查活动网络，没有就直接判失败、
// 弹出"没有网络"，根本不会把请求交给系统代理。所以手机把移动数据和 WiFi
// 都关掉时，代理模式必然失效——界面上看起来"共享已连接"，应用却全部报离线。
func (c *Client) HasDefaultNetwork() bool {
	// 用 ip route get 而不是 ip route show default：
	// Android 把默认路由放在每个网络自己的路由表里（如 table 1017），
	// 主表里查不到 default，用 show default 会误判成「没有网络」。
	// ip route get 会真实走一遍路由决策，输出形如
	//   1.1.1.1 via 10.121.67.253 dev rmnet_data1 table 1017 src ...
	// 没有可用网络时输出 RTNETLINK answers: Network is unreachable。
	out, _ := c.Shell("ip route get 1.1.1.1")
	if strings.Contains(out, "unreachable") {
		return false
	}
	return strings.Contains(out, "dev ")
}

// HasPhysicalNetwork 判断手机是否有物理网络（移动数据 / WiFi）在提供服务。
//
// 不能用 HasDefaultNetwork 代替：全隧道下 tun 自己也带默认路由，
// ip route get 在飞行模式下照样返回 tun 设备，判断会假阳性。
// 这里读 ConnectivityService 的"活动默认网络"，它只统计物理网络，VPN 不算。
//
// 这条判断在 root 模式下决定成败：Android 10 起 netd 的 ndc resolver 已被
// 移除，root 路径没有任何合法手段给系统下发 DNS，手机的域名解析完全依赖
// 物理网络提供的 DNS 服务器地址。没有物理网络 = 所有域名解析失败。
func (c *Client) HasPhysicalNetwork() bool {
	// 不用 `grep -m1`：部分老旧/精简 ROM 的 toolbox/toybox 不支持 `-m1`，
	// 直接在 Go 侧解析更通用。
	out, err := c.Shell("dumpsys", "connectivity")
	if err != nil {
		// 查不到就别拦：宁可让隧道起来再由使用侧暴露问题，
		// 也不要因为一条 dumpsys 解析失败把功能整体挡住。
		return true
	}
	return parsePhysicalNetwork(out)
}

// parsePhysicalNetwork 从 `dumpsys connectivity` 输出中判断是否存在物理网络。
//
// 兼容策略：
//  1. Android 11+：存在 "Active default network: none" 时明确返回 false；
//     存在 "Active default network: <netId>" 时返回 true。
//  2. Android 8~10 / 定制 ROM：若没有 "Active default network" 字段，
//     则检查 NetworkAgentInfo 中是否有非 VPN 的 CONNECTED 物理网络
//     （WIFI / MOBILE / CELLULAR / ETHERNET）。
//  3. 输出为空或无法识别格式时返回 true（宽容放行，不误杀可用设备）。
func parsePhysicalNetwork(out string) bool {
	if strings.TrimSpace(out) == "" {
		return true
	}

	sawNetworkAgent := false
	hasConnectedPhysical := false

	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "Active default network:") {
			val := strings.TrimSpace(strings.TrimPrefix(line, "Active default network:"))
			return val != "" && !strings.EqualFold(val, "none") && !strings.EqualFold(val, "null")
		}
		if strings.Contains(line, "NetworkAgentInfo") {
			sawNetworkAgent = true
			if strings.Contains(line, "CONNECTED/CONNECTED") || strings.Contains(line, "state: CONNECTED") {
				// 排除纯 VPN 网络（ni{[type: VPN...]} 或 type: VPN）
				upper := strings.ToUpper(line)
				if !strings.Contains(upper, "TYPE: VPN") && !strings.Contains(upper, "NI{VPN") {
					hasConnectedPhysical = true
				}
			}
		}
	}

	if sawNetworkAgent {
		return hasConnectedPhysical
	}
	return true
}

// CanReachHostPort 检查设备的回环地址上某个端口是否可连。
//
// 用于确认 adb reverse 真的建立了 —— 命令返回成功不代表链路可用，
// 设备重连后反转会自动失效，此时必须重建而不是让手机指向死端口。
func (c *Client) CanReachHostPort(port int) bool {
	// 优先 toybox nc，部分旧机型或精简 ROM 只有 nc / busybox nc。
	cmd := fmt.Sprintf(
		"(toybox nc -w 2 127.0.0.1 %d </dev/null 2>/dev/null || "+
			"nc -w 2 127.0.0.1 %d </dev/null 2>/dev/null || "+
			"busybox nc -w 2 127.0.0.1 %d </dev/null 2>/dev/null); echo $?",
		port, port, port)
	out, err := c.Shell(cmd)
	if err != nil {
		return false
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	return last == "0"
}

// Prop 读取设备系统属性。
func (c *Client) Prop(name string) string {
	out, err := c.Shell("getprop", name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// Props 一次性读取多个系统属性，避免多次 adb 往返。
//
// 一条 shell 命令里用分号串起来，输出按顺序用换行分隔。
// 结果会缓存：机型、系统版本、ABI 这些几乎不变，
// 而每次查询都要起一次 adb 进程，USB 通道不稳定时代价很高。
func (c *Client) Props(names ...string) (map[string]string, error) {
	c.propMu.Lock()
	defer c.propMu.Unlock()

	if c.propCache == nil {
		c.propCache = map[string]string{}
	}
	cache := c.propCache

	// 全部命中缓存就直接返回。
	allCached := true
	for _, name := range names {
		if _, ok := cache[name]; !ok {
			allCached = false
			break
		}
	}
	if allCached && time.Since(c.propChecked) < propCacheTTL {
		out := make(map[string]string, len(names))
		for _, name := range names {
			out[name] = cache[name]
		}
		return out, nil
	}

	if len(names) == 0 {
		return cache, nil
	}

	// 只执行一次不带任何参数的 `getprop`，拿全部属性再本地挑。
	//
	// 不能拼成 `getprop a;getprop b`：这条命令经 adb 传到设备后，
	// 空格和分号会被拆成换行，设备端实际执行的是
	//     getprop
	//     ro.product.model
	//     ...
	// 于是 sh 试图把属性名当命令执行，报 127 且一个值都拿不到。
	// 单条无参数命令没有这个风险，而且一次调用就够。
	res, err := c.Shell("getprop")

	// 判断标准是「有没有拿到输出」，而不是退出码。
	// adb shell 在输出上千行属性后经常返回 255（连接被关闭），
	// 但数据其实是完整的；因为非零码就把内容丢掉，属性就永远是空值。
	if strings.TrimSpace(res) == "" {
		if err != nil {
			return cache, fmt.Errorf("adb shell 失败: %v", err)
		}
		return cache, fmt.Errorf("adb shell 没有输出")
	}

	// getprop 的输出格式是 "[key]: [value]"，中间可能夹杂 adb 的提示行
	// （"* daemon not running..."），按前缀匹配可以自然跳过。
	wanted := make(map[string]bool, len(names))
	for _, n := range names {
		wanted[n] = true
	}
	for _, raw := range strings.Split(res, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "[") {
			continue
		}
		sep := strings.Index(line, "]: [")
		if sep < 0 {
			continue
		}
		key := line[1:sep]
		if !wanted[key] {
			continue
		}
		val := line[sep+4:]
		val = strings.TrimSuffix(val, "]")
		cache[key] = strings.TrimSpace(val)
	}
	c.propChecked = time.Now()

	out := make(map[string]string, len(names))
	found := 0
	for _, name := range names {
		if v, ok := cache[name]; ok {
			out[name] = v
			found++
		}
	}
	if found == 0 {
		return out, fmt.Errorf("getprop 输出里没有找到任何目标属性（共 %d 行）", len(strings.Split(res, "\n")))
	}
	return out, nil
}

// propCacheTTL 是属性缓存的有效时长。
const propCacheTTL = 5 * time.Minute

// HasRoot 判断设备是否有 root。支持 adb root 直接 uid=0、Magisk/KernelSU/APatch
// 的 `su -c`、以及旧版 SuperSU/ROM 的 `su 0 sh -c` / `su root sh -c`。
//
// 结果与可用的 root 调用方式都会缓存一段时间，避免周期性刷新时反复起 adb shell。
func (c *Client) HasRoot() bool {
	c.rootMu.Lock()
	if time.Since(c.rootChecked) < rootCacheTTL && c.rootKnown {
		rooted := c.rooted
		c.rootMu.Unlock()
		return rooted
	}
	c.rootMu.Unlock()

	method := c.probeRootMethod()
	rooted := method != rootMethodNone

	c.rootMu.Lock()
	c.rooted = rooted
	c.rootMethod = method
	c.rootKnown = true
	c.rootChecked = time.Now()
	c.rootMu.Unlock()
	return rooted
}

// ClearRootCache 清空 root 探测缓存。
//
// 供用户刚在 Magisk/KernelSU 弹窗里给 shell 授予 root 权限后立刻重测。
func (c *Client) ClearRootCache() {
	c.rootMu.Lock()
	c.rootKnown = false
	c.rootMethod = rootMethodUnknown
	c.rootChecked = time.Time{}
	c.rootMu.Unlock()
}

// currentRootMethod 返回当前缓存的 root 调用方式；未知时现场探测一次。
func (c *Client) currentRootMethod() rootMethod {
	c.rootMu.Lock()
	m := c.rootMethod
	known := c.rootKnown && time.Since(c.rootChecked) < rootCacheTTL
	c.rootMu.Unlock()
	if known && m != rootMethodUnknown {
		return m
	}
	c.HasRoot()
	c.rootMu.Lock()
	m = c.rootMethod
	c.rootMu.Unlock()
	return m
}

// probeRootMethod 依次探测多种 root 获取方式，返回第一种拿到 uid=0 的策略。
func (c *Client) probeRootMethod() rootMethod {
	probes := []struct {
		method rootMethod
		args   []string
	}{
		// 1. adb root / eng ROM / LineageOS root debugging：shell 本身已是 uid=0。
		{rootMethodDirect, []string{"id"}},
		// 2. Magisk / KernelSU / APatch / 常见 su。
		{rootMethodSuDashC, []string{"su", "-c", "id"}},
		// 3. 部分旧版 SuperSU / 模拟器 / 定制 ROM。
		{rootMethodSuZeroSh, []string{"su", "0", "sh", "-c", "id"}},
		// 4. 少数只认用户名的 su 实现。
		{rootMethodSuRootSh, []string{"su", "root", "sh", "-c", "id"}},
	}
	for _, p := range probes {
		out, err := c.Shell(p.args...)
		if err == nil && strings.Contains(out, "uid=0") {
			return p.method
		}
	}
	return rootMethodNone
}

// buildRootShellArgs 根据探测到的 root 策略构造 adb shell 参数。
func buildRootShellArgs(method rootMethod, command string) []string {
	switch method {
	case rootMethodDirect:
		return []string{"sh", "-c", command}
	case rootMethodSuZeroSh:
		return []string{"su", "0", "sh", "-c", command}
	case rootMethodSuRootSh:
		return []string{"su", "root", "sh", "-c", command}
	default:
		// 默认回落 su -c（兼容直接调用 RunRoot 的场景）。
		return []string{"su", "-c", command}
	}
}

// DeviceSnapshot 是一台设备的完整状态快照。
//
// 把机型、系统版本、ABI、root 状态一次性取齐，
// 避免为了界面上的几个字段反复起 adb 进程。
type DeviceSnapshot struct {
	Device
	Android string `json:"android"`
	ABI     string `json:"abi"`
	Rooted  bool   `json:"rooted"`
	// Err 记录读取详细信息时的错误，便于上层打日志定位。
	Err string `json:"err,omitempty"`
}

// Snapshot 读取设备状态并补齐详细信息。
//
// 这是获取设备信息的推荐入口：一次调用完成枚举与属性查询，
// adb 命令数最少。属性与 root 检测都有缓存，重复调用代价很低。
// Snapshot 读取设备的详细信息。
//
// 这里故意不再枚举设备：调用方（RefreshDevices）刚拿到过设备列表，
// 再查一次 `adb devices -l` 既慢，又会在设备瞬时抖动时误判成 offline
// 直接返回，导致 Android 版本 / ABI 永远是空值。
func (c *Client) Snapshot() DeviceSnapshot {
	snap := DeviceSnapshot{
		Device: Device{Serial: c.serial, State: "device"},
	}

	// 属性一次取齐。
	props, perr := c.Props(
		"ro.product.model",
		"ro.build.version.release",
		"ro.product.cpu.abi",
	)
	if perr != nil {
		snap.Err = perr.Error()
	}
	if v := props["ro.product.model"]; v != "" {
		snap.Model = v
	}
	snap.Android = props["ro.build.version.release"]
	snap.ABI = props["ro.product.cpu.abi"]
	snap.Rooted = c.HasRoot()
	return snap
}

// Push 把本地文件推送到设备路径。
func (c *Client) Push(local, remote string) error {
	out, err := c.Run("push", local, remote)
	if err != nil {
		return fmt.Errorf("推送到设备失败: %s", strings.TrimSpace(out))
	}
	return nil
}

// Chmod 修改设备上文件的权限。
func (c *Client) Chmod(remote string, mode string) error {
	out, err := c.Shell("chmod", mode, remote)
	if err != nil {
		return fmt.Errorf("修改权限失败: %s", strings.TrimSpace(out))
	}
	return nil
}

// RunRoot 以 root 身份在设备上执行命令，自动适配探测到的 su 方式。
func (c *Client) RunRoot(command string) (string, error) {
	method := c.currentRootMethod()
	if method == rootMethodNone {
		return "", errors.New("设备未获取 root 权限")
	}
	out, err := c.Shell(buildRootShellArgs(method, command)...)
	if err != nil {
		return out, fmt.Errorf("root 命令执行失败: %s", strings.TrimSpace(out))
	}
	return out, nil
}

// StartRootBackground 以 root 身份在设备后台启动常驻命令，脱离当前 adb shell。
//
// 显式关闭 stdin 并把 stdout/stderr 重定向到 logFile，避免 adb shell 阻塞等待子进程退出。
func (c *Client) StartRootBackground(command, logFile string) (string, error) {
	bg := fmt.Sprintf("nohup %s </dev/null >%s 2>&1 &", command, logFile)
	return c.RunRoot(bg)
}

// RootProcessRunning 判断设备上指定名称的进程是否在运行。
func (c *Client) RootProcessRunning(name string) bool {
	if !isSafeShellToken(name) {
		return false
	}
	if out, _ := c.Shell("pidof", name); strings.TrimSpace(out) != "" {
		return true
	}
	// 部分设备 pidof 不显示 root 进程或不可用，用 root 侧 pidof/pgrep 兜底。
	if out, err := c.RunRoot(fmt.Sprintf("pidof %s 2>/dev/null || pgrep -f %s 2>/dev/null", name, name)); err == nil {
		return strings.TrimSpace(out) != ""
	}
	return false
}

// KillRoot 按名字优雅终止设备上以 root 运行的进程（先 SIGTERM 留出清理路由的时间，再兜底 SIGKILL）。
func (c *Client) KillRoot(pattern string) {
	if !isSafeShellToken(pattern) {
		return
	}
	// 依次尝试 pkill、killall、pidof+kill，兼容缺少 pkill 的精简 Android ROM。
	termCmd := fmt.Sprintf(
		"pkill -TERM -f %s 2>/dev/null || killall -TERM %s 2>/dev/null || "+
			"for p in $(pidof %s 2>/dev/null); do kill -TERM $p 2>/dev/null; done; true",
		pattern, pattern, pattern)
	_, _ = c.RunRoot(termCmd)
}

// CleanupRootRoutes 强制清理 root 模式可能残留的策略路由与 tun 网卡。
//
// 即使 rvtdev 曾被 SIGKILL 强杀或崩溃，也能把手机路由表彻底恢复原状，
// 同时兼容新版（priority 500 / table 246）和旧版（priority 100 / table 100）规则。
func (c *Client) CleanupRootRoutes(tunName string) {
	if !isSafeShellToken(tunName) {
		return
	}
	cmd := fmt.Sprintf(
		"IP=/system/bin/ip; [ -x \"$IP\" ] || IP=ip; "+
			"for pref_tbl in '500 246' '100 100'; do "+
			"  set -- $pref_tbl; "+
			"  while $IP rule del priority $1 lookup $2 2>/dev/null; do :; done; "+
			"  while $IP -6 rule del priority $1 lookup $2 2>/dev/null; do :; done; "+
			"  $IP route flush table $2 2>/dev/null; "+
			"  $IP -6 route flush table $2 2>/dev/null; "+
			"done; "+
			"while $IP rule del priority 490 to 10.66.1.0/24 lookup main 2>/dev/null; do :; done; "+
			"$IP link del rvteth0 2>/dev/null; "+
			"$IP link del %s 2>/dev/null; true",
		tunName)
	_, _ = c.RunRoot(cmd)
}
