package app

import (
	"net"
	"time"

	"github.com/Escapedurance/reversetether/internal/adb"
)

// device 是编排层真正用到的 adb 能力。
//
// 之所以在这里再定义一层接口，而不是让 app 直接依赖 *adb.Client：
// *adb.Client 的每个方法都会起一个 adb 进程，或者去改手机上的真实设置。
// 只要编排层攥着具体类型，Start / Stop 这两条最容易出错的路径就没法写
// 单测——而历史缺陷（残留系统代理、端口反转没拆、会话重复启动）恰好全在
// 这两条路径上，只能靠真机复现。
//
// 接口只列出 app 实际调用的方法，不追求覆盖 Client 全集：宽接口的假实现
// 要写一堆没人用的桩，反而让测试变脆。
type device interface {
	// 设备身份与枚举。
	Serial() string
	Select() error
	// Devices 返回设备列表与枚举本身的错误。
	//
	// 错误非空表示「没问到」（adb 服务端卡死、命令超时），
	// 与「问到了但确实没有设备」是两回事：前者要重启 adb 服务端，
	// 后者只需要等用户插线。
	Devices() ([]adb.Device, error)
	Snapshot() adb.DeviceSnapshot

	// 连接与等待。
	WaitForDevice(seconds int, onStep func(string)) error

	// 设备内执行。
	Shell(args ...string) (string, error)
	Push(local, remote string) error
	Chmod(remote string, mode string) error
	HasRoot() bool
	ClearRootCache()
	StartRootBackground(command, logFile string) (string, error)
	RootProcessRunning(name string) bool
	CleanupRootRoutes(tunName string)
	Prop(name string) string

	// 端口反转。
	Reverse(port int) error
	HasReverse(port int) bool
	RemoveReverse(port int)

	// 系统代理。
	SetGlobalProxy(host string, port int) error
	GlobalProxy() string
	GlobalProxyChecked() (string, bool)
	ClearGlobalProxy()

	// 手机端 App。
	HasPackage(pkg string) bool
	InstallAPK(localPath string) error
	LaunchTetherApp(pkg string, port int, dns string) (string, error)
	APKRunning(pkg string) bool
	ForceStopPackage(pkg string)
	ForceStopPackageChecked(pkg string) error
	APKTunnelUp(pkg string) bool
	KillRoot(pattern string)

	// 网络可达性。
	HasDefaultNetwork() bool
	HasPhysicalNetwork() bool
	CanReachHostPort(port int) bool
}

// deviceOpener 按序列号建立一个设备连接。
type deviceOpener func(serial string) (device, error)

// openRealDevice 是生产环境使用的实现，直接落到 adb 命令行。
func openRealDevice(serial string) (device, error) {
	c, err := adb.New(serial)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// probeTCP 判断本机某个地址是否有人监听。
//
// 用于「手机上残留的代理端口其实还有另一个实例在服务」这个判定：
// 只要本机还连得上，就说明那个代理是活的，不能当残留清掉。
func probeTCP(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
