//go:build windows

package ui

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// 托盘图标与「关窗口不退出，缩到托盘」。
//
// 为什么自己写而不是引第三方的 systray：现成库通常自己起一个消息循环，
// 和 go-webview2 的 GetMessage 循环抢同一个线程，窗口会卡死。这里改为
// 「在自己的隐藏窗口上挂图标」，消息交给 WebView2 已有的循环去分发，
// 两者共用一个线程，不需要第二个循环。
//
// 另一个关键点是关闭按钮：go-webview2 的窗口过程收到 WM_CLOSE 就
// DestroyWindow，进程随之退出。这里用 SetWindowLongPtr 把窗口过程替换成
// 自己的，截下 WM_CLOSE 改成 SW_HIDE；真正退出（托盘菜单「退出」）时
// 置 quitting 再放行，走原来的销毁流程，defer 里的 mgr.Stop() 照常执行，
// 手机侧不会残留指向已消失端口的系统代理。

const (
	wmApp           = 0x8000
	wmClose         = 0x0010
	wmNull          = 0x0000
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmContextMenu   = 0x007B

	// trayMessage 是托盘图标往隐藏窗口投递鼠标事件的私有消息号。
	trayMessage = wmApp + 1
	// trayHideMsg 用于从后台协程安全地把「隐藏到托盘」切回 UI 线程执行。
	trayHideMsg = wmApp + 2

	swShow = 5

	niMessage = 0x00000001
	niIcon    = 0x00000002
	niTip     = 0x00000004
	niInfo    = 0x00000010

	nimAdd    = 0
	nimModify = 1
	nimDelete = 2

	niifInfo = 1

	mfString     = 0x00000000
	mfSeparator  = 0x00000800
	mfGrayed     = 0x00000001
	mfDefault    = 0x00000000
	tpmRightBtn  = 0x0002
	tpmLeftAlign = 0x0000
	tpmNoNotify  = 0x0080
	tpmReturnCmd = 0x0100

	cmdShow = 1
	cmdHide = 2
	cmdExit = 3

	// gwlpWndProc 是 SetWindowLongPtr 的 GWLP_WNDPROC（-4）。
	gwlpWndProc = ^uintptr(3)

	trayClassName = "RvtTrayNotifyWindow"
	trayTipText   = "反向网络共享"
)

var (
	shell32               = syscall.NewLazyDLL("shell32.dll")
	procShellNotifyIcon   = shell32.NewProc("Shell_NotifyIconW")
	procExtractIconEx     = shell32.NewProc("ExtractIconExW")
	procRegisterClassExW  = user32.NewProc("RegisterClassExW")
	procCreateWindowExW   = user32.NewProc("CreateWindowExW")
	procDefWindowProcW    = user32.NewProc("DefWindowProcW")
	procGetCursorPos      = user32.NewProc("GetCursorPos")
	procCreatePopupMenu   = user32.NewProc("CreatePopupMenu")
	procAppendMenuW       = user32.NewProc("AppendMenuW")
	procTrackPopupMenu    = user32.NewProc("TrackPopupMenu")
	procDestroyMenu       = user32.NewProc("DestroyMenu")
	procSetMenuDefault    = user32.NewProc("SetMenuDefaultItem")
	procRegisterWindowMsg = user32.NewProc("RegisterWindowMessageW")
	procSetWindowLongPtr  = user32.NewProc("SetWindowLongPtrW")
	procCallWindowProc    = user32.NewProc("CallWindowProcW")
	procPostMessageW      = user32.NewProc("PostMessageW")
	procLoadIconW         = user32.NewProc("LoadIconW")
	procIsIconic          = user32.NewProc("IsIconic")
	procIsWindowVisible   = user32.NewProc("IsWindowVisible")
	procGetModuleHandleW  = kernel32.NewProc("GetModuleHandleW")

	// activeTray 指向当前托盘。窗口过程是包级回调，只能这样拿状态。
	activeTray *trayState
)

