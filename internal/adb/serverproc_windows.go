//go:build windows

package adb

import (
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// serverPortBusy 报告 adb 服务端端口（5037）是否还有人在监听。
//
// 卡死的 adb 服务端就是这个特征：进程在、端口在监听，但不对任何请求作出
// 应答。所以「端口通」不代表「服务端能用」，只能用来判断「它还在不在」。
func serverPortBusy() bool {
	conn, err := net.DialTimeout("tcp", "127.0.0.1:5037", 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// killServerProcess 强制结束卡死的 adb 服务端进程。
//
// 正常关闭走 `adb kill-server` 就够了；但服务端已经不响应时，那条命令本身
// 也要先跟它通信，所以只能按端口找到进程强杀。
//
// 代价是这台机器上所有 adb 客户端都会断一次（Android Studio、刷机工具等），
// 它们下次调用时会自动重新拉起服务端。这比让用户手动去任务管理器杀进程
// 好得多，所以只在确实卡死时才走这条路。
func killServerProcess() error {
	pid, err := findServerPID()
	if err != nil {
		return err
	}
	if pid <= 0 {
		return fmt.Errorf("没找到占用 5037 端口的 adb 服务端进程")
	}
	out, err := exec.Command("taskkill", "/F", "/PID", strconv.Itoa(pid)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("结束 adb 服务端进程 %d 失败: %s", pid, strings.TrimSpace(string(out)))
	}
	return nil
}

// findServerPID 通过 netstat 找出监听 5037 端口的进程 ID。
func findServerPID() (int, error) {
	out, err := exec.Command("netstat", "-ano", "-p", "TCP").Output()
	if err != nil {
		return 0, fmt.Errorf("执行 netstat 失败: %w", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		// 行格式：TCP  127.0.0.1:5037  0.0.0.0:0  LISTENING  <pid>
		if len(fields) < 5 {
			continue
		}
		if !strings.EqualFold(fields[3], "LISTENING") {
			continue
		}
		if !strings.HasSuffix(fields[1], ":5037") {
			continue
		}
		pid, convErr := strconv.Atoi(fields[4])
		if convErr != nil {
			continue
		}
		return pid, nil
	}
	return 0, fmt.Errorf("5037 端口没有监听进程")
}

// waitServerPortFree 等 5037 端口空出来，最多等两秒。
func waitServerPortFree() {
	for i := 0; i < 20; i++ {
		if !serverPortBusy() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}
