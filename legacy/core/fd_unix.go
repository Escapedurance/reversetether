//go:build android || linux || darwin

package core

import "golang.org/x/sys/unix"

// dupFD 接管调用方交出的 tun 描述符。
//
// Android 的 VpnService fd 不能 dup 后再读：dup 出来的副本只能读到
// 建立瞬间队列里已有的包，之后内核再写入的新包不会唤醒它，表现是
// 读一次就永久阻塞（/proc/net/dev 里 TX 一直涨、RX 恒为 0）。
// Kotlin 侧用 ParcelFileDescriptor.detachFd() 交出所有权，这里直接使用。
func dupFD(fd int) (int, error) {
	unix.CloseOnExec(fd)
	return fd, nil
}

func closeFD(fd int) error {
	return unix.Close(fd)
}

// readFD 直接调用 read(2)，不经过 Go 的 netpoll。
//
// tun 设备必须这样读：os.File 会把 fd 注册进 runtime 的 epoll，
// 而 tun 在 Android 上并不总能正确触发事件，结果是 Read 永远不返回，
// 内核侧却持续往 tun 写包（/proc/net/dev 里 TX 涨、RX 恒为 0）。
func readFD(fd int, p []byte) (int, error) {
	for {
		n, err := unix.Read(fd, p)
		if err == unix.EINTR {
			continue
		}
		return n, err
	}
}

// writeFD 直接调用 write(2)，理由同 readFD。
func writeFD(fd int, p []byte) (int, error) {
	for {
		n, err := unix.Write(fd, p)
		if err == unix.EINTR {
			continue
		}
		return n, err
	}
}
