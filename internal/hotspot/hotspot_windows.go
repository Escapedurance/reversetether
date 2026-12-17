//go:build windows

package hotspot

import (
	"fmt"
	"runtime"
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

	tetheringStateOn  = 1
	tetheringStateOff = 2
	stateSettleLimit  = 5 * time.Second
	statePollInterval = 100 * time.Millisecond
)

var (
	modCombase                  = windows.NewLazySystemDLL("combase.dll")
	procRoInitialize            = modCombase.NewProc("RoInitialize")
	procRoUninitialize          = modCombase.NewProc("RoUninitialize")
	procRoGetActivationFactory  = modCombase.NewProc("RoGetActivationFactory")
	procWindowsCreateString     = modCombase.NewProc("WindowsCreateString")
	procWindowsDeleteString     = modCombase.NewProc("WindowsDeleteString")
	procWindowsGetStringRawBuff = modCombase.NewProc("WindowsGetStringRawBuffer")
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
	vtbl *[16]uintptr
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
	// WindowsGetStringRawBuffer 返回的指针位于 Windows 堆内，不受 Go GC 移动；
	// 通过内存解释读取为 unsafe.Pointer 以满足 go vet 的 unsafeptr 规则。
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

// 轮询 IAsyncInfo 状态而非注册 COM 回调，避免在 Go 中维护跨线程回调对象与全局回调槽位。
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

func openTetheringManager() (mgr *comObj, unsupported string, err error) {
	netInfo, err := roActivate("Windows.Networking.Connectivity.NetworkInformation", &iidNetworkInformationStatics)
	if err != nil {
		return nil, "", err
	}
	defer netInfo.release()

	var profile *comObj
	hr, _, _ := syscallN(netInfo.vtbl[7], uintptr(unsafe.Pointer(netInfo)), uintptr(unsafe.Pointer(&profile)))
	if err := hresultErr("GetInternetConnectionProfile", hr); err != nil {
		return nil, "", err
	}
	if profile == nil {
		return nil, "当前没有可共享的联网连接", nil
	}
	defer profile.release()

	statics, err := roActivate("Windows.Networking.NetworkOperators.NetworkOperatorTetheringManager", &iidTetheringManagerStatics2)
	if err != nil {
		return nil, "", err
	}
	defer statics.release()

	var capVal uint32
	hr, _, _ = syscallN(statics.vtbl[6], uintptr(unsafe.Pointer(statics)), uintptr(unsafe.Pointer(profile)), uintptr(unsafe.Pointer(&capVal)))
	if err := hresultErr("GetTetheringCapabilityFromConnectionProfile", hr); err != nil {
		return nil, "", err
	}
	if capVal != 0 {
		return nil, "系统不允许共享：" + capabilityName(capVal), nil
	}

	hr, _, _ = syscallN(statics.vtbl[7], uintptr(unsafe.Pointer(statics)), uintptr(unsafe.Pointer(profile)), uintptr(unsafe.Pointer(&mgr)))
	if err := hresultErr("CreateFromConnectionProfile", hr); err != nil {
		return nil, "", err
	}
	return mgr, "", nil
}

func readStatus(mgr *comObj, errMsg string) (Status, error) {
	var maxClients, clients, opState uint32
	hr, _, _ := syscallN(mgr.vtbl[6], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&maxClients)))
	if err := hresultErr("get_MaxClientCount", hr); err != nil {
		return Status{}, err
	}
	hr, _, _ = syscallN(mgr.vtbl[7], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&clients)))
	if err := hresultErr("get_ClientCount", hr); err != nil {
		return Status{}, err
	}
	hr, _, _ = syscallN(mgr.vtbl[8], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&opState)))
	if err := hresultErr("get_TetheringOperationalState", hr); err != nil {
		return Status{}, err
	}

	var apCfg *comObj
	hr, _, _ = syscallN(mgr.vtbl[9], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&apCfg)))
	if err := hresultErr("GetCurrentAccessPointConfiguration", hr); err != nil {
		return Status{}, err
	}
	defer apCfg.release()

	var ssidHS hstring
	hr, _, _ = syscallN(apCfg.vtbl[6], uintptr(unsafe.Pointer(apCfg)), uintptr(unsafe.Pointer(&ssidHS)))
	if err := hresultErr("get_Ssid", hr); err != nil {
		return Status{}, err
	}
	defer ssidHS.delete()

	return Status{
		Supported:  true,
		Running:    opState == tetheringStateOn,
		SSID:       ssidHS.goString(),
		Clients:    int(clients),
		MaxClients: int(maxClients),
		Error:      errMsg,
	}, nil
}

