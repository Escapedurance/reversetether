package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"time"
)

const (
	version     = "1.0.0"
	defaultPort = 31416
	appPackage  = "com.rvt.tether"
	appActivity = "com.rvt.tether/.MainActivity"
	defaultAPK  = "rvt.apk"
	// 手机侧虚拟网卡的地址，DNS 指向它即可由中继改写为电脑的真实 DNS。
	tunIPv4 = "10.66.0.1"
	tunIPv6 = "fd66::1"
	// 一键启动时等设备的默认时长（秒）。
	defaultWait = 30
)

func main() {
	// 先把控制台切成 UTF-8，中文提示才不会在默认 GBK 控制台里变乱码。
	restore := consoleUTF8()
	code := run(os.Args[1:])
	restore()
	os.Exit(code)
}

// run 执行一条子命令并返回退出码；拆出来是为了让 main 能在 os.Exit 之前还原控制台状态。
func run(args []string) int {
	if len(args) < 1 {
		usage()
		return 2
	}

	cmd := args[0]
	if cmd == "-h" || cmd == "--help" || cmd == "help" || cmd == "-v" || cmd == "--version" {
		usage()
		return 0
	}

	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	port := fs.Int("p", defaultPort, "隧道端口")
	dns := fs.String("d", "", "上游 DNS，留空自动探测")
	apk := fs.String("a", defaultAPK, "设备端 APK 路径")
	serial := fs.String("s", "", "设备序列号")
	wait := fs.Int("w", defaultWait, "等待设备接入的秒数，0 表示不等待")
	verbose := fs.Bool("v", false, "输出详细日志")
	listen := fs.String("addr", "", "中继监听地址（serve 专用）")

	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	// 允许把序列号写成位置参数。
	if *serial == "" && fs.NArg() > 0 {
		*serial = fs.Arg(0)
	}

	dnsAddr := *dns
	if dnsAddr == "" {
		dnsAddr = detectDNS()
	}

	var err error
	switch cmd {
	case "run":
		err = cmdRun(*port, dnsAddr, *apk, *serial, *wait, *verbose)
	case "serve":
		err = cmdServe(*port, dnsAddr, *listen, *verbose)
	case "install":
		err = cmdInstall(*apk, *serial, *wait)
	case "stop":
		err = cmdStop(*port, *serial)
	default:
		usage()
		return 2
	}

	if err != nil {
		logf("错误: %v", err)
		// 只有"设备没连上"这类才需要展开排查步骤，其余报错本身已说明该怎么做。
		if errors.Is(err, errNoDevice) {
			fmt.Fprint(os.Stderr, deviceHint)
		}
		return 1
	}
	return 0
}

const deviceHint = `
设备接入排查：
  1. 用 USB 数据线（不是充电线）连接手机，开启「开发者选项 → USB 调试」
  2. 手机上的「允许 USB 调试」弹窗需点允许，可勾选「一律允许使用这台计算机」
  3. 仍不行就执行 adb kill-server 后重新插拔，或换一个 USB 口

设备端未安装时，先构建：build.ps1 android（Linux/macOS: ./build.sh android）
`

func usage() {
	fmt.Printf(`rvt %s — Android 反向网络共享（Reverse Tethering）

让手机通过 USB 借用电脑的网络，无需 root、无需手机流量。

用法:
  rvt run     [选项] [序列号]   一键启动：装 APK、建端口反转、开中继、拉起设备端
  rvt serve   [选项]            仅运行电脑端中继（调试用）
  rvt install [选项] [序列号]   仅安装设备端 APK
  rvt stop    [选项] [序列号]   断开设备并清理端口反转

选项:
  -p int     隧道端口（默认 %d）
  -d string  上游 DNS，留空自动探测系统 DNS
  -a string  设备端 APK 路径（默认 %s，找不到时会到 dist/ 下找）
  -s string  设备序列号（多设备时必填）
  -w int     等待设备接入的秒数（默认 %d，0 表示立即失败）
  -v         输出详细日志

示例:
  rvt run
  rvt run -p 31416 -d 223.5.5.5
  rvt run -s emulator-5554
  rvt stop

Windows 用户可直接双击 start.cmd。
`, version, defaultPort, defaultAPK, defaultWait)
}

