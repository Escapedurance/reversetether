package hotspot

import (
	"fmt"
	"strings"
)

// NormalizeMAC 将各种分隔符的 MAC 地址统一为大写冒号格式 AA:BB:CC:DD:EE:FF。
func NormalizeMAC(mac string) string {
	cleaned := strings.NewReplacer("-", "", ":", "", ".", "", " ", "").Replace(strings.TrimSpace(strings.ToUpper(mac)))
	if len(cleaned) != 12 {
		return strings.ToUpper(strings.TrimSpace(mac))
	}
	return fmt.Sprintf("%s:%s:%s:%s:%s:%s",
		cleaned[0:2], cleaned[2:4], cleaned[4:6],
		cleaned[6:8], cleaned[8:10], cleaned[10:12],
	)
}

// LookupVendor 根据 MAC 地址前 3 字节（OUI）识别常见设备厂商。
// 隐私随机 MAC（第二十六进制字符为 2/6/A/E）直接标注为「随机 MAC」。
func LookupVendor(mac string) string {
	norm := NormalizeMAC(mac)
	if len(norm) < 8 {
		return ""
	}
	if v, ok := ouiVendors[norm[:8]]; ok {
		return v
	}
	// IEEE 802 本地管理位（LAA）：首字节 bit1=1 表示随机/隐私 MAC（现代 iOS / Android 默认开启）。
	switch norm[1] {
	case '2', '6', 'A', 'E':
		return "隐私随机 MAC"
	}
	return ""
}