func configureAP(mgr *comObj, cfg Config) error {
	var apCfg *comObj
	hr, _, _ := syscallN(mgr.vtbl[9], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&apCfg)))
	if err := hresultErr("GetCurrentAccessPointConfiguration", hr); err != nil {
		return err
	}
	defer apCfg.release()

	ssidHS, err := newHString(cfg.SSID)
	if err != nil {
		return err
	}
	defer ssidHS.delete()
	hr, _, _ = syscallN(apCfg.vtbl[7], uintptr(unsafe.Pointer(apCfg)), uintptr(ssidHS))
	if err := hresultErr("put_Ssid", hr); err != nil {
		return err
	}

	passHS, err := newHString(cfg.Password)
	if err != nil {
		return err
	}
	defer passHS.delete()
	hr, _, _ = syscallN(apCfg.vtbl[9], uintptr(unsafe.Pointer(apCfg)), uintptr(passHS))
	if err := hresultErr("put_Passphrase", hr); err != nil {
		return err
	}

	var action *comObj
	hr, _, _ = syscallN(mgr.vtbl[10], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(apCfg)), uintptr(unsafe.Pointer(&action)))
	if err := hresultErr("ConfigureAccessPointAsync", hr); err != nil {
		return err
	}
	defer action.release()

	closeAsync, err := waitAsync(action)
	if err != nil {
		return err
	}
	defer closeAsync()
	hr, _, _ = syscallN(action.vtbl[8], uintptr(unsafe.Pointer(action)))
	return hresultErr("ConfigureAccessPointAsync.GetResults", hr)
}

func runTetheringOp(mgr *comObj, slot int, label string) (string, error) {
	var asyncOp *comObj
	hr, _, _ := syscallN(mgr.vtbl[slot], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&asyncOp)))
	if err := hresultErr(label, hr); err != nil {
		return "", err
	}
	defer asyncOp.release()

	closeAsync, err := waitAsync(asyncOp)
	if err != nil {
		return "", err
	}
	defer closeAsync()

	var result *comObj
	hr, _, _ = syscallN(asyncOp.vtbl[8], uintptr(unsafe.Pointer(asyncOp)), uintptr(unsafe.Pointer(&result)))
	if err := hresultErr(label+".GetResults", hr); err != nil {
		return "", err
	}
	defer result.release()

	var opStatus uint32
	hr, _, _ = syscallN(result.vtbl[6], uintptr(unsafe.Pointer(result)), uintptr(unsafe.Pointer(&opStatus)))
	if err := hresultErr("OperationResult.Status", hr); err != nil {
		return "", err
	}
	if opStatus == 0 {
		return "", nil
	}

	var extraHS hstring
	_, _, _ = syscallN(result.vtbl[7], uintptr(unsafe.Pointer(result)), uintptr(unsafe.Pointer(&extraHS)))
	defer extraHS.delete()
	extra := extraHS.goString()
	if extra != "" {
		return fmt.Sprintf("%s失败：%s %s", label, operationStatusName(opStatus), extra), nil
	}
	return fmt.Sprintf("%s失败：%s", label, operationStatusName(opStatus)), nil
}

// ensureWiFiRadioOn 检查本机 Wi-Fi 无线电开关：若处于软件关闭状态则通过原生 WinRT Radio 接口自动打开，
// 返回 true 表示本次确实执行了打开操作，供调用方按需等待驱动就绪。
func ensureWiFiRadioOn() bool {
	statics, err := roActivate("Windows.Devices.Radios.Radio", &iidRadioStatics)
	if err != nil {
		return false
	}
	defer statics.release()

	var asyncOp *comObj
	hr, _, _ := syscallN(statics.vtbl[6], uintptr(unsafe.Pointer(statics)), uintptr(unsafe.Pointer(&asyncOp)))
	if int32(hr) < 0 || asyncOp == nil {
		return false
	}
	defer asyncOp.release()

	closeAsync, err := waitAsync(asyncOp)
	if err != nil {
		return false
	}
	defer closeAsync()

	var list *comObj
	hr, _, _ = syscallN(asyncOp.vtbl[8], uintptr(unsafe.Pointer(asyncOp)), uintptr(unsafe.Pointer(&list)))
	if int32(hr) < 0 || list == nil {
		return false
	}
	defer list.release()

	var count uint32
	hr, _, _ = syscallN(list.vtbl[7], uintptr(unsafe.Pointer(list)), uintptr(unsafe.Pointer(&count)))
	if int32(hr) < 0 {
		return false
	}

	turnedOn := false
	for i := uint32(0); i < count; i++ {
		var radio *comObj
		hr, _, _ = syscallN(list.vtbl[6], uintptr(unsafe.Pointer(list)), uintptr(i), uintptr(unsafe.Pointer(&radio)))
		if int32(hr) < 0 || radio == nil {
			continue
		}
		var kind, state uint32
		hrKind, _, _ := syscallN(radio.vtbl[11], uintptr(unsafe.Pointer(radio)), uintptr(unsafe.Pointer(&kind)))
		hrState, _, _ := syscallN(radio.vtbl[9], uintptr(unsafe.Pointer(radio)), uintptr(unsafe.Pointer(&state)))
		// RadioKind.WiFi = 1, RadioState.Off = 2, RadioState.On = 1
		if int32(hrKind) >= 0 && int32(hrState) >= 0 && kind == 1 && state == 2 {
			var setOp *comObj
			hrSet, _, _ := syscallN(radio.vtbl[6], uintptr(unsafe.Pointer(radio)), 1, uintptr(unsafe.Pointer(&setOp)))
			if int32(hrSet) >= 0 && setOp != nil {
				if closeSet, err := waitAsync(setOp); err == nil {
					var access uint32
					_, _, _ = syscallN(setOp.vtbl[8], uintptr(unsafe.Pointer(setOp)), uintptr(unsafe.Pointer(&access)))
					closeSet()
					if access == 1 {
						turnedOn = true
					}
				}
				setOp.release()
			}
		}
		radio.release()
	}
	if turnedOn {
		time.Sleep(1500 * time.Millisecond)
	}
	return turnedOn
}

