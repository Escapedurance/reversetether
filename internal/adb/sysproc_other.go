//go:build !windows

package adb

import "os/exec"

// prepareCmd 在非 Windows 平台上不需要额外处理，子进程不涉及控制台窗口。
func prepareCmd(cmd *exec.Cmd) {}
