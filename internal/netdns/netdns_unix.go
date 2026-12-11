//go:build !windows

package netdns

import (
	"bufio"
	"net"
	"os"
	"strings"
)

// systemDNS 从 /etc/resolv.conf 读取第一个 nameserver。
func systemDNS() string {
	f, err := os.Open("/etc/resolv.conf")
	if err != nil {
		return ""
	}
	defer f.Close()

	var candidates []net.IP
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "nameserver") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			if ip := net.ParseIP(fields[1]); ip != nil {
				candidates = append(candidates, ip)
			}
		}
	}
	return pickBestDNS(candidates)
}