// cmdRun 是一键流程：预检 → 等设备 → 装应用 → 建反转 → 起中继 → 拉起设备端。
func cmdRun(port int, dns, apk, serial string, wait int, verbose bool) error {
	// APK 只在实际需要安装时才必须存在：已装过应用的用户不应被它挡住。
	apkPath, apkErr := resolveAPK(apk)
	if err := checkPortFree(port); err != nil {
		return err
	}

	adb, err := newAdb(serial)
	if err != nil {
		return err
	}
	if err := adb.waitForDevice(wait); err != nil {
		return err
	}

	installed := adb.installed()
	if !installed {
		if apkErr != nil {
			return apkErr
		}
		logf("设备端未安装，正在安装 %s ...", apkPath)
		if err := adb.install(apkPath); err != nil {
			return err
		}
	}
	if apkErr != nil {
		apkPath = "（设备端已安装）"
	}

	if err := adb.reverse(port); err != nil {
		return err
	}
	defer adb.removeReverse(port)

	banner(adb, port, dns, apkPath)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	srv := NewServer(dns, tunIPv4, verbose)
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe(ctx, fmt.Sprintf("127.0.0.1:%d", port))
	}()

	select {
	case err := <-errCh:
		return fmt.Errorf("中继启动失败: %w", err)
	case <-time.After(300 * time.Millisecond):
	}

	if err := adb.launch(port, tunIPv4); err != nil {
		return err
	}

	logf("中继监听 127.0.0.1:%d，上游 DNS %s", port, dns)
	logf("请在手机上确认 VPN 授权（仅首次需要），然后打开任意 App 测试")
	logf("按 Ctrl-C 退出")
	fmt.Println()

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			fmt.Println()
			logf("正在清理...")
			return nil
		case <-errCh:
			return fmt.Errorf("中继已停止")
		case <-ticker.C:
			active, total, up, down, fail := srv.Stats()
			fmt.Fprintf(os.Stderr, "\r活动流 %-4d 累计 %-6d 上行 %-10s 下行 %-10s 失败 %-4d",
				active, total, human(up), human(down), fail)
		}
	}
}

// cmdServe 只跑中继，用于本地联调。
func cmdServe(port int, dns, listen string, verbose bool) error {
	if listen == "" {
		listen = fmt.Sprintf("127.0.0.1:%d", port)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	srv := NewServer(dns, tunIPv4, verbose)
	logf("中继监听 %s，上游 DNS %s", listen, dns)
	return srv.ListenAndServe(ctx, listen)
}

func cmdInstall(apk, serial string, wait int) error {
	apkPath, err := resolveAPK(apk)
	if err != nil {
		return err
	}
	adb, err := newAdb(serial)
	if err != nil {
		return err
	}
	if err := adb.waitForDevice(wait); err != nil {
		return err
	}
	if err := adb.install(apkPath); err != nil {
		return err
	}
	logf("已安装 %s", apkPath)
	return nil
}

func cmdStop(port int, serial string) error {
	adb, err := newAdb(serial)
	if err != nil {
		return err
	}
	adb.forceStop()
	adb.removeReverse(port)
	logf("已停止设备端并清理端口反转")
	return nil
}

// resolveAPK 定位设备端 APK：显式路径优先，其次是 dist/ 下的默认产物。
func resolveAPK(p string) (string, error) {
	candidates := []string{p}
	if p == defaultAPK {
		if exe, err := os.Executable(); err == nil {
			d := filepath.Dir(exe)
			candidates = append(candidates,
				filepath.Join(d, defaultAPK),
				filepath.Join(d, "dist", defaultAPK),
				filepath.Join(d, "..", "dist", defaultAPK),
			)
		}
		candidates = append(candidates,
			filepath.Join("dist", defaultAPK),
			filepath.Join("..", "dist", defaultAPK),
		)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("找不到设备端 APK %q：请先构建（./build.sh android 或 build.ps1 android）"+
		"生成 dist/%s，或用 -a 指定路径", p, defaultAPK)
}

// checkPortFree 提前确认端口可用，避免设备侧已经连上后才发现端口被占。
func checkPortFree(port int) error {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return fmt.Errorf("端口 %d 已被占用（可能已有一个 rvt 在运行），可用 -p 换一个端口", port)
	}
	ln.Close()
	return nil
}

// banner 在启动时打印一次环境信息，方便排查"连不上"这类问题。
func banner(adb *adbClient, port int, dns, apk string) {
	fmt.Printf("rvt %s — Android 反向网络共享\n", version)
	fmt.Printf("  设备  %s\n", adb.serial)
	fmt.Printf("  adb   %s\n", adb.version())
	fmt.Printf("  端口  %d（adb reverse tcp:%d）\n", port, port)
	fmt.Printf("  DNS   %s\n", dns)
	fmt.Printf("  APK   %s\n", apk)
	fmt.Println()
}

// human 把字节数格式化成易读单位。
func human(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
