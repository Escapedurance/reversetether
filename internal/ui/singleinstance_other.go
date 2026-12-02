//go:build !windows

package ui

// AcquireSingleInstance 在非 Windows 平台上不做加锁。
//
// 单实例在该平台由「界面端口是否已被本程序占用」的探测兜底（见 webapi.IsRunningInstance）。
// 这里保留同名接口，是为了让调用方不需要按平台分叉。
func AcquireSingleInstance(name string) (alreadyRunning bool, release func()) {
	return false, func() {}
}
