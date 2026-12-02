//go:build windows

package ui

import (
	"syscall"
	"unsafe"
)

var (
	// kernel32 与 console_windows.go 共用同一个句柄，这里不要再声明第二次。
	procCreateMutexW = kernel32.NewProc("CreateMutexW")
	procReleaseMutex = kernel32.NewProc("ReleaseMutex")
	procCloseHandle  = kernel32.NewProc("CloseHandle")
)

// errorAlreadyExists 是 CreateMutexW 在互斥体已被创建时设置的错误码。
const errorAlreadyExists syscall.Errno = 183

// AcquireSingleInstance 在进程级别申请一个具名互斥体，用于真正的单实例控制。
//
// 和「探测界面端口有没有被占」相比，互斥体的关键优势是**与进程生命周期绑定**：
// 第一个实例只要进程还活着（哪怕界面服务还没起来、端口还没监听），第二个实例
// 就会立刻拿到 alreadyRunning=true。旧实现正是在这个窗口期漏判，第二个实例
// 走 listenFallback 换到 8788 照常启动，于是两个窗口、两条隧道并存，
// 用户关掉其中一个，另一个还在跑，手机自然断不掉。
//
// 返回的 release 必须在进程退出前调用（defer 即可）。Windows 会在进程结束时
// 自动释放句柄，这里显式释放只是让退出路径更干净。
func AcquireSingleInstance(name string) (alreadyRunning bool, release func()) {
	if name == "" {
		return false, func() {}
	}
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return false, func() {}
	}

	h, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(p)))
	if h == 0 {
		// 创建失败（极少见，通常是权限问题）。宁可放行也不要因为加锁失败
		// 把程序锁死——真正的重复实例还有端口探测这条兜底。
		return false, func() {}
	}

	if errno, ok := callErr.(syscall.Errno); ok && errno == errorAlreadyExists {
		// 名字已被占用：关掉这个多余句柄，让主进程直接退出。
		procCloseHandle.Call(h)
		return true, func() {}
	}

	return false, func() {
		procReleaseMutex.Call(h)
		procCloseHandle.Call(h)
	}
}
