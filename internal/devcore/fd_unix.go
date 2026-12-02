//go:build android || linux || darwin

package devcore

import "golang.org/x/sys/unix"

// dupFD 复制一份 tun 文件描述符，并标记 close-on-exec 防止泄漏到子进程。
func dupFD(fd int) (int, error) {
	nfd, err := unix.Dup(fd)
	if err != nil {
		return -1, err
	}
	unix.CloseOnExec(nfd)
	return nfd, nil
}

func closeFD(fd int) error {
	return unix.Close(fd)
}
