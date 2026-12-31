//go:build windows

package app

import (
	"encoding/binary"
	"net"
	"path/filepath"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	modIPHlpAPI             = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = modIPHlpAPI.NewProc("GetExtendedTcpTable")
)

const (
	afInet                 = 2
	afInet6                = 23
	tcpTableOwnerPIDListen = 3
)

type mibTCPRowOwnerPID struct {
	State      uint32
	LocalAddr  uint32
	LocalPort  uint32
	RemoteAddr uint32
	RemotePort uint32
	OwningPID  uint32
}

type mibTCP6RowOwnerPID struct {
	LocalAddr     [16]byte
	LocalScopeID  uint32
	LocalPort     uint32
	RemoteAddr    [16]byte
	RemoteScopeID uint32
	RemotePort    uint32
	State         uint32
	OwningPID     uint32
}

// detectSystemProxies 读取 Windows 系统代理中的本机回环地址。
// active 为当前已启用（ProxyEnable=1）的系统代理；
// remembered 为 ProxyEnable=0 时仍保留的历史 ProxyServer（常见于代理切换至 TUN 模式后）。
func detectSystemProxies() (active, remembered string) {
	k, err := registry.OpenKey(
		registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`,
		registry.QUERY_VALUE,
	)
	if err != nil {
		return "", ""
	}
	defer k.Close()

	server, _, err := k.GetStringValue("ProxyServer")
	if err != nil {
		return "", ""
	}
	parsed := parseSystemProxyAddr(server)
	if parsed == "" {
		return "", ""
	}

	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err == nil && enabled != 0 {
		return parsed, ""
	}
	return "", parsed
}

// listLocalTCPListeners 通过 GetExtendedTcpTable 枚举本机回环或通配地址上的 TCP 监听端口及所属进程名。
func listLocalTCPListeners() []localListener {
	var out []localListener
	pidNames := make(map[uint32]string)
	lookupPID := func(pid uint32) string {
		if pid == 0 {
			return ""
		}
		if name, ok := pidNames[pid]; ok {
			return name
		}
		name := processBaseName(pid)
		pidNames[pid] = name
		return name
	}

	if buf := queryExtendedTCPTable(afInet); len(buf) >= 4 {
		n := int(binary.LittleEndian.Uint32(buf[:4]))
		rowSize := int(unsafe.Sizeof(mibTCPRowOwnerPID{}))
		for i := 0; i < n && 4+(i+1)*rowSize <= len(buf); i++ {
			row := (*mibTCPRowOwnerPID)(unsafe.Pointer(&buf[4+i*rowSize]))
			// 仅采集 0.0.0.0（通配监听）或 127.x.x.x（本机回环）
			if row.LocalAddr != 0 && byte(row.LocalAddr&0xff) != 127 {
				continue
			}
			port := netOrderPort(row.LocalPort)
			if port == 0 {
				continue
			}
			out = append(out, localListener{
				Addr:    net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))),
				Port:    port,
				Process: lookupPID(row.OwningPID),
			})
		}
	}

	if buf := queryExtendedTCPTable(afInet6); len(buf) >= 4 {
		n := int(binary.LittleEndian.Uint32(buf[:4]))
		rowSize := int(unsafe.Sizeof(mibTCP6RowOwnerPID{}))
		for i := 0; i < n && 4+(i+1)*rowSize <= len(buf); i++ {
			row := (*mibTCP6RowOwnerPID)(unsafe.Pointer(&buf[4+i*rowSize]))
			ip := net.IP(row.LocalAddr[:])
			if !ip.IsUnspecified() && !ip.IsLoopback() {
				continue
			}
			port := netOrderPort(row.LocalPort)
			if port == 0 {
				continue
			}
			out = append(out, localListener{
				Addr:    net.JoinHostPort("::1", strconv.Itoa(int(port))),
				Port:    port,
				Process: lookupPID(row.OwningPID),
			})
		}
	}

	return out
}

func queryExtendedTCPTable(family uint32) []byte {
	var size uint32
	r, _, _ := procGetExtendedTcpTable.Call(
		0,
		uintptr(unsafe.Pointer(&size)),
		0,
		uintptr(family),
		tcpTableOwnerPIDListen,
		0,
	)
	if r != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) || size == 0 {
		return nil
	}
	// 预留少量余量防止两次调用之间新增监听端口导致二次失败。
	size += 4096
	buf := make([]byte, size)
	r, _, _ = procGetExtendedTcpTable.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
		0,
		uintptr(family),
		tcpTableOwnerPIDListen,
		0,
	)
	if r != 0 {
		return nil
	}
	if int(size) <= len(buf) {
		return buf[:size]
	}
	return buf
}

func netOrderPort(raw uint32) uint16 {
	return uint16((raw&0xff)<<8 | (raw>>8)&0xff)
}

func processBaseName(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(h) }()

	var buf [windows.MAX_PATH]uint16
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil || n == 0 {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(buf[:n]))
}