func capabilityName(v uint32) string {
	switch v {
	case 0:
		return "允许共享"
	case 1:
		return "已被系统组策略禁用"
	case 2:
		return "无线网卡硬件不支持移动热点"
	case 3:
		return "被网络运营商策略限制"
	case 4:
		return "当前 Windows 版本不支持"
	case 5:
		return "缺少系统必需组件"
	case 6:
		return "未知原因被禁用"
	case 7:
		return "系统权限受限"
	default:
		return fmt.Sprintf("错误码(%d)", v)
	}
}

func operationStatusName(v uint32) string {
	switch v {
	case 0:
		return "成功"
	case 1:
		return "未知错误"
	case 2:
		return "移动宽带设备未开启"
	case 3:
		return "电脑的 Wi-Fi 开关未打开，请先打开系统 Wi-Fi 后重试"
	case 4:
		return "系统授权检查超时"
	case 5:
		return "系统授权检查失败"
	case 6:
		return "热点正在切换中，请稍候重试"
	case 7:
		return "蓝牙设备未开启"
	case 8:
		return "当前网络受限，无法共享"
	case 9:
		return "热点已处于开启状态"
	case 10:
		return "无线电受系统策略限制"
	case 11:
		return "无线频段冲突，请先断开当前 Wi-Fi 连接或切换频段"
	default:
		return fmt.Sprintf("错误码(%d)", v)
	}
}

func Query() (Status, error) {
	return withWinRT(func() (Status, error) {
		mgr, unsupported, err := openTetheringManager()
		if err != nil {
			return Status{}, err
		}
		if unsupported != "" {
			return Status{Supported: false, Error: unsupported}, nil
		}
		defer mgr.release()
		return readStatus(mgr, "")
	})
}

// StartTetheringAsync/StopTetheringAsync 返回 Success 后，网卡状态可能仍短暂处于 InTransition，
// 等其落定再读取状态，避免界面误判为未生效。
func waitOperationalState(mgr *comObj, want uint32) {
	deadline := time.Now().Add(stateSettleLimit)
	for time.Now().Before(deadline) {
		var opState uint32
		hr, _, _ := syscallN(mgr.vtbl[8], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&opState)))
		if int32(hr) < 0 || opState == want {
			return
		}
		time.Sleep(statePollInterval)
	}
}

func Start(cfg Config) (Status, error) {
	return withWinRT(func() (Status, error) {
		mgr, unsupported, err := openTetheringManager()
		if err != nil {
			return Status{}, err
		}
		if unsupported != "" {
			return Status{Supported: false, Error: unsupported}, nil
		}
		defer mgr.release()

		if cfg.SSID != "" && cfg.Password != "" {
			if err := configureAP(mgr, cfg); err != nil {
				return Status{}, err
			}
		}

		st, err := readStatus(mgr, "")
		if err != nil {
			return Status{}, err
		}
		if st.Running {
			return st, nil
		}

		wokeRadio := ensureWiFiRadioOn()

		errMsg, err := runTetheringOp(mgr, 11, "启动")
		if err != nil {
			return Status{}, err
		}
		if wokeRadio && errMsg != "" {
			// 刚自动唤醒 Wi-Fi 无线电时，驱动可能仍在初始化，稍等后重试一次。
			time.Sleep(1500 * time.Millisecond)
			errMsg, err = runTetheringOp(mgr, 11, "启动")
			if err != nil {
				return Status{}, err
			}
		}
		if errMsg == "" {
			waitOperationalState(mgr, tetheringStateOn)
		}
		st, err = readStatus(mgr, errMsg)
		if err != nil {
			return Status{}, err
		}
		if errMsg == "" && !st.Running {
			st.Error = "热点未能开启，请先确认电脑的 Wi-Fi 开关已打开"
		}
		return st, nil
	})
}

func Stop() (Status, error) {
	return withWinRT(func() (Status, error) {
		mgr, unsupported, err := openTetheringManager()
		if err != nil {
			return Status{}, err
		}
		if unsupported != "" {
			return Status{Supported: false, Error: unsupported}, nil
		}
		defer mgr.release()

		st, err := readStatus(mgr, "")
		if err != nil {
			return Status{}, err
		}
		if !st.Running {
			return st, nil
		}

		errMsg, err := runTetheringOp(mgr, 12, "关闭")
		if err != nil {
			return Status{}, err
		}
		if errMsg == "" {
			waitOperationalState(mgr, tetheringStateOff)
		}
		return readStatus(mgr, errMsg)
	})
}
