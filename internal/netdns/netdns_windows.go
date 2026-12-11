//go:build windows

package netdns

import (
	"net"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// systemDNS 通过 GetAdaptersAddresses 读取处于 Up 状态的网卡所配置的 DNS。
//
// 相比读注册表，这条路径能同时覆盖 DHCP、静态配置与 IPv6 下发的 DNS，
// 也不会因为多网卡残留配置而取到失效的服务器。
func systemDNS() string {
	var size uint32 = 16 * 1024
	var buf []byte

	for attempt := 0; attempt < 3; attempt++ {
		buf = make([]byte, size)
		addrs := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(
			windows.AF_UNSPEC,
			windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST,
			0,
			addrs,
			&size,
		)
		if err == nil {
			return firstDNSFrom(addrs)
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return ""
		}
		// 缓冲区不足，size 已被更新为所需大小，重试。
	}
	return ""
}

func firstDNSFrom(addrs *windows.IpAdapterAddresses) string {
	var candidates []net.IP
	for a := addrs; a != nil; a = a.Next {
		if a.OperStatus != windows.IfOperStatusUp {
			continue
		}
		for dns := a.FirstDnsServerAddress; dns != nil; dns = dns.Next {
			if ip := sockaddrIP(dns.Address.Sockaddr); ip != nil {
				candidates = append(candidates, ip)
			}
		}
	}
	return pickBestDNS(candidates)
}

func sockaddrIP(sa *syscall.RawSockaddrAny) net.IP {
	if sa == nil {
		return nil
	}
	switch sa.Addr.Family {
	case windows.AF_INET:
		v4 := (*syscall.RawSockaddrInet4)(unsafe.Pointer(sa))
		return net.IPv4(v4.Addr[0], v4.Addr[1], v4.Addr[2], v4.Addr[3])
	case windows.AF_INET6:
		v6 := (*syscall.RawSockaddrInet6)(unsafe.Pointer(sa))
		ip := make(net.IP, net.IPv6len)
		copy(ip, v6.Addr[:])
		return ip
	}
	return nil
}
