//go:build windows

package hotspot

import (
	"fmt"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	icsSharingTypePublic  = 0
	icsSharingTypePrivate = 1

	vtUnknown  = 13
	vtDispatch = 9
)

var (
	clsidNetSharingManager = windows.GUID{
		Data1: 0x5C63C1AD, Data2: 0x3956, Data3: 0x4FF8,
		Data4: [8]byte{0x84, 0x86, 0x40, 0x03, 0x47, 0x58, 0x31, 0x5B},
	}
	iidNetSharingManager = windows.GUID{
		Data1: 0xC08956B7, Data2: 0x1CD3, Data3: 0x11D1,
		Data4: [8]byte{0xB1, 0xC5, 0x00, 0x80, 0x5F, 0xC1, 0x27, 0x0E},
	}
	iidNetConnection = windows.GUID{
		Data1: 0xC08956A1, Data2: 0x1CD3, Data3: 0x11D1,
		Data4: [8]byte{0xB1, 0xC5, 0x00, 0x80, 0x5F, 0xC1, 0x27, 0x0E},
	}
	iidEnumVARIANT = windows.GUID{
		Data1: 0x00020404, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
)

// comVariant 匹配 Windows COM VARIANT 布局（64 位 24 字节 / 32 位 16 字节）。
type comVariant struct {
	vt   uint16
	r1   uint16
	r2   uint16
	r3   uint16
	val  uintptr
	val2 uintptr
}

var (
	wiredMu           sync.Mutex
	ownedWiredPublic  string
	ownedWiredPrivate string
)

type icsConn struct {
	conn    *comObj
	adapter WiredAdapter
}

func enumerateICSConnections(mgr *comObj) ([]icsConn, error) {
	var coll *comObj
	// INetSharingManager::get_EnumEveryConnection = slot 11
	hr, _, _ := syscallN(mgr.vtbl[11], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&coll)))
	if err := hresultErr("get_EnumEveryConnection", hr); err != nil {
		return nil, err
	}
	defer coll.release()

	var unk *comObj
	// INetSharingEveryConnectionCollection::get__NewEnum = slot 7
	hr, _, _ = syscallN(coll.vtbl[7], uintptr(unsafe.Pointer(coll)), uintptr(unsafe.Pointer(&unk)))
	if err := hresultErr("get__NewEnum", hr); err != nil {
		return nil, err
	}
	defer unk.release()

	enumVar, err := unk.queryInterface(&iidEnumVARIANT)
	if err != nil {
		return nil, err
	}
	defer enumVar.release()

	var list []icsConn
	for {
		var v comVariant
		var fetched uint32
		// IEnumVARIANT::Next = slot 3
		hr, _, _ := syscallN(enumVar.vtbl[3], uintptr(unsafe.Pointer(enumVar)), 1, uintptr(unsafe.Pointer(&v)), uintptr(unsafe.Pointer(&fetched)))
		if hr != 0 || fetched == 0 {
			_, _, _ = procVariantClear.Call(uintptr(unsafe.Pointer(&v)))
			break
		}
		var conn *comObj
		if (v.vt == vtUnknown || v.vt == vtDispatch) && v.val != 0 {
			obj := (*comObj)(*(*unsafe.Pointer)(unsafe.Pointer(&v.val)))
			if c, qErr := obj.queryInterface(&iidNetConnection); qErr == nil && c != nil {
				conn = c
			}
		}
		_, _, _ = procVariantClear.Call(uintptr(unsafe.Pointer(&v)))
		if conn == nil {
			continue
		}

		adapter, ok := inspectICSConnection(mgr, conn)
		if !ok {
			conn.release()
			continue
		}
		list = append(list, icsConn{conn: conn, adapter: adapter})
	}
	return list, nil
}

