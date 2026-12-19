// Command rvt 是反向网络共享桌面应用。
//
// 它在电脑上运行，负责：
//   - 检测并等待 Android 设备接入
//   - 按所选模式建立全隧道共享通道（App 模式 / Root 加密模式）
//   - 通过内嵌的 WebView2 窗口展示操作界面
//
// App 模式无需 Root（通过手机端 VpnService 接管全部流量）；
// Root 模式免装 App，经一次性 256-bit 密钥启用 AES-256-GCM 双向认证加密。
//
// Windows 上以 GUI 子系统编译（-H=windowsgui），双击运行不会弹出控制台窗口，
// 因此所有错误都通过系统消息框告知用户。
//
// 手动启动时照常打开界面窗口；只有开机自启（-autostart）或显式 -hidden
// 才收进托盘，因为那两种场景弹窗只会碍事。
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Escapedurance/reversetether/internal/adb"
	"github.com/Escapedurance/reversetether/internal/api"
	"github.com/Escapedurance/reversetether/internal/app"
	"github.com/Escapedurance/reversetether/internal/assets"
	"github.com/Escapedurance/reversetether/internal/autostart"
	"github.com/Escapedurance/reversetether/internal/hotspot"
	"github.com/Escapedurance/reversetether/internal/ui"
	"github.com/Escapedurance/reversetether/internal/webapi"
)

const (
	appTitle = "反向网络共享"

	// instanceName 是单实例互斥体的名字。带 Local\ 前缀，只在本登录会话内唯一，
	// 不需要 SeCreateGlobalPrivilege，普通用户即可创建。
	instanceName = `Local\RvtReverseTethering`

	// exitCodeCrash 是「自身检测到异常」的退出码，守护进程据此决定是否重启。
	exitCodeCrash = 3
)

