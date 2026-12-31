//go:build windows

package hotspot

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// spawnElevatedHelper 通过 UAC 以隐藏窗口启动仅承载热点的提权辅助进程，并等待其就绪。
func spawnElevatedHelper() (*helperClient, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("定位当前程序路径失败: %w", err)
	}
	token, err := generateHelperToken()
	if err != nil {
		return nil, fmt.Errorf("生成辅助进程令牌失败: %w", err)
	}
	bootPath, err := helperBootstrapPath()
	if err != nil {
		return nil, fmt.Errorf("创建辅助进程引导目录失败: %w", err)
	}
	readyPath := bootPath + ".ready"
	defer func() {
		_ = os.Remove(bootPath)
		_ = os.Remove(readyPath)
	}()

	rawBoot, err := json.Marshal(helperBootstrap{
		Token:     token,
		ParentPID: os.Getpid(),
	})
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(bootPath, rawBoot, 0o600); err != nil {
		return nil, fmt.Errorf("写入辅助进程引导文件失败: %w", err)
	}

	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(exe))
	quotedBoot := `"` + strings.ReplaceAll(bootPath, `"`, `\"`) + `"`
	params, _ := windows.UTF16PtrFromString("-hotspot-helper -helper-bootstrap " + quotedBoot)

	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)),
		uintptr(unsafe.Pointer(dir)),
		0, // SW_HIDE
	)
	if ret <= 32 {
		if ret == 5 || callErr == windows.ERROR_CANCELLED {
			return nil, fmt.Errorf("已取消管理员授权")
		}
		return nil, fmt.Errorf("启动热点提权辅助进程失败（code=%d, err=%v）", ret, callErr)
	}

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		rawReady, err := os.ReadFile(readyPath)
		if err == nil && len(rawReady) > 0 {
			var ready helperReady
			if jErr := json.Unmarshal(rawReady, &ready); jErr == nil && ready.Addr != "" {
				client := newHelperClient(ready.Addr, token)
				if _, pErr := client.Ping(); pErr == nil {
					return client, nil
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, fmt.Errorf("等待热点提权辅助进程就绪超时")
}

// watchParentExit 监听主进程退出信号，主进程意外终止时立即回调清理 NAT/防火墙规则并退出。
func watchParentExit(pid int, onExit func()) {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		onExit()
		return
	}
	defer func() { _ = windows.CloseHandle(h) }()
	_, _ = windows.WaitForSingleObject(h, windows.INFINITE)
	onExit()
}