func inspectICSConnection(mgr, conn *comObj) (WiredAdapter, bool) {
	var props *comObj
	// INetSharingManager::get_NetConnectionProps = slot 12
	hr, _, _ := syscallN(mgr.vtbl[12], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(conn)), uintptr(unsafe.Pointer(&props)))
	if int32(hr) < 0 || props == nil {
		return WiredAdapter{}, false
	}
	defer props.release()

	var guidBS, nameBS, devBS bstr
	// INetConnectionProps: 7=get_Guid, 8=get_Name, 9=get_DeviceName, 10=get_Status, 11=get_MediaType
	_, _, _ = syscallN(props.vtbl[7], uintptr(unsafe.Pointer(props)), uintptr(unsafe.Pointer(&guidBS)))
	_, _, _ = syscallN(props.vtbl[8], uintptr(unsafe.Pointer(props)), uintptr(unsafe.Pointer(&nameBS)))
	_, _, _ = syscallN(props.vtbl[9], uintptr(unsafe.Pointer(props)), uintptr(unsafe.Pointer(&devBS)))
	var status, media uint32
	_, _, _ = syscallN(props.vtbl[10], uintptr(unsafe.Pointer(props)), uintptr(unsafe.Pointer(&status)))
	_, _, _ = syscallN(props.vtbl[11], uintptr(unsafe.Pointer(props)), uintptr(unsafe.Pointer(&media)))

	guid := normalizeGUIDString(guidBS.goString())
	name := nameBS.goString()
	dev := devBS.goString()
	guidBS.free()
	nameBS.free()
	devBS.free()

	if guid == "" {
		return WiredAdapter{}, false
	}

	mediaType := "other"
	lower := strings.ToLower(name + " " + dev)
	if strings.Contains(lower, "wi-fi") || strings.Contains(lower, "wlan") || strings.Contains(lower, "wireless") || strings.Contains(lower, "802.11") {
		mediaType = "wifi"
	} else if media == 2 { // NCM_LAN = 2
		mediaType = "ethernet"
	}

	var sharingEnabled bool
	var sharingRole string
	var cfg *comObj
	// INetSharingManager::get_INetSharingConfigurationForINetConnection = slot 10
	if hrC, _, _ := syscallN(mgr.vtbl[10], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(conn)), uintptr(unsafe.Pointer(&cfg))); int32(hrC) >= 0 && cfg != nil {
		var enabled int16
		var role uint32
		// INetSharingConfiguration: 7=get_SharingEnabled, 8=get_SharingConnectionType
		if hrE, _, _ := syscallN(cfg.vtbl[7], uintptr(unsafe.Pointer(cfg)), uintptr(unsafe.Pointer(&enabled))); int32(hrE) >= 0 && enabled != 0 {
			sharingEnabled = true
			if hrR, _, _ := syscallN(cfg.vtbl[8], uintptr(unsafe.Pointer(cfg)), uintptr(unsafe.Pointer(&role))); int32(hrR) >= 0 {
				if role == icsSharingTypePublic {
					sharingRole = "public"
				} else {
					sharingRole = "private"
				}
			}
		}
		cfg.release()
	}

	// NCS_CONNECTED = 2
	return WiredAdapter{
		GUID:           guid,
		Name:           name,
		DeviceName:     dev,
		MediaType:      mediaType,
		Connected:      status == 2,
		SharingEnabled: sharingEnabled,
		SharingRole:    sharingRole,
	}, true
}

func queryWiredState() (WiredRouterStatus, []WiredAdapter) {
	status := WiredRouterStatus{Supported: true}
	var adapters []WiredAdapter

	err := withCOM(func() error {
		mgr, err := coCreate(&clsidNetSharingManager, &iidNetSharingManager)
		if err != nil {
			return err
		}
		defer mgr.release()

		var installed int16
		// INetSharingManager::get_SharingInstalled = slot 7
		if hr, _, _ := syscallN(mgr.vtbl[7], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(&installed))); int32(hr) >= 0 && installed == 0 {
			status.Supported = false
			return nil
		}

		conns, err := enumerateICSConnections(mgr)
		if err != nil {
			return err
		}
		for _, c := range conns {
			a := c.adapter
			c.conn.release()
			adapters = append(adapters, a)
			if a.SharingEnabled {
				if a.SharingRole == "public" {
					status.PublicGUID = a.GUID
					status.PublicName = a.Name
				} else if a.SharingRole == "private" {
					status.PrivateGUID = a.GUID
					status.PrivateName = a.Name
				}
			}
		}
		status.Running = status.PublicGUID != "" && status.PrivateGUID != ""
		return nil
	})
	if err != nil {
		// 非管理员环境下 COM 枚举可能会返回拒绝访问，属于正常降级；保留适配器基础信息供预览。
		if len(adapters) == 0 {
			for _, m := range listWindowsAdapters() {
				mt := "other"
				low := strings.ToLower(m.friendlyName + " " + m.description)
				if strings.Contains(low, "wi-fi") || strings.Contains(low, "wlan") || strings.Contains(low, "wireless") {
					mt = "wifi"
				} else if strings.Contains(low, "ethernet") || strings.Contains(low, "以太网") || strings.Contains(low, "realtek") || strings.Contains(low, "intel") {
					mt = "ethernet"
				}
				adapters = append(adapters, WiredAdapter{
					GUID:       m.guid,
					Name:       m.friendlyName,
					DeviceName: m.description,
					MediaType:  mt,
					Connected:  m.operUp,
				})
			}
		}
		if IsAdmin() {
			status.Error = err.Error()
		}
	}
	if adapters == nil {
		adapters = []WiredAdapter{}
	}
	return status, adapters
}

