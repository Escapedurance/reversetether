package main

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Escapedurance/reversetether/internal/ui"
	"github.com/Escapedurance/reversetether/internal/webapi"
)

// runDev 启动桌面 GUI 开发态热更新模式（rvt.exe -dev）。
//
// 由当前 rvt.exe 直接承载原生 WebView2 窗口（不打开浏览器），同时托管：
//   - 界面热更新：在 web/ 下启动 Vite，改界面/样式时窗口内即时 HMR 生效
//   - 后端热更新：监听 Go 源码变动，自动重编译并重启后端子进程，窗口不关闭并自动刷新
func runDev(addr string, uiPort int) {
	root, err := findDevRepoRoot()
	if err != nil {
		devFatal("定位源码目录失败: %v", err)
		return
	}
	goBin, err := findGoBin()
	if err != nil {
		devFatal("找不到 go 编译器: %v", err)
		return
	}

	outDir := filepath.Join(root, "dist")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		devFatal("创建输出目录失败: %v", err)
		return
	}
	binName := "rvt-dev"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(outDir, binName)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	devToken, err := webapi.GenerateToken()
	if err != nil {
		devFatal("生成开发会话令牌失败: %v", err)
		return
	}

	var (
		mu         sync.Mutex
		backendCmd *exec.Cmd
		viteCmd    *exec.Cmd
	)

	stopAll := func() {
		mu.Lock()
		b := backendCmd
		backendCmd = nil
		v := viteCmd
		viteCmd = nil
		mu.Unlock()

		if b != nil {
			gracefulStopBackend(addr, devToken, b)
		}
		if v != nil {
			killTree(v)
		}
	}
	defer stopAll()

	go func() {
		<-ctx.Done()
		fmt.Fprintln(os.Stderr, "\n[dev] 收到退出信号，正在停止服务...")
		stopAll()
		os.Exit(0)
	}()

	// 1. 启动 Vite 负责 GUI 内部界面 HMR。
	vc, err := startVite(root, addr, uiPort)
	if err != nil {
		devFatal("启动界面热更新服务失败: %v", err)
		return
	}
	mu.Lock()
	viteCmd = vc
	mu.Unlock()

	go func() {
		if err := vc.Wait(); err != nil && ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "\n[dev] 界面热更新服务异常退出: %v\n", err)
			cancel()
		}
	}()

	// 2. 首次编译并启动 Go 后端子进程。
	restartBackend := func(reason string) {
		fmt.Fprintf(os.Stderr, "\n[dev] %s，正在编译后端...\n", reason)
		t0 := time.Now()
		if err := buildDevBackend(goBin, root, binPath); err != nil {
			fmt.Fprintf(os.Stderr, "[dev] 后端编译失败（保留监听，修复保存后自动重试）:\n%v\n", err)
			return
		}
		fmt.Fprintf(os.Stderr, "[dev] 后端编译完成 (%s)，正在重启服务...\n", time.Since(t0).Round(time.Millisecond))

		mu.Lock()
		old := backendCmd
		backendCmd = nil
		mu.Unlock()

		if old != nil {
			gracefulStopBackend(addr, devToken, old)
		}

		cmd := exec.Command(binPath, "-no-window", "-no-guard", "-addr", addr)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "RVT_API_TOKEN="+devToken)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		hideChildWindow(cmd)
		if err := cmd.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "[dev] 启动后端失败: %v\n", err)
			return
		}
		mu.Lock()
		backendCmd = cmd
		mu.Unlock()
		go func(c *exec.Cmd) {
			_ = c.Wait()
		}(cmd)
	}

	restartBackend("初始化")

	// 3. 后台监听 Go 源码变动，自动重编译并重启后端。
	go watchGoSources(ctx, root, restartBackend)

	// 4. 等待本地服务就绪后，在主线程打开原生桌面 GUI 窗口。
	uiAddr := fmt.Sprintf("127.0.0.1:%d", uiPort)
	waitPort(ctx, uiAddr, 15*time.Second)
	waitPort(ctx, addr, 15*time.Second)
	if ctx.Err() != nil {
		return
	}

	uiURL := "http://" + uiAddr + "/?token=" + devToken
	fmt.Fprintf(os.Stderr, "\n[dev] GUI 热更新已就绪（窗口内支持 F12 调试，改前后端代码均自动更新）\n")
	if err := ui.Open(ui.Options{
		URL:    uiURL,
		Title:  appTitle + " (热更新)",
		Width:  1120,
		Height: 780,
		Debug:  true,
	}); err != nil {
		devFatal("打开桌面窗口失败: %v", err)
	}
}

func devFatal(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	fmt.Fprintf(os.Stderr, "[dev] %s\n", msg)
	if !ui.IsConsoleAttached() {
		ui.Alert(appTitle+" (热更新)", msg)
	}
	os.Exit(1)
}