// wndClassEx 对应 WNDCLASSEXW。字段顺序不能动：Win32 按偏移读。
type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

// winPoint 对应 POINT。
type winPoint struct {
	X int32
	Y int32
}

// notifyIconData 对应 NOTIFYICONDATAW。
//
// 不手写 padding：Go 的结构体对齐规则与 C 在 x64 / x86 下一致
// （HWND/HICON 是 uintptr，64 位自动对齐到 8），算出来的
// unsafe.Sizeof 正好是 976（x64）/ 956（x86），cbSize 直接用它。
type notifyIconData struct {
	Size             uint32
	Wnd              uintptr
	ID               uint32
	Flags            uint32
	CallbackMessage  uint32
	Icon             uintptr
	Tip              [128]uint16
	State            uint32
	StateMask        uint32
	Info             [256]uint16
	TimeoutOrVersion uint32
	InfoTitle        [64]uint16
	InfoFlags        uint32
	GUIDItem         [16]byte
	BalloonIcon      uintptr
}

// trayState 保存托盘的运行期状态。
//
// 所有字段只在 UI 线程上访问（窗口过程回调、以及启动时的初始化），
// 因此不需要加锁；这也避免了在窗口过程里等锁导致消息循环卡住。
type trayState struct {
	owner uintptr // WebView2 主窗口
	hwnd  uintptr // 托盘的隐藏窗口
	icon  uintptr
	nid   *notifyIconData

	oldProc    uintptr
	ownerProc  uintptr
	trayProc   uintptr
	taskbarMsg uint32
	quitting   bool
	hiddenTip  bool
	iconAdded  bool
}

// startTray 创建托盘图标，并把主窗口的关闭按钮改成「隐藏」。
// silentStart 为 true（如开机自启 -hidden）时静默收进托盘，不弹首次隐藏气泡。
//
// 失败时保持原行为（关窗口就退出），不会让用户点了 X 之后程序还在却找不到入口。
func startTray(owner uintptr, silentStart bool) error {
	if owner == 0 {
		return fmt.Errorf("主窗口句柄为空")
	}

	t := &trayState{owner: owner, hiddenTip: silentStart}
	t.trayProc = syscall.NewCallback(t.trayWindowProc)
	t.ownerProc = syscall.NewCallback(t.ownerWindowProc)

	hinst, _, _ := procGetModuleHandleW.Call(0)
	if hinst == 0 {
		return fmt.Errorf("GetModuleHandle 失败")
	}

	cls, err := syscall.UTF16PtrFromString(trayClassName)
	if err != nil {
		return err
	}
	class := wndClassEx{
		Size:      uint32(unsafe.Sizeof(wndClassEx{})),
		WndProc:   t.trayProc,
		Instance:  hinst,
		ClassName: cls,
	}
	// 返回值 0 只在重复注册时出现，本进程只会走一次，直接忽略。
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&class)))

	hwnd, _, callErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(cls)),
		0,
		0, // 无 WS_VISIBLE：创建即隐藏，只用来收消息
		0, 0, 0, 0,
		0, 0, hinst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("创建托盘窗口失败: %v", callErr)
	}
	t.hwnd = hwnd

	t.icon = loadAppIcon()
	t.nid = &notifyIconData{
		Size:            uint32(unsafe.Sizeof(notifyIconData{})),
		Wnd:             t.hwnd,
		ID:              1,
		Flags:           niMessage | niIcon | niTip,
		CallbackMessage: trayMessage,
		Icon:            t.icon,
	}
	putUTF16(t.nid.Tip[:], trayTipText)
	if !t.addIcon() {
		return fmt.Errorf("Shell_NotifyIcon 添加图标失败")
	}

	// Explorer 重启后托盘会被清空，收到这个广播消息时重新挂上。
	if name, e := syscall.UTF16PtrFromString("TaskbarCreated"); e == nil {
		r, _, _ := procRegisterWindowMsg.Call(uintptr(unsafe.Pointer(name)))
		t.taskbarMsg = uint32(r)
	}

	old, _, _ := procSetWindowLongPtr.Call(owner, gwlpWndProc, t.ownerProc)
	if old == 0 {
		t.removeIcon()
		return fmt.Errorf("替换窗口过程失败")
	}
	t.oldProc = old

	activeTray = t
	fmt.Fprintln(os.Stderr, "托盘图标已就绪：关闭窗口将隐藏到托盘，共享继续运行")
	return nil
}