// StartWired 开启有线网口共享（Wired Router / ICS），将 publicGUID 的网络共享到 privateGUID 网卡。
func StartWired(publicGUID, privateGUID string) (WiredRouterStatus, error) {
	if !IsAdmin() {
		return WiredRouterStatus{Supported: true}, ErrAdminRequired
	}
	pub := normalizeGUIDString(publicGUID)
	priv := normalizeGUIDString(privateGUID)
	if pub == "" || priv == "" {
		return WiredRouterStatus{Supported: true}, fmt.Errorf("请选择共享来源网卡和目标有线网卡")
	}
	if pub == priv {
		return WiredRouterStatus{Supported: true}, fmt.Errorf("共享来源网卡与目标网卡不能相同")
	}

	err := withCOM(func() error {
		mgr, err := coCreate(&clsidNetSharingManager, &iidNetSharingManager)
		if err != nil {
			return err
		}
		defer mgr.release()

		conns, err := enumerateICSConnections(mgr)
		if err != nil {
			return err
		}
		defer func() {
			for _, c := range conns {
				c.conn.release()
			}
		}()

		var pubConn, privConn *comObj
		for _, c := range conns {
			if c.adapter.GUID == pub {
				pubConn = c.conn
			}
			if c.adapter.GUID == priv {
				privConn = c.conn
			}
		}
		if pubConn == nil {
			return fmt.Errorf("未找到指定的共享来源网卡")
		}
		if privConn == nil {
			return fmt.Errorf("未找到指定的目标有线网卡")
		}

		// Windows ICS 全局仅允许一对公私共享，先关闭旧的共享避免 E_FAIL。
		for _, c := range conns {
			if !c.adapter.SharingEnabled {
				continue
			}
			var cfg *comObj
			if hr, _, _ := syscallN(mgr.vtbl[10], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(c.conn)), uintptr(unsafe.Pointer(&cfg))); int32(hr) >= 0 && cfg != nil {
				// INetSharingConfiguration::DisableSharing = slot 9
				_, _, _ = syscallN(cfg.vtbl[9], uintptr(unsafe.Pointer(cfg)))
				cfg.release()
			}
		}

		enable := func(conn *comObj, role uintptr) error {
			var cfg *comObj
			hr, _, _ := syscallN(mgr.vtbl[10], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(conn)), uintptr(unsafe.Pointer(&cfg)))
			if err := hresultErr("get_INetSharingConfiguration", hr); err != nil {
				return err
			}
			defer cfg.release()
			// INetSharingConfiguration::EnableSharing = slot 10
			hr, _, _ = syscallN(cfg.vtbl[10], uintptr(unsafe.Pointer(cfg)), role)
			return hresultErr("EnableSharing", hr)
		}

		if err := enable(pubConn, icsSharingTypePublic); err != nil {
			return fmt.Errorf("启用共享源网卡失败: %w", err)
		}
		if err := enable(privConn, icsSharingTypePrivate); err != nil {
			// 回滚公网侧设置
			var cfg *comObj
			if hr, _, _ := syscallN(mgr.vtbl[10], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(pubConn)), uintptr(unsafe.Pointer(&cfg))); int32(hr) >= 0 && cfg != nil {
				_, _, _ = syscallN(cfg.vtbl[9], uintptr(unsafe.Pointer(cfg)))
				cfg.release()
			}
			return fmt.Errorf("启用目标有线网卡失败: %w", err)
		}
		return nil
	})
	if err != nil {
		st, _ := queryWiredState()
		st.Error = err.Error()
		return st, err
	}

	wiredMu.Lock()
	ownedWiredPublic = pub
	ownedWiredPrivate = priv
	wiredMu.Unlock()

	st, _ := queryWiredState()
	return st, nil
}

// StopWired 关闭有线网口共享（ICS）。
func StopWired() (WiredRouterStatus, error) {
	if !IsAdmin() {
		return WiredRouterStatus{Supported: true}, ErrAdminRequired
	}
	err := disableWiredICS(false)
	st, _ := queryWiredState()
	if err != nil {
		st.Error = err.Error()
	}
	return st, err
}

// CleanupWired 退出时只清理本程序开启的有线共享。
func CleanupWired() {
	if !IsAdmin() {
		return
	}
	_ = disableWiredICS(true)
}

func disableWiredICS(onlyOwned bool) error {
	wiredMu.Lock()
	pub := ownedWiredPublic
	priv := ownedWiredPrivate
	ownedWiredPublic = ""
	ownedWiredPrivate = ""
	wiredMu.Unlock()

	if onlyOwned && pub == "" && priv == "" {
		return nil
	}
	return withCOM(func() error {
		mgr, err := coCreate(&clsidNetSharingManager, &iidNetSharingManager)
		if err != nil {
			return err
		}
		defer mgr.release()
		conns, err := enumerateICSConnections(mgr)
		if err != nil {
			return err
		}
		defer func() {
			for _, c := range conns {
				c.conn.release()
			}
		}()
		for _, c := range conns {
			if onlyOwned && c.adapter.GUID != pub && c.adapter.GUID != priv {
				continue
			}
			if !c.adapter.SharingEnabled {
				continue
			}
			var cfg *comObj
			if hr, _, _ := syscallN(mgr.vtbl[10], uintptr(unsafe.Pointer(mgr)), uintptr(unsafe.Pointer(c.conn)), uintptr(unsafe.Pointer(&cfg))); int32(hr) >= 0 && cfg != nil {
				_, _, _ = syscallN(cfg.vtbl[9], uintptr(unsafe.Pointer(cfg)))
				cfg.release()
			}
		}
		return nil
	})
}
