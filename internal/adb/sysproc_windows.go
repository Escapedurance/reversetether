//go:build windows

package adb

import (
	"os/exec"
	"syscall"
)

// prepareCmd 让 adb 静默运行。
//
// 关键点：这里不指定任何 CreationFlags，让 adb 继承本进程的控制台。
// main 启动时已经用 ui.EnsureHiddenConsole 给进程分配了一个隐藏的真实控制台，
// 因此子进程不会新建窗口，运行环境与手动在终端里执行完全一致。
//
// 之前用的 CREATE_NO_WINDOW 会给 adb 造一个「隐藏的新控制台」，
// 那种环境下 adb server 会让整条 USB 通道在十几秒后失效：设备从
// adb devices 里凭空消失，而 server 进程还活着。DETACHED_PROCESS
// （无控制台）同样不稳定。只有继承真实控制台才是与手动执行一致的做法。
func prepareCmd(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}