// addIcon 挂上托盘图标；重复调用等价于刷新。
func (t *trayState) addIcon() bool {
	r, _, _ := procShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(t.nid)))
	if r == 0 {
		return false
	}
	t.iconAdded = true
	return true
}

// removeIcon 摘掉托盘图标。退出前一定要调，否则会在托盘里留一个死图标，
// 要等鼠标扫过才消失。
func (t *trayState) removeIcon() {
	if t == nil || t.nid == nil {
		return
	}
	_, _, _ = procShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(t.nid)))
	t.iconAdded = false
}

// show 把主窗口从托盘里叫回来。
func (t *trayState) show() {
	// SW_SHOW 负责「被隐藏」的情况，SW_RESTORE 负责「被最小化」的情况，
	// 两个都调一次，省得判断窗口当前状态。
	_, _, _ = procShowWindow.Call(t.owner, swShow)
	r, _, _ := procIsIconic.Call(t.owner)
	if r != 0 {
		_, _, _ = procShowWindow.Call(t.owner, swRestore)
	}
	_, _, _ = procSetForeground.Call(t.owner)
}

// hide 收起主窗口，只留托盘图标。
func (t *trayState) hide() {
	_, _, _ = procShowWindow.Call(t.owner, swHide)
	if t.hiddenTip {
		return
	}
	t.hiddenTip = true
	// 第一次隐藏给个气泡提示：否则用户会以为程序被关掉了，
	// 反复双击图标又「没反应」（其实窗口已经在托盘里）。
	t.balloon("已收进托盘", "双击托盘图标打开界面，右键可退出。")
}

// requestHideToTray 线程安全地请求 UI 线程把主窗口收进托盘。
func requestHideToTray() {
	if activeTray != nil && activeTray.hwnd != 0 {
		_, _, _ = procPostMessageW.Call(activeTray.hwnd, trayHideMsg, 0, 0)
	}
}

// balloon 弹一个托盘气泡提示。
func (t *trayState) balloon(title, text string) {
	if t.nid == nil {
		return
	}
	t.nid.Flags |= niInfo
	t.nid.InfoFlags = niifInfo
	t.nid.TimeoutOrVersion = 5000
	putUTF16(t.nid.InfoTitle[:], title)
	putUTF16(t.nid.Info[:], text)
	_, _, _ = procShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(t.nid)))
	// 气泡是一次性的：留着 NIF_INFO 会让后续每次 modify 都重复弹。
	t.nid.Flags &^= niInfo
	putUTF16(t.nid.InfoTitle[:], "")
	putUTF16(t.nid.Info[:], "")
}

// quit 真正退出：先摘图标，再放行 WM_CLOSE，走原来的销毁流程。
func (t *trayState) quit() {
	t.quitting = true
	t.removeIcon()
	_, _, _ = procPostMessageW.Call(t.owner, wmClose, 0, 0)
}