func main() {
	// 第一件事：如果这个进程被系统配了一个可见的控制台窗口，先把它藏掉。
	//
	// 正式产物是 GUI 子系统，双击不会开控制台；但只要有人用裸 `go build`
	// 手工编译（漏了 -H=windowsgui），双击就会留下一个黑窗口。
	// 链接参数在运行期补不回来，窗口却能补藏，用户不该为构建方式买单。
	hidOwnConsole := ui.HideVisibleConsole()

	var (
		addr    = flag.String("addr", "127.0.0.1:8787", "界面服务监听地址")
		noWin   = flag.Bool("no-window", false, "只启动服务，不打开窗口")
		hidden  = flag.Bool("hidden", false, "启动时不显示窗口，只留托盘图标")
		port    = flag.Int("port", app.DefaultTunnelPort, "隧道端口")
		dns     = flag.String("dns", "", "上游 DNS，留空自动探测")
		waitSec = flag.Int("wait", app.DefaultWaitSec, "等待设备接入的秒数")
		guard   = flag.Bool("guard", false, "守护模式：拉起主进程，异常退出时自动重启")
		single  = flag.Bool("no-guard", false, "单进程模式：不启动守护，进程退出即结束")
		dev     = flag.Bool("dev", false, "开发热更新模式：桌面窗口内自动热重载前后端")
		uiPort  = flag.Int("ui-port", 5173, "开发热更新模式下的界面服务端口")
		showVer = flag.Bool("version", false, "输出版本号后退出")

		autoStarted     = flag.Bool("autostart", false, "内部使用：由开机启动项拉起")
		elevated        = flag.Bool("elevated", false, "内部使用：由提权重启拉起，等待旧实例退出")
		enableAutostart = flag.Bool("enable-autostart", false, "写入开机自启项后退出")
		dropAutostart   = flag.Bool("disable-autostart", false, "删除开机自启项后退出")
	)
	flag.Parse()

	if *showVer {
		fmt.Printf("rvt %s\n", app.Version)
		return
	}

	if *guard {
		runGuard(*elevated)
		return
	}
	if *dev {
		runDev(*addr, *uiPort)
		return
	}

	// 顶层 panic 兜底。Go 的 net/http 自己会 recover 单个请求，
	// 但 WebView2 初始化、adb 解析等路径上的 panic 会直接掀掉整个进程。
	defer crashGuard()

	// 默认交给守护进程托管：崩溃（含 panic 之外的 native 崩溃）后自动拉起。
	//
	// 必须在分配控制台之前判断。启动器一旦先 AllocConsole，守护进程和主进程都会
	// 继承那个控制台，于是主进程误以为「本来就有终端」，跳过日志重定向，
	// rvt.log 就再也不会更新了。
	//
	// 一次性命令（写/删自启项）不托管：它们跑完就退出，套一层守护只会让调用方
	// 拿不到输出，也拿不到有意义的退出码。
	oneShot := *enableAutostart || *dropAutostart
	if shouldGuard(*noWin, *single || oneShot) {
		if spawnGuard() {
			return
		}
		// 起不来守护就自己跑，功能不受影响，只是失去自动重启。
	}

	// GUI 子系统下没有控制台。先给本进程分配一个隐藏的真实控制台，
	// 让子进程（adb）继承它与手动在终端执行时一致的控制台环境——
	// 没有控制台时 adb server 会让 USB 通道在十几秒后失效。
	hadConsole := ui.IsConsoleAttached() && !hidOwnConsole
	ui.EnsureHiddenConsole()

	// 标准输出仍然落盘：GUI 启动时原本的 stdout 不可用。
	if !hadConsole {
		if err := ui.RedirectOutput(); err != nil {
			ui.Alertf(appTitle, "无法创建日志文件: %v", err)
		}
	}
	fmt.Fprintf(os.Stderr, "反向网络共享 %s 已启动\n", app.Version)
	if *autoStarted {
		fmt.Fprintln(os.Stderr, "本次由开机启动项拉起")
	}

	// 一次性的自启项开关（给脚本和排障用，界面上的开关走 /api/autostart）。
	if *enableAutostart || *dropAutostart {
		var err error
		if *enableAutostart {
			err = autostart.Enable()
		} else {
			err = autostart.Disable()
		}
		if err != nil {
			// 这条路径是给脚本和排障用的，不能弹模态框——没人点确定，调用方会一直挂着。
			// 全部落盘（rvt.log / stderr），退出码非 0，脚本据此判断成败。
			fmt.Fprintf(os.Stderr, "设置开机自启失败: %v\n", err)
			os.Exit(1) //nolint:gocritic // 一次性命令失败直接退出，无需 panic 兜底
		}
		ok, cmd := autostart.Enabled()
		fmt.Fprintf(os.Stderr, "开机自启：%v  %s\n", ok, cmd)
		return
	}

	mgr := app.New()
	mgr.SetConfig(api.Config{
		Mode:    api.ModeAPK,
		Port:    *port,
		DNS:     *dns,
		WaitSec: *waitSec,
	})

	// 无论从哪条路径退出（关窗口、信号、main 返回），都要停掉共享。
	// 漏掉这一步的后果很严重：手机会残留一个指向已消失端口的系统代理，
	// 所有应用立刻断网，而且重启手机也不会好。
	defer func() { _ = mgr.Stop() }()

	// 热点及相关网络策略（防火墙、DNS、有线 ICS、代理桥接）均是系统级状态，
	// 退出时统一清理；只关闭由本程序开启的热点，用户自己在系统设置里开的热点不动。
	hotspot.UpstreamDetector = app.DetectUpstream
	var hotspotOwned atomic.Bool
	stopOwnedHotspot := func() {
		hotspot.Shutdown(hotspotOwned.Swap(false))
	}
	defer stopOwnedHotspot()

	// 单实例控制分两层：
	//
	//  1. 命名互斥体——进程一起来就加锁，覆盖「老实例还在启动、端口尚未监听」的
	//     窗口期。旧实现只探测端口，恰好在这个窗口期漏判，第二个实例于是走
	//     listenFallback 换到 8788 照常启动，形成两个窗口、两条隧道；
	//     用户关掉其中一个，另一个还在跑，手机自然断不掉。
	//  2. 端口探测——兜住「正在运行的其实是没带互斥体的旧版 exe」。
	already, releaseInstance := acquireSingleInstanceWithWait(instanceName, *elevated)
	if already {
		handoff(*noWin, *addr)
		return
	}
	defer releaseInstance()

	if webapi.IsRunningInstance(*addr) {
		handoff(*noWin, *addr)
		return
	}

	go func() {
		// 启动时兜底清理上次异常退出留下的系统代理残留。
		//
		// 位置很关键：必须在单实例判定之后。这个函数会改写手机上的系统代理，
		// 若第二个实例在交接退出前就把它跑起来，就会打断正在工作的那个实例的共享
		// ——用户看到的现象是「多点了一下图标，手机网就没了」。
		//
		// 异步执行，不拖慢窗口出现。
		if cur, err := mgr.CleanupStaleProxy(); err != nil {
			fmt.Fprintf(os.Stderr, "清理残留系统代理失败（%s）: %v\n", cur, err)
		}
	}()

	srv := webapi.New(mgr, assets.FS())
	sessionToken := os.Getenv("RVT_API_TOKEN")
	if sessionToken == "" {
		var err error
		sessionToken, err = webapi.GenerateToken()
		if err != nil {
			ui.Fatalf(appTitle, "生成界面会话令牌失败: %v", err)
		}
	}
	srv.SetAuthToken(sessionToken)
	// 开机自启的读写都落在 HKCU 的 Run 项里，不需要管理员权限。
	srv.SetAutoStart(
		func() (bool, string, bool) {
			ok, cmd := autostart.Enabled()
			return ok, cmd, ok && !autostart.PointsToSelf()
		},
		func(on bool) error {
			if on {
				return autostart.Enable()
			}
			return autostart.Disable()
		},
	)
	srv.SetHotspot(webapi.HotspotOps{
		Query:      hotspot.Query,
		SaveConfig: hotspot.SaveConfig,
		Start: func(c hotspot.Config) (hotspot.Status, error) {
			st, err := hotspot.Start(c)
			if err == nil && st.Running {
				hotspotOwned.Store(true)
			}
			return st, err
		},
		Stop: func() (hotspot.Status, error) {
			hotspotOwned.Store(false)
			return hotspot.Stop()
		},
		SetClientBlocked:  hotspot.SetClientBlocked,
		StartWired:        hotspot.StartWired,
		StopWired:         hotspot.StopWired,
		ConfigureProxy:    hotspot.ConfigureProxyBridge,
		ConfigureDNS:      hotspot.ConfigureDNSProtection,
		ConfigureSecurity: hotspot.ConfigureSecurity,
		Elevate: func() error {
			if hotspot.IsAdmin() {
				return nil
			}
			if err := hotspot.ElevateSelf(); err != nil {
				return err
			}
			// 新提权实例已通过 UAC 启动，延迟片刻返回响应后退出当前普通进程，让提权实例无缝接管。
			go func() {
				time.Sleep(180 * time.Millisecond)
				_ = mgr.Stop()
				hotspot.Shutdown(false)
				srv.Close()
				releaseInstance()
				os.Exit(0)
			}()
			return nil
		},
	})
	actual, err := srv.Listen(*addr)
	if err != nil {
		// 占着端口的不是本程序（否则上面就拦住了），换相邻端口继续启动，
		// 不要因为一个端口冲突就把整个应用打死。
		actual, err = listenFallback(srv, *addr)
		if err != nil {
			ui.Fatalf(appTitle, "启动界面服务失败: %v", err)
		}
		fmt.Fprintf(os.Stderr, "端口 %s 已被占用，改用 %s\n", *addr, actual)
	}
	defer srv.Close()
	if _, portStr, err := net.SplitHostPort(actual); err == nil {
		if port, err := strconv.Atoi(portStr); err == nil {
			mgr.SetControlPort(port)
		}
	}

	url := "http://" + actual + "/?token=" + sessionToken
	if assets.FS() == nil {
		ui.Alert(appTitle, "前端资源未构建，界面将无法显示。\n请执行 ./build.sh ui 后重新构建。")
	}

	// Ctrl-C 时干净退出。
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		_ = mgr.Stop()
		stopOwnedHotspot()
		srv.Close()
		os.Exit(0)
	}()

	// 定期刷新设备列表，让界面上的 root 状态与设备信息保持新鲜。
	// 频率刻意压低：每次刷新都要起 adb 进程，
	// 部分机型/线材的 ADB 通道本身脆弱，调用太密集反而会掉线。
	pollCtx, cancelPoll := context.WithCancel(context.Background())
	defer cancelPoll()
	go func() {
		// 先把 adb 服务端单独起起来。否则第一条真正的命令会一边拉起
		// daemon 一边执行，很容易拿到 "error: closed"；而且 daemon 启动时
		// 会往输出里插提示行，污染按行解析的属性读取。
		if err := adb.EnsureServer(); err != nil {
			fmt.Fprintf(os.Stderr, "adb 服务端启动失败: %v\n", err)
		}

		// 再立刻刷一次设备列表：否则窗口打开后的头 8 秒是空的，
		// 用户会以为「手机明明插着却识别不到」。
		hadDevice := len(mgr.RefreshDevices()) > 0

		ticker := time.NewTicker(8 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-pollCtx.Done():
				return
			case <-ticker.C:
			}
			before := len(mgr.Devices())
			// PollDevices 会在「连续多轮一台设备都没有」时重启 adb 服务端，
			// 覆盖「服务端卡住、永远列不出设备」这种假离线。
			list := mgr.PollDevices()

			// 设备是插上之后才被发现的（程序启动时没连）。
			// 这时候要补一次残留代理清理，否则上次异常退出留下的
			// 127.0.0.1:31418 会一直生效，手机应用全部连不上网。
			if !hadDevice && before == 0 && len(list) > 0 && !mgr.Running() {
				hadDevice = true
				if cur, err := mgr.CleanupStaleProxy(); err != nil {
					fmt.Fprintf(os.Stderr, "清理残留系统代理失败（%s）: %v\n", cur, err)
				}
			}
		}
	}()

	if *noWin {
		select {}
	}

	if err := ui.Open(ui.Options{
		URL:         url,
		Title:       appTitle,
		Width:       1120,
		Height:      780,
		StartHidden: *hidden || *autoStarted,
	}); err != nil {
		// 窗口打不开时退回到浏览器。
		ui.Alertf(appTitle, "打开界面窗口失败: %v\n\n已改为用浏览器打开。", err)
		_ = ui.OpenInBrowser(url)
		select {}
	}
}

