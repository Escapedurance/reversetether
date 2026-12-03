//go:build !windows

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
// 用 lsof 找监听 5037 的 PID；找不到 lsof 就退回 pkill adb。
func killServerProcess() error {
	pid, err := findServerPID()
	if err != nil {
		return err
	}
	if pid <= 0 {
		return fmt.Errorf("没找到占用 5037 端口的 adb 服务端进程")
	}
	if out, err := exec.Command("kill", "-9", strconv.Itoa(pid)).CombinedOutput(); err != nil {
		return fmt.Errorf("结束 adb 服务端进程 %d 失败: %s", pid, strings.TrimSpace(string(out)))
	}
	return nil
}

// findServerPID 通过 lsof 找出监听 5037 端口的进程 ID。
func findServerPID() (int, error) {
	out, err := exec.Command("lsof", "-t", "-i", "tcp:5037", "-sTCP:LISTEN").Output()
	if err != nil {
		return 0, fmt.Errorf("执行 lsof 失败: %w", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if pid, convErr := strconv.Atoi(line); convErr == nil {
			return pid, nil
		}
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
