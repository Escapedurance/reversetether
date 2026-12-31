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

// runLocks 按设备序列号分片串行化 adb 命令：
// 单台设备内部保持并发度 1（避免小米等机型 ADB 通道被并发命令压垮），
// 多台设备同时共享时各自独立执行，互不阻塞。
var (
	runLocksMu sync.Mutex
	runLocks   = map[string]*sync.Mutex{}
)

func lockForArgs(args []string) *sync.Mutex {
	key := "__host__"
	if len(args) >= 2 && args[0] == "-s" && args[1] != "" {
		key = args[1]
	}
	runLocksMu.Lock()
	mu, ok := runLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		runLocks[key] = mu
	}
	runLocksMu.Unlock()
	return mu
}

// runWithTimeout 执行一条命令并在超时后强制结束。
//
// 所有 adb 调用都走这里，因此窗口隐藏和按设备串行化只需要在这一处处理。
func runWithTimeout(path string, args []string, timeout time.Duration) (string, error) {
	mu := lockForArgs(args)
	mu.Lock()
	defer mu.Unlock()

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