// handoff 在「已经有实例在运行」时把控制权交还给老实例。
//
// 老实例刚启动时窗口可能还没创建出来（WebView2 初始化要一两秒），
// 所以这里重试等待，让「连点两下图标」这种最常见的误操作得到正确结果：
// 老窗口被叫到前面，而不是弹一个「程序已经在运行」的错误框。
func handoff(noWin bool, addr string) {
	if noWin {
		// 无界面场景（脚本、自动化）静默退出，否则会卡在一个没人点的对话框上。
		fmt.Fprintln(os.Stderr, "已有实例在运行，本次启动退出")
		return
	}

	for i := 0; i < 15; i++ {
		if ui.ActivateWindow(appTitle) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}

	url := "http://" + addr
	ui.Alertf(appTitle,
		"程序已经在运行，但没有找到它的窗口。\n\n界面地址：%s\n\n"+
			"如果窗口确实不见了，请在任务管理器里结束所有 rvt.exe 后重新启动。", url)
	_ = ui.OpenInBrowser(url)
}

// shouldGuard 判断这次启动要不要交给守护进程。
//
// 几种不托管的场景：
//   - 本来就是守护进程（-guard）；
//   - -no-window 的脚本 / 自动化场景，多一层进程只会让调用方困惑；
//   - 用户显式要求单进程（-no-guard），方便在调试器里直接跑；
//   - 已经是守护进程拉起来的子进程（RVT_GUARDED 由父进程设置），否则会无限套娃。
func shouldGuard(noWin, single bool) bool {
	if noWin || single {
		return false
	}
	return os.Getenv("RVT_GUARDED") == ""
}

