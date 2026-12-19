//go:build windows

package hotspot

import (
	"net"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// Windows SDK wlanapi.h 常量与结构定义（严格对齐 64/32 位 ABI）。
const (
	wlanClientVersion2 = 2

	// WLAN_INTF_OPCODE（wlanapi.h）
	wlanIntfOpcodeAutoconfEnabled       = 1
	wlanIntfOpcodeBackgroundScanEnabled = 2
	wlanIntfOpcodeMediaStreamingMode    = 3

	// WLAN_INTERFACE_STATE（wlanapi.h）
	wlanInterfaceStateConnected = 1
)

var (
	modWlanapi             = windows.NewLazySystemDLL("wlanapi.dll")
	procWlanOpenHandle     = modWlanapi.NewProc("WlanOpenHandle")
	procWlanCloseHandle    = modWlanapi.NewProc("WlanCloseHandle")
	procWlanEnumInterfaces = modWlanapi.NewProc("WlanEnumInterfaces")
	procWlanSetInterface   = modWlanapi.NewProc("WlanSetInterface")
	procWlanFreeMemory     = modWlanapi.NewProc("WlanFreeMemory")
)

// wlanInterfaceInfo 严格对应 Windows SDK wlanapi.h 的 WLAN_INTERFACE_INFO（532 字节）。
type wlanInterfaceInfo struct {
	InterfaceGuid           windows.GUID
	strInterfaceDescription [256]uint16
	isState                 uint32
}

// wlanInterfaceInfoList 对应 WLAN_INTERFACE_INFO_LIST 头部（8 字节后紧跟变长数组）。
type wlanInterfaceInfoList struct {
	dwNumberOfItems uint32
	dwIndex         uint32
}

type wlanPerfSession struct {
	mu                 sync.Mutex
	active             bool
	handle             windows.Handle
	streamingGUIDs     []windows.GUID
	bgScanDisabledGUID []windows.GUID
}

var globalWLANPerf = &wlanPerfSession{}

// optimizeWLANForHotspot 通过原生 wlanapi.dll 在热点广播期间执行零闪断无线性能调优：
//  1. 对所有物理 WLAN 接口开启 Media Streaming Mode（wlan_intf_opcode_media_streaming_mode=TRUE），
//     提示驱动（尤其是 Realtek RTL8852AE 等）退出 Leisure Power Save / U-APSD 省电休眠，
//     避免单射频 SoftAP 上下行吞吐被压低到几十 KB/s；
//  2. 对处于已连接状态的物理 WLAN 接口暂停后台周期性全信道扫描（background_scan_enabled=FALSE），
//     避免单射频无线网卡频繁切离热点信道引发高丢包与 TCP 窗口塌缩。
//
// 注意：Windows 对 media_streaming_mode 按 WlanOpenHandle 句柄做引用计数，
// 必须在整个热点运行期间保持句柄打开，停止热点时再调用 restoreWLANAfterHotspot 还原并关闭。
func optimizeWLANForHotspot() {
	if err := procWlanOpenHandle.Find(); err != nil {
		return
	}
	if err := procWlanEnumInterfaces.Find(); err != nil {
		return
	}
	if err := procWlanSetInterface.Find(); err != nil {
		return
	}

	globalWLANPerf.mu.Lock()
	if globalWLANPerf.active && globalWLANPerf.handle != 0 {
		globalWLANPerf.mu.Unlock()
		return
	}
	globalWLANPerf.mu.Unlock()

	var negotiated uint32
	var handle windows.Handle
	ret, _, _ := procWlanOpenHandle.Call(
		wlanClientVersion2,
		0,
		uintptr(unsafe.Pointer(&negotiated)),
		uintptr(unsafe.Pointer(&handle)),
	)
	if ret != 0 || handle == 0 {
		return
	}

	var list *wlanInterfaceInfoList
	ret, _, _ = procWlanEnumInterfaces.Call(
		uintptr(handle),
		0,
		uintptr(unsafe.Pointer(&list)),
	)
	if ret != 0 || list == nil {
		_, _, _ = procWlanCloseHandle.Call(uintptr(handle), 0)
		return
	}

	count := list.dwNumberOfItems
	if count > 32 {
		count = 32
	}
	base := unsafe.Add(unsafe.Pointer(list), unsafe.Sizeof(wlanInterfaceInfoList{}))
	items := unsafe.Slice((*wlanInterfaceInfo)(base), count)

	var streaming []windows.GUID
	var bgDisabled []windows.GUID

	valTrue := uint32(1)
	valFalse := uint32(0)

	for i := range items {
		guid := items[i].InterfaceGuid

		// 1. 开启 Media Streaming Mode（对所有物理 WLAN 接口均有效，零驱动重置）。
		r1, _, _ := procWlanSetInterface.Call(
			uintptr(handle),
			uintptr(unsafe.Pointer(&guid)),
			wlanIntfOpcodeMediaStreamingMode,
			4,
			uintptr(unsafe.Pointer(&valTrue)),
			0,
		)
		if r1 == 0 {
			streaming = append(streaming, guid)
		}

		// 2. 尝试关闭后台周期性扫描（接口已连接时生效；断开态若驱动拒绝则返回非 0，安全忽略）。
		r2, _, _ := procWlanSetInterface.Call(
			uintptr(handle),
			uintptr(unsafe.Pointer(&guid)),
			wlanIntfOpcodeBackgroundScanEnabled,
			4,
			uintptr(unsafe.Pointer(&valFalse)),
			0,
		)
		if r2 == 0 {
			bgDisabled = append(bgDisabled, guid)
		}
	}

	if procWlanFreeMemory.Find() == nil {
		_, _, _ = procWlanFreeMemory.Call(uintptr(unsafe.Pointer(list)))
	}

	if len(streaming) == 0 && len(bgDisabled) == 0 {
		_, _, _ = procWlanCloseHandle.Call(uintptr(handle), 0)
		return
	}

	globalWLANPerf.mu.Lock()
	oldHandle := globalWLANPerf.handle
	globalWLANPerf.active = true
	globalWLANPerf.handle = handle
	globalWLANPerf.streamingGUIDs = streaming
	globalWLANPerf.bgScanDisabledGUID = bgDisabled
	globalWLANPerf.mu.Unlock()

	if oldHandle != 0 && oldHandle != handle {
		_, _, _ = procWlanCloseHandle.Call(uintptr(oldHandle), 0)
	}
}

// restoreWLANAfterHotspot 无损恢复热点期间关闭的后台扫描与 Media Streaming Mode，并释放 wlanapi 句柄。
func restoreWLANAfterHotspot() {
	globalWLANPerf.mu.Lock()
	active := globalWLANPerf.active
	handle := globalWLANPerf.handle
	streaming := globalWLANPerf.streamingGUIDs
	bgDisabled := globalWLANPerf.bgScanDisabledGUID
	globalWLANPerf.active = false
	globalWLANPerf.handle = 0
	globalWLANPerf.streamingGUIDs = nil
	globalWLANPerf.bgScanDisabledGUID = nil
	globalWLANPerf.mu.Unlock()

	if !active || handle == 0 {
		return
	}

	if procWlanSetInterface.Find() == nil {
		valFalse := uint32(0)
		valTrue := uint32(1)
		for i := range streaming {
			g := streaming[i]
			_, _, _ = procWlanSetInterface.Call(
				uintptr(handle),
				uintptr(unsafe.Pointer(&g)),
				wlanIntfOpcodeMediaStreamingMode,
				4,
				uintptr(unsafe.Pointer(&valFalse)),
				0,
			)
		}
		for i := range bgDisabled {
			g := bgDisabled[i]
			_, _, _ = procWlanSetInterface.Call(
				uintptr(handle),
				uintptr(unsafe.Pointer(&g)),
				wlanIntfOpcodeBackgroundScanEnabled,
				4,
				uintptr(unsafe.Pointer(&valTrue)),
				0,
			)
		}
	}

	if procWlanCloseHandle.Find() == nil {
		_, _, _ = procWlanCloseHandle.Call(uintptr(handle), 0)
	}
}

// isConflictingHotspotIP 判断虚拟网卡上某个 IPv4 是否属于与当前网关冲突的旧热点网段（如 SharedAccess 残留的 192.168.137.1）。
func isConflictingHotspotIP(ipStr, keepGW string) bool {
	ipStr = strings.TrimSpace(ipStr)
	keepGW = strings.TrimSpace(keepGW)
	if ipStr == "" || ipStr == keepGW {
		return false
	}
	ip := net.ParseIP(ipStr).To4()
	if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	// 重点清理 Windows ICS (192.168.137.x) 及旧自研网段 (192.168.173.x) 的残留网关 IP。
	return strings.HasPrefix(ipStr, "192.168.137.") || strings.HasPrefix(ipStr, "192.168.173.")
}

// removeConflictingAdapterIPs 清除热点虚拟网卡上与 keepGW 冲突的残留热点网段 IPv4，
// 防止虚拟网卡同时挂载 192.168.137.1 与 192.168.173.1 导致双网段路由与 DHCP 抢答冲突。
func removeConflictingAdapterIPs(ifIndex uint32, keepGW string) int {
	if !IsAdmin() || ifIndex == 0 || strings.TrimSpace(keepGW) == "" {
		return 0
	}
	removed := 0
	for _, a := range listWindowsAdapters() {
		if a.ifIndex != ifIndex {
			continue
		}
		for _, ipStr := range a.ipv4s {
			if isConflictingHotspotIP(ipStr, keepGW) {
				removeInterfaceStaticIPv4(ifIndex, ipStr)
				removed++
			}
		}
		break
	}
	return removed
}

// stopConflictingSharedAccessService 在启用自研 WinNAT 虚拟路由时停止冲突的 Windows SharedAccess (ICS) 服务。
//
// 实测当 SharedAccess 与自研 WinNAT 同时运行时：
//   - SharedAccess 会在虚拟网卡占住 192.168.137.1/24 与 UDP 67，与自研 DHCP 192.168.173.1:67 同时抢答；
//   - 内核 ipnat.sys (ICS) 与 winnat.sys (WinNAT) 同时挂载在同一虚拟网卡，引发严重丢包、速率跌至几十 KB/s 与每 120 秒重连。
//
// 若用户当前正在使用有线网口共享（Wired ICS），则跳过停止服务以免中断有线共享。
func stopConflictingSharedAccessService() bool {
	if !IsAdmin() {
		return false
	}
	if wired, _ := queryWiredState(); wired.Running {
		return false
	}

	m, err := mgr.Connect()
	if err != nil {
		return false
	}
	defer m.Disconnect()

	s, err := m.OpenService("SharedAccess")
	if err != nil {
		return false
	}
	defer s.Close()

	st, err := s.Query()
	if err != nil || st.State == svc.Stopped {
		return false
	}
	if _, err := s.Control(svc.Stop); err != nil {
		// 服务可能已在停止中，仍等待其收尾。
		if errno, ok := err.(syscall.Errno); ok && errno == 1062 { // ERROR_SERVICE_NOT_ACTIVE
			return false
		}
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if cur, qErr := s.Query(); qErr == nil && cur.State == svc.Stopped {
			return true
		}
		time.Sleep(150 * time.Millisecond)
	}
	return true
}

// isolateConflictingICS 在自研虚拟路由接管热点虚拟网卡前，统一清理冲突的 SharedAccess 服务与残留 192.168.137.x 地址。
func isolateConflictingICS(hotspotIfIndex uint32, keepGW string) {
	if !IsAdmin() {
		return
	}
	stopConflictingSharedAccessService()
	removeConflictingAdapterIPs(hotspotIfIndex, keepGW)
}