// menu 弹出右键菜单。
func (t *trayState) menu() {
	pt := winPoint{}
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	hmenu, _, _ := procCreatePopupMenu.Call()
	if hmenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hmenu)

	t.item(hmenu, mfString, cmdShow, "显示主界面")
	visible := false
	if r, _, _ := procIsWindowVisible.Call(t.owner); r != 0 {
		visible = true
	}
	if visible {
		t.item(hmenu, mfString, cmdHide, "隐藏到托盘")
	} else {
		t.item(hmenu, mfString|mfGrayed, cmdHide, "隐藏到托盘")
	}
	_, _, _ = procAppendMenuW.Call(hmenu, mfSeparator, 0, 0)
	t.item(hmenu, mfString, cmdExit, "退出（停止共享）")
	_, _, _ = procSetMenuDefault.Call(hmenu, cmdShow, 0)

	// 不先抢前台，菜单点了别处不会消失（Win32 的经典坑）。
	_, _, _ = procSetForeground.Call(t.hwnd)
	r, _, _ := procTrackPopupMenu.Call(
		hmenu,
		tpmRightBtn|tpmLeftAlign|tpmNoNotify|tpmReturnCmd,
		uintptr(pt.X), uintptr(pt.Y),
		0, t.hwnd, 0,
	)
	// 这一下也是必须的：菜单关掉后窗口要收到一条消息才会把焦点交还。
	_, _, _ = procPostMessageW.Call(t.hwnd, wmNull, 0, 0)

	switch uint32(r) {
	case cmdShow:
		t.show()
	case cmdHide:
		t.hide()
	case cmdExit:
		t.quit()
	}
}

// item 往菜单里加一条。
func (t *trayState) item(hmenu, flags, id uintptr, text string) {
	label, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	_, _, _ = procAppendMenuW.Call(hmenu, flags, id, uintptr(unsafe.Pointer(label)))
}

// ownerWindowProc 取代 WebView2 窗口的窗口过程，只改 WM_CLOSE 的行为。
func (t *trayState) ownerWindowProc(hwnd, msg, wp, lp uintptr) uintptr {
	if msg == wmClose {
		if !t.quitting {
			t.hide()
			return 0
		}
	}
	r, _, _ := procCallWindowProc.Call(t.oldProc, hwnd, msg, wp, lp)
	return r
}

// trayWindowProc 是隐藏窗口的窗口过程，收托盘图标的鼠标事件与菜单结果。
func (t *trayState) trayWindowProc(hwnd, msg, wp, lp uintptr) uintptr {
	if t.taskbarMsg != 0 && uint32(msg) == t.taskbarMsg {
		t.addIcon()
		return 0
	}

	switch msg {
	case trayMessage:
		switch lp {
		case wmLButtonUp, wmLButtonDblClk:
			t.show()
		case wmRButtonUp, wmContextMenu:
			t.menu()
		}
		return 0
	case trayHideMsg:
		t.hide()
		return 0
	case wmClose:
		t.quit()
		return 0
	}

	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wp, lp)
	return r
}

// loadAppIcon 取 exe 里嵌的那份图标，避免再塞一个一模一样的小 ico。
//
// 取不到就退回系统默认应用图标——宁可难看，也不能让托盘图标是空白。
func loadAppIcon() uintptr {
	if exe, err := os.Executable(); err == nil {
		if p, e := syscall.UTF16PtrFromString(exe); e == nil {
			var small uintptr
			r, _, _ := procExtractIconEx.Call(
				uintptr(unsafe.Pointer(p)), 0,
				0, uintptr(unsafe.Pointer(&small)), 1,
			)
			if r > 0 && small != 0 {
				return small
			}
		}
	}
	const idiApplication = 32512
	r, _, _ := procLoadIconW.Call(0, idiApplication)
	return r
}

// putUTF16 把字符串写进定长 UTF-16 缓冲区，超长就截断并补 0。
func putUTF16(dst []uint16, s string) {
	src, err := syscall.UTF16FromString(s)
	if err != nil {
		src = []uint16{0}
	}
	if len(src) > len(dst) {
		src = src[:len(dst)]
		src[len(src)-1] = 0
	}
	for i := range dst {
		dst[i] = 0
	}
	copy(dst, src)
}