// spawnGuard 启动守护进程；确认它真的活下来之后，本进程才退出。
//
// 「启动完就走」是不够的：守护进程可能因为重复实例、被杀软拦截等原因立刻退出，
// 那时用户双击图标什么都不会发生。所以这里等一小段时间——守护还在跑才收工，
// 已经退出了就由本进程自己继续启动（功能不受影响，只是没有自动重启）。
func spawnGuard() bool {
	self, err := os.Executable()
	if err != nil {
		return false
	}
	args := append([]string{"-guard"}, os.Args[1:]...)
	cmd := exec.Command(self, args...)
	// 此刻还没分配控制台，stdout/stderr 不可靠；守护进程自己也不需要输出，
	// 真正的主进程会自己写 rvt.log。
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "启动守护进程失败，改为单进程运行: %v\n", err)
		return false
	}

	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
		// 守护已经退出（多半是已有实例在跑），交给后面的单实例逻辑处理。
		return false
	case <-time.After(1500 * time.Millisecond):
		return true
	}
}

func acquireSingleInstanceWithWait(name string, wait bool) (bool, func()) {
	already, release := ui.AcquireSingleInstance(name)
	if !already || !wait {
		return already, release
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(150 * time.Millisecond)
		already, release = ui.AcquireSingleInstance(name)
		if !already {
			return false, release
		}
	}
	return true, func() {}
}

