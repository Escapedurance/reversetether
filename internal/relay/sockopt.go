package relay

import "net"

// 隧道是「TCP over TCP」：手机应用的 TCP 跑在一条外层 TCP 上。
// 外层连接的窗口一旦偏小，内层 TCP 的一次丢包就会被放大成整条流的停顿，
// 实测表现就是「能连上、但只有几十 KB/s」。
//
// 这两个值覆盖 500 ms RTT 下约 8 MB/s 的带宽时延积，足够让外层连接
// 不再是瓶颈。Windows 上显式设置 SO_RCVBUF 会关闭该连接的自动调优，
// 因此这里给的是固定上限，不是「建议值」——给小了反而更慢。
const (
	tcpReadBuffer  = 4 << 20
	tcpWriteBuffer = 4 << 20
)

// tuneConn 放大连接的收发缓冲。
//
// 失败不影响功能：部分平台或非 TCP 连接不支持setsockopt，忽略即可。
// 包装类型（如走上游代理时的 bufferedConn）会逐层拆到真正的 TCPConn。
func tuneConn(c net.Conn) {
	for {
		switch t := c.(type) {
		case *net.TCPConn:
			_ = t.SetNoDelay(true)
			_ = t.SetReadBuffer(tcpReadBuffer)
			_ = t.SetWriteBuffer(tcpWriteBuffer)
			return
		case *bufferedConn:
			c = t.Conn
		default:
			return
		}
	}
}