func findDevRepoRoot() (string, error) {
	candidates := make([]string, 0, 2)
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, wd)
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Dir(exe))
	}
	for _, start := range candidates {
		dir := start
		for {
			if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
				if _, err := os.Stat(filepath.Join(dir, "web", "package.json")); err == nil {
					return dir, nil
				}
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return "", fmt.Errorf("未在当前目录或程序上级目录找到 go.mod 与 web/package.json")
}

func findGoBin() (string, error) {
	if p, err := exec.LookPath("go"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	localAppData := os.Getenv("LOCALAPPDATA")
	programFiles := os.Getenv("ProgramFiles")
	candidates := []string{
		filepath.Join(home, "bin", "gosdk", "go", "bin", "go.exe"),
		filepath.Join(home, "sdk", "go", "bin", "go.exe"),
		filepath.Join(home, "go", "bin", "go.exe"),
		filepath.Join(localAppData, "Programs", "Go", "bin", "go.exe"),
		filepath.Join(programFiles, "Go", "bin", "go.exe"),
		`C:\Go\bin\go.exe`,
	}
	for _, c := range candidates {
		if c != "" {
			if _, err := os.Stat(c); err == nil {
				return c, nil
			}
		}
	}
	return "", fmt.Errorf("PATH 及常见安装目录均未找到 go")
}

func startVite(root, apiAddr string, uiPort int) (*exec.Cmd, error) {
	npmBin := "npm"
	if runtime.GOOS == "windows" {
		npmBin = "npm.cmd"
	}
	cmd := exec.Command(npmBin, "run", "dev", "--", "--host", "127.0.0.1", "--port", strconv.Itoa(uiPort), "--strictPort")
	cmd.Dir = filepath.Join(root, "web")
	cmd.Env = append(os.Environ(), "RVT_API_TARGET=http://"+apiAddr)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	hideChildWindow(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

func buildDevBackend(goBin, root, outPath string) error {
	// 开发态跳过 -H=windowsgui 与 go-winres，加快增量编译速度。
	cmd := exec.Command(goBin, "build", "-o", outPath, "./cmd/rvt")
	cmd.Dir = root
	hideChildWindow(cmd)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(buf.String())
		if msg != "" {
			return fmt.Errorf("%s", msg)
		}
		return err
	}
	return nil
}

func gracefulStopBackend(addr, token string, cmd *exec.Cmd) {
	client := &http.Client{Timeout: 1200 * time.Millisecond}
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/api/stop", bytes.NewReader([]byte("{}")))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("X-RVT-Token", token)
		}
		if resp, err := client.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}
	killTree(cmd)
}

func killTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if runtime.GOOS == "windows" {
		c := exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
		hideChildWindow(c)
		_ = c.Run()
	} else {
		_ = cmd.Process.Kill()
	}
	time.Sleep(150 * time.Millisecond)
}

func waitPort(ctx context.Context, addr string, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return
		}
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
}

func watchGoSources(ctx context.Context, root string, onChange func(reason string)) {
	prevSnap := snapshotGoFiles(root)
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()

	var (
		dirty        bool
		changedFile  string
		lastChangeAt time.Time
	)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			curSnap := snapshotGoFiles(root)
			if changed := diffSnapshot(prevSnap, curSnap); changed != "" {
				prevSnap = curSnap
				dirty = true
				changedFile = changed
				lastChangeAt = time.Now()
			}
			if dirty && time.Since(lastChangeAt) >= 250*time.Millisecond {
				dirty = false
				rel, err := filepath.Rel(root, changedFile)
				if err != nil {
					rel = changedFile
				}
				onChange("检测到变更 " + filepath.ToSlash(rel))
			}
		}
	}
}

type fileStamp struct {
	modTime int64
	size    int64
}

func snapshotGoFiles(root string) map[string]fileStamp {
	snap := make(map[string]fileStamp, 128)
	for _, name := range []string{"go.mod", "go.sum"} {
		p := filepath.Join(root, name)
		if fi, err := os.Stat(p); err == nil {
			snap[p] = fileStamp{modTime: fi.ModTime().UnixNano(), size: fi.Size()}
		}
	}
	for _, dir := range []string{"cmd", "internal", "pkg"} {
		base := filepath.Join(root, dir)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		_ = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				rel, _ := filepath.Rel(root, path)
				if filepath.ToSlash(rel) == "internal/assets/dist" {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			if fi, err := d.Info(); err == nil {
				snap[path] = fileStamp{modTime: fi.ModTime().UnixNano(), size: fi.Size()}
			}
			return nil
		})
	}
	return snap
}

func diffSnapshot(prev, cur map[string]fileStamp) string {
	for p, s := range cur {
		if old, ok := prev[p]; !ok || old != s {
			return p
		}
	}
	for p := range prev {
		if _, ok := cur[p]; !ok {
			return p
		}
	}
	return ""
}