// runGuard 是守护模式：拉起主进程，异常退出时自动重启。
//
// 用户关窗口、Ctrl-C 属于正常退出（退出码 0），守护进程随之结束，不会赖着不走。
// 只有非 0 退出码（panic、崩溃、被强行终止之外的异常）才触发重启，且限次，
// 避免「一启动就崩」变成死循环刷屏。
func runGuard(waitElevated bool) {
	// 守护进程自己也要单实例：否则连点两下会拉起两个守护、四个主进程。
	if already, release := acquireSingleInstanceWithWait(instanceName+"-Guard", waitElevated); already {
		return
	} else {
		defer release()
	}

	self, err := os.Executable()
	if err != nil {
		ui.Alertf(appTitle, "守护模式无法定位自身路径: %v", err)
		return
	}

	args := make([]string, 0, len(os.Args))
	for _, a := range os.Args[1:] {
		if a == "-guard" || a == "--guard" {
			continue
		}
		args = append(args, a)
	}

	const maxRestarts = 3
	restarts := 0
	for {
		cmd := exec.Command(self, args...)
		// 不继承 stdout/stderr：守护进程没有控制台，主进程需要自己判断并重定向日志。
		cmd.Env = append(os.Environ(), "RVT_GUARDED=1")
		runErr := cmd.Run()

		code := 0
		if runErr != nil {
			ee, ok := runErr.(*exec.ExitError)
			if !ok {
				ui.Alertf(appTitle, "守护模式启动主进程失败: %v", runErr)
				return
			}
			code = ee.ExitCode()
		}
		if code == 0 {
			return
		}

		restarts++
		if restarts > maxRestarts {
			ui.Alertf(appTitle,
				"程序连续异常退出 %d 次，已停止自动重启。\n\n"+
					"详细原因见同目录下的 rvt.log 与 rvt-crash.log。", restarts)
			return
		}
		// 被 TerminateProcess 结束时退出码是 0xFFFFFFFF，直接按 %d 打印会变成
		// 4294967295 这种吓人又难懂的整数，转成十六进制更有辨识度。
		exitText := strconv.Itoa(code)
		if code < 0 {
			exitText = fmt.Sprintf("0x%08X（很可能被强制结束）", uint32(code))
		}
		appendCrashLog(fmt.Sprintf("主进程异常退出，退出码 %s（第 %d 次自动重启）", exitText, restarts))
		time.Sleep(2 * time.Second)
	}
}

// crashGuard 捕获主流程里的 panic，落盘并给出可见提示。
//
// 注意 defer 顺序：它在 main 最前面注册，所以最后执行——mgr.Stop() 等清理
// 会先跑完，不会把「手机系统代理还指着已消失的端口」这种残局留给用户。
func crashGuard() {
	r := recover()
	if r == nil {
		return
	}
	stack := debug.Stack()
	fmt.Fprintf(os.Stderr, "程序内部错误: %v\n%s\n", r, stack)
	appendCrashLog(fmt.Sprintf("panic: %v\n\n%s", r, stack))

	// 被守护时不弹框：尽快退出，让守护进程重启，用户只会看到窗口闪一下。
	if os.Getenv("RVT_GUARDED") == "" {
		ui.Alertf(appTitle,
			"程序遇到内部错误，共享已停止。\n\n%v\n\n详细信息已写入同目录的 rvt-crash.log。", r)
	}
	os.Exit(exitCodeCrash)
}

// appendCrashLog 把崩溃现场追加到 exe 同目录的 rvt-crash.log。
//
// 单独一个文件，是因为 rvt.log 每次启动都会截断重写，
// 而崩溃后守护进程会立刻重启一份新进程，正好把现场覆盖掉。
func appendCrashLog(text string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	path := filepath.Join(filepath.Dir(exe), "rvt-crash.log")
	if fi, err := os.Stat(path); err == nil && fi.Size() > 1<<20 {
		_ = os.Rename(path, path+".old")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "=== %s ===\n%s\n\n", time.Now().Format("2006-01-02 15:04:05"), text)
}

// listenFallback 在首选端口被其他程序占用时，依次尝试相邻的 20 个端口。
//
// 界面只在本机访问，换端口的代价仅仅是地址不同，比直接退出一片黑屏要好。
func listenFallback(srv *webapi.Server, want string) (string, error) {
	host, portStr, err := net.SplitHostPort(want)
	if err != nil {
		return "", err
	}
	base, err := strconv.Atoi(portStr)
	if err != nil {
		return "", err
	}
	for i := 1; i <= 20; i++ {
		cand := net.JoinHostPort(host, strconv.Itoa(base+i))
		if actual, e := srv.Listen(cand); e == nil {
			return actual, nil
		}
	}
	return "", fmt.Errorf("端口 %s 及其后 20 个相邻端口都被占用", want)
}