// 常见手机、平板、笔记本、主机与物联网设备的 OUI 前缀表。
var ouiVendors = map[string]string{
	// Apple
	"00:1B:63": "Apple", "00:25:00": "Apple", "04:0C:CE": "Apple", "10:DD:B1": "Apple",
	"18:E7:F4": "Apple", "24:A0:74": "Apple", "28:CF:DA": "Apple", "34:15:9E": "Apple",
	"3C:15:C2": "Apple", "40:33:1A": "Apple", "48:D7:05": "Apple", "50:EA:D6": "Apple",
	"5C:F9:38": "Apple", "60:03:08": "Apple", "68:5B:35": "Apple", "70:56:81": "Apple",
	"78:31:C1": "Apple", "84:38:35": "Apple", "8C:85:90": "Apple", "98:01:A7": "Apple",
	"A4:5E:60": "Apple", "AC:BC:32": "Apple", "B8:E8:56": "Apple", "C8:2A:14": "Apple",
	"D0:03:4B": "Apple", "DC:2B:2A": "Apple", "E0:AC:CB": "Apple", "F0:18:98": "Apple",
	"F4:5C:89": "Apple", "FC:25:3F": "Apple",
	// Xiaomi / Redmi
	"04:CF:8C": "Xiaomi", "0C:1D:AF": "Xiaomi", "14:F6:5A": "Xiaomi", "18:59:36": "Xiaomi",
	"28:6C:07": "Xiaomi", "34:CE:00": "Xiaomi", "3C:BD:3E": "Xiaomi", "50:8F:4C": "Xiaomi",
	"58:44:98": "Xiaomi", "64:09:80": "Xiaomi", "64:B4:73": "Xiaomi", "74:23:44": "Xiaomi",
	"78:11:DC": "Xiaomi", "8C:BE:BE": "Xiaomi", "9C:99:A0": "Xiaomi", "AC:C1:EE": "Xiaomi",
	"B0:E2:35": "Xiaomi", "C4:0B:CB": "Xiaomi", "D4:97:0B": "Xiaomi", "F0:B4:29": "Xiaomi",
	"F4:8B:32": "Xiaomi", "FC:64:BA": "Xiaomi",
	// Huawei / Honor
	"00:18:82": "Huawei", "00:25:9E": "Huawei", "04:BD:70": "Huawei", "08:19:A6": "Huawei",
	"10:47:80": "Huawei", "18:C5:8A": "Huawei", "20:0B:C7": "Huawei", "28:31:52": "Huawei",
	"34:6B:D3": "Huawei", "48:46:FB": "Huawei", "54:25:EA": "Huawei", "60:DE:44": "Huawei",
	"70:72:3C": "Huawei", "80:B6:86": "Huawei", "88:28:B3": "Huawei", "9C:28:EF": "Huawei",
	"AC:85:3D": "Huawei", "B4:15:13": "Huawei", "C8:D1:5E": "Huawei", "D4:6A:A8": "Huawei",
	"E0:24:7F": "Huawei", "F4:C7:14": "Huawei",
	// Samsung
	"00:12:FB": "Samsung", "00:16:32": "Samsung", "08:D4:2B": "Samsung", "14:49:E0": "Samsung",
	"24:4B:81": "Samsung", "34:23:BA": "Samsung", "40:0E:85": "Samsung", "50:CC:F8": "Samsung",
	"5C:0A:5B": "Samsung", "68:EB:AE": "Samsung", "78:47:1D": "Samsung", "84:25:DB": "Samsung",
	"94:35:0A": "Samsung", "A0:82:1F": "Samsung", "B4:3A:28": "Samsung", "C8:BA:94": "Samsung",
	"D0:22:BE": "Samsung", "E4:7C:F9": "Samsung", "F0:25:B7": "Samsung",
	// OPPO / vivo / OnePlus
	"1C:77:F6": "OPPO", "2C:5B:B8": "OPPO", "44:66:FC": "OPPO", "74:6F:F7": "OPPO",
	"A4:3B:FA": "OPPO", "C0:9F:05": "OPPO", "E8:BB:A8": "OPPO",
	"10:F6:81": "vivo", "34:87:3D": "vivo", "60:83:34": "vivo", "84:9F:B5": "vivo",
	"B8:98:F7": "vivo", "DC:33:0D": "vivo",
	"94:65:2D": "OnePlus", "C0:EE:FB": "OnePlus", "AC:C0:48": "OnePlus",
	// Google / Pixel
	"3C:5A:B4": "Google", "54:60:09": "Google", "94:EB:2C": "Google", "F4:F5:D8": "Google",
	"D8:6C:63": "Google",
	// Intel / Realtek / MediaTek / Qualcomm (PC & Laptops)
	"00:1B:77": "Intel", "0C:8B:FD": "Intel", "18:5E:0F": "Intel", "34:02:86": "Intel",
	"48:51:B7": "Intel", "5C:E0:C5": "Intel", "68:05:CA": "Intel", "7C:7A:91": "Intel",
	"8C:A9:82": "Intel", "A4:4C:C8": "Intel", "B4:B6:76": "Intel", "DC:53:60": "Intel",
	"E4:A4:71": "Intel", "F8:16:54": "Intel",
	"00:E0:4C": "Realtek", "52:54:00": "QEMU/KVM", "00:0C:29": "VMware", "00:15:5D": "Hyper-V",
	// Consoles (Connectify Gaming targets)
	"00:19:1D": "Nintendo", "00:22:AA": "Nintendo", "34:AF:2C": "Nintendo", "58:2F:40": "Nintendo",
	"7C:BB:8A": "Nintendo", "98:B6:E9": "Nintendo", "B8:AE:6E": "Nintendo", "DC:68:EB": "Nintendo",
	"00:04:1F": "Sony", "00:1D:0D": "Sony", "28:0D:FC": "Sony", "70:9E:29": "Sony",
	"A8:E3:EE": "Sony", "F8:46:1C": "Sony",
	"00:50:F2": "Microsoft", "28:18:78": "Microsoft", "7C:1E:52": "Microsoft", "98:5F:D3": "Microsoft",
	// IoT / SBC
	"B8:27:EB": "Raspberry Pi", "DC:A6:32": "Raspberry Pi", "E4:5F:01": "Raspberry Pi",
	"24:0A:C4": "Espressif", "30:AE:A4": "Espressif", "84:CC:A8": "Espressif", "A4:CF:12": "Espressif",
}
