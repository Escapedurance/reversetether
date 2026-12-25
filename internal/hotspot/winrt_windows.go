//go:build windows

package hotspot

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	roInitMultithreaded = 1
	rpcEChangedMode     = 0x80010106
	asyncPollInterval   = 25 * time.Millisecond
	asyncTimeout        = 45 * time.Second
)

const (
	asyncStarted   = 0
	asyncCompleted = 1
	asyncCanceled  = 2
	asyncError     = 3
)

var (
	modCombase                  = windows.NewLazySystemDLL("combase.dll")
	procRoInitialize            = modCombase.NewProc("RoInitialize")
	procRoUninitialize          = modCombase.NewProc("RoUninitialize")
	procRoGetActivationFactory  = modCombase.NewProc("RoGetActivationFactory")
	procWindowsCreateString     = modCombase.NewProc("WindowsCreateString")
	procWindowsDeleteString     = modCombase.NewProc("WindowsDeleteString")
	procWindowsGetStringRawBuff = modCombase.NewProc("WindowsGetStringRawBuffer")

	modShell32        = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteW = modShell32.NewProc("ShellExecuteW")
)

var (
	iidNetworkInformationStatics = windows.GUID{
		Data1: 0x5074f851, Data2: 0x950d, Data3: 0x4165,
		Data4: [8]byte{0x9c, 0x15, 0x36, 0x56, 0x19, 0x48, 0x1e, 0xea},
	}
	iidTetheringManagerStatics2 = windows.GUID{
		Data1: 0x5b235412, Data2: 0x35f0, Data3: 0x49e7,
		Data4: [8]byte{0x9b, 0x08, 0x16, 0xd2, 0x78, 0xfb, 0xaa, 0x42},
	}
	iidTetheringClientManager = windows.GUID{
		Data1: 0x91b14016, Data2: 0x8dca, Data3: 0x4225,
		Data4: [8]byte{0xbb, 0xed, 0xee, 0xf8, 0xb8, 0xd7, 0x18, 0xd7},
	}
	iidAPConfig2 = windows.GUID{
		Data1: 0xb1809142, Data2: 0x7238, Data3: 0x59a0,
		Data4: [8]byte{0x92, 0x8b, 0x74, 0xab, 0x46, 0xfd, 0x64, 0xb6},
	}
	iidAsyncInfo = windows.GUID{
		Data1: 0x00000036, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidRadioStatics = windows.GUID{
		Data1: 0x5fb6a12e, Data2: 0x67cb, Data3: 0x46ae,
		Data4: [8]byte{0xaa, 0xe9, 0x65, 0x91, 0x9f, 0x86, 0xef, 0xf4},
	}
)

type comObj struct {
	vtbl *[64]uintptr
}

func (o *comObj) release() {
	if o == nil {
		return
	}
	_, _, _ = syscallN(o.vtbl[2], uintptr(unsafe.Pointer(o)))
}

func (o *comObj) queryInterface(iid *windows.GUID) (*comObj, error) {
	var out *comObj
	hr, _, _ := syscallN(o.vtbl[0], uintptr(unsafe.Pointer(o)), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	if err := hresultErr("QueryInterface", hr); err != nil {
		return nil, err
	}
	return out, nil
}

func syscallN(trap uintptr, args ...uintptr) (uintptr, uintptr, syscall.Errno) {
	return syscall.SyscallN(trap, args...)
}

func hresultErr(op string, hr uintptr) error {
	if int32(hr) >= 0 {
		return nil
	}
	return fmt.Errorf("%s 失败 (HRESULT=0x%08X)", op, uint32(hr))
}

type hstring uintptr

func newHString(s string) (hstring, error) {
	u16, err := windows.UTF16FromString(s)
	if err != nil {
		return 0, err
	}
	var hs hstring
	hr, _, _ := procWindowsCreateString.Call(
		uintptr(unsafe.Pointer(&u16[0])),
		uintptr(len(u16)-1),
		uintptr(unsafe.Pointer(&hs)),
	)
	if err := hresultErr("WindowsCreateString", hr); err != nil {
		return 0, err
	}
	return hs, nil
}

func (h hstring) delete() {
	if h != 0 {
		_, _, _ = procWindowsDeleteString.Call(uintptr(h))
	}
}

func (h hstring) goString() string {
	if h == 0 {
		return ""
	}
	var length uint32
	ptr, _, _ := procWindowsGetStringRawBuff.Call(uintptr(h), uintptr(unsafe.Pointer(&length)))
	if ptr == 0 || length == 0 {
		return ""
	}
	raw := *(*unsafe.Pointer)(unsafe.Pointer(&ptr))
	return windows.UTF16ToString(unsafe.Slice((*uint16)(raw), length))
}

func roActivate(className string, iid *windows.GUID) (*comObj, error) {
	hs, err := newHString(className)
	if err != nil {
		return nil, err
	}
	defer hs.delete()
	var factory *comObj
	hr, _, _ := procRoGetActivationFactory.Call(
		uintptr(hs),
		uintptr(unsafe.Pointer(iid)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if err := hresultErr("RoGetActivationFactory("+className+")", hr); err != nil {
		return nil, err
	}
	return factory, nil
}

// waitAsync 轮询 IAsyncInfo 状态而非注册 COM 回调，避免在 Go 中维护跨线程回调对象与全局回调槽位。
// 返回的 closeFn 必须在 GetResults 之后调用：提前 Close 会导致 GetResults 返回 E_ILLEGAL_METHOD_CALL。
func waitAsync(op *comObj) (func(), error) {
	info, err := op.queryInterface(&iidAsyncInfo)
	if err != nil {
		return nil, err
	}
	closeFn := func() {
		_, _, _ = syscallN(info.vtbl[10], uintptr(unsafe.Pointer(info)))
		info.release()
	}

	deadline := time.Now().Add(asyncTimeout)
	for {
		var status uint32
		hr, _, _ := syscallN(info.vtbl[7], uintptr(unsafe.Pointer(info)), uintptr(unsafe.Pointer(&status)))
		if err := hresultErr("IAsyncInfo.Status", hr); err != nil {
			closeFn()
			return nil, err
		}
		switch status {
		case asyncStarted:
			if time.Now().After(deadline) {
				_, _, _ = syscallN(info.vtbl[9], uintptr(unsafe.Pointer(info)))
				closeFn()
				return nil, fmt.Errorf("等待系统热点操作超时")
			}
			time.Sleep(asyncPollInterval)
		case asyncCompleted:
			return closeFn, nil
		case asyncCanceled:
			closeFn()
			return nil, fmt.Errorf("系统热点操作已取消")
		case asyncError:
			var errCode int32
			_, _, _ = syscallN(info.vtbl[8], uintptr(unsafe.Pointer(info)), uintptr(unsafe.Pointer(&errCode)))
			closeFn()
			return nil, fmt.Errorf("系统热点异步操作失败 (HRESULT=0x%08X)", uint32(errCode))
		default:
			closeFn()
			return nil, fmt.Errorf("未知异步状态: %d", status)
		}
	}
}

func withWinRT(fn func() (Status, error)) (Status, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procRoInitialize.Call(roInitMultithreaded)
	if uint32(hr) != rpcEChangedMode {
		if err := hresultErr("RoInitialize", hr); err != nil {
			return Status{}, err
		}
		defer procRoUninitialize.Call()
	}
	return fn()
}

// IsAdmin 返回当前进程是否具有 Windows 管理员权限（UAC 已提权）。
func IsAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// ElevateSelf 通过 ShellExecuteW("runas") 触发 UAC，以管理员身份启动新实例。
// 调用方在返回 nil 后应释放单实例锁并退出当前进程。
func ElevateSelf() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("定位当前程序路径失败: %w", err)
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(exe))

	// 过滤掉 -guard / -autostart / -hidden，确保提权后立即打开界面窗口，并附加 -elevated 等待旧实例交接退出。
	var args []string
	hasElevated := false
	for _, a := range os.Args[1:] {
		switch a {
		case "-guard", "--guard", "-autostart", "--autostart", "-hidden", "--hidden":
			continue
		case "-elevated", "--elevated":
			hasElevated = true
		}
		if strings.ContainsAny(a, " \t\"") {
			args = append(args, `"`+strings.ReplaceAll(a, `"`, `\"`)+`"`)
		} else {
			args = append(args, a)
		}
	}
	if !hasElevated {
		args = append(args, "-elevated")
	}
	params, _ := windows.UTF16PtrFromString(strings.Join(args, " "))
	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)),
		uintptr(unsafe.Pointer(dir)),
		1, // SW_SHOWNORMAL
	)
	if ret <= 32 {
		if ret == 5 || callErr == windows.ERROR_CANCELLED {
			return fmt.Errorf("已取消管理员授权")
		}
		return fmt.Errorf("请求管理员权限失败 (code=%d)", ret)
	}
	return nil
}
