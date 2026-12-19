//go:build windows

package autostart

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows/registry"
)

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

// valueName 是注册表值名。程序自己在卸载/关闭自启时按这个名字删除。
const valueName = "RvtTether"

// verifyDelay 是写入后等待多久再复核。
//
// 实测这台机器上的企业安全软件对未签名程序写启动项采取「先放行、随后回滚」的策略：
// SetStringValue 返回成功、本进程立刻读也读得到，但一两秒后值就被清除。
// 不隔一段时间用新打开的键复核，界面会显示「已开启」而开机根本不会启动。
const verifyDelay = 800 * time.Millisecond

// ErrBlocked 表示写入被安全软件拦下（写过又消失）。
//
// 本机实测：火绒（usysdiag/wsctrl）的系统加固默认拦截未签名程序创建启动项，
// 而且不给弹窗、直接回滚。PowerShell 这类已签名宿主写同一个值则正常，
// 所以这不是权限问题，也不是代码问题。
var ErrBlocked = errors.New("启动项写入后被安全软件清除（火绒「系统加固」会拦未签名程序的启动项）。" +
	"可在火绒里放行本程序后重试；或按 Win+R 输入 shell:startup，手动把 rvt.exe 的快捷方式放进启动文件夹")

// commandLine 生成写进注册表的完整命令行。
//
// 路径必须加引号：程序所在目录常常带空格或中文（"D:\WD\反网络共享\..."），
// 不加引号 Windows 会把路径按空格切开，开机时找不到 exe。
func commandLine() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("无法定位程序路径: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return `"` + exe + `" ` + AutostartArg, nil
}

// Enable 写入开机自启项，指向当前正在运行的这份 exe。
//
// 写入后会重新打开注册表复核一次：返回成功但值随后消失的情况在这台机器上真实存在
// （企业安全软件回滚未签名程序的持久化操作），不复核就会给用户一个假的「已开启」。
func Enable() error {
	data, err := commandLine()
	if err != nil {
		return err
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("打开启动项注册表失败: %w", err)
	}
	setErr := k.SetStringValue(valueName, data)
	k.Close()
	if setErr != nil {
		return fmt.Errorf("写入启动项失败: %w", setErr)
	}

	time.Sleep(verifyDelay)
	if !PointsToSelf() {
		return ErrBlocked
	}
	return nil
}

// Disable 删除开机自启项。本来就不存在时视为成功。
func Disable() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("打开启动项注册表失败: %w", err)
	}
	defer k.Close()

	if err := k.DeleteValue(valueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("删除启动项失败: %w", err)
	}
	return nil
}

// Enabled 返回是否已设置开机自启，以及注册表里记录的原始命令行。
//
// 记录的命令行可能指向一个已经被移动或删除的旧 exe，
// 界面据此提示用户「重新勾选一次以更新路径」。
func Enabled() (bool, string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false, ""
	}
	defer k.Close()

	v, _, err := k.GetStringValue(valueName)
	if err != nil || v == "" {
		return false, ""
	}
	return true, v
}

// PointsToSelf 判断启动项是否指向当前这份 exe。
//
// 用户把 exe 挪到别的目录后，注册表里还是旧路径；此时界面要显示「已启用但路径已失效」，
// 而不是单纯显示「已启用」骗人。
func PointsToSelf() bool {
	ok, v := Enabled()
	if !ok {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	want := `"` + exe + `" ` + AutostartArg
	return v == want
}
