//go:build !android && !linux && !darwin

package devcore

import "errors"

// dupFD 在非 Unix 平台（即桌面 Windows）上不可用：本包只能在 Android 或
// 类 Unix 设备上运行，这里保留桩实现，纯粹是为了让 go build / go vet 在开发机上能通过。
func dupFD(fd int) (int, error) {
	return -1, errors.New("devcore: 当前平台不支持 tun fd，请在 Android 设备上运行")
}

func closeFD(fd int) error {
	return nil
}
