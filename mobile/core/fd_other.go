//go:build !android && !linux && !darwin

package core

import "errors"

// dupFD 在非 Unix 平台（即桌面 Windows）上不可用：本包只能在 Android 上运行，
// 这里保留桩实现，纯粹是为了让 go build / go vet 在开发机上能通过。
func dupFD(fd int) (int, error) {
	return -1, errors.New("core: 当前平台不支持以 tun fd 启动，请在 Android 设备上运行")
}

func closeFD(fd int) error {
	return nil
}

func readFD(fd int, p []byte) (int, error) {
	return 0, errors.New("core: 当前平台不支持 tun 读取")
}

func writeFD(fd int, p []byte) (int, error) {
	return 0, errors.New("core: 当前平台不支持 tun 写入")
}
