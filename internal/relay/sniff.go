package relay

import (
	"bytes"
	"encoding/binary"
	"net"
	"strings"
	"time"
)

const (
	sniffLimit = 4096
	// 冷启动时首包需经 tun → 协议栈 → adb reverse，1 秒上限避免境外 CDN 退化为按 IP 直连。
	sniffWait = 1 * time.Second
)

var httpMethodPrefixes = [][]byte{
	[]byte("GET "), []byte("POST "), []byte("HEAD "), []byte("PUT "),
	[]byte("DELETE "), []byte("PATCH "), []byte("OPTIONS "),
	[]byte("CONNECT "), []byte("TRACE "),
}

func sniffPrefix(conn net.Conn) []byte {
	buf := make([]byte, sniffLimit)
	total := 0
	deadline := time.Now().Add(sniffWait)
	for total < sniffLimit {
		_ = conn.SetReadDeadline(deadline)
		n, err := conn.Read(buf[total:])
		if n > 0 {
			total += n
			if sniffHost(buf[:total]) != "" {
				break
			}
			// 非 TLS/HTTP 协议立即退出，避免裸 TCP 白等 sniffWait 超时。
			if !couldBeTLSOrHTTP(buf[:total]) {
				break
			}
		}
		if err != nil || !time.Now().Before(deadline) {
			break
		}
	}
	_ = conn.SetReadDeadline(time.Time{})
	return buf[:total]
}

func couldBeTLSOrHTTP(b []byte) bool {
	if len(b) == 0 {
		return true
	}
	if b[0] == 0x16 {
		return len(b) == 1 || b[1] == 0x03
	}
	for _, m := range httpMethodPrefixes {
		if len(b) < len(m) {
			if bytes.HasPrefix(m, b) {
				return true
			}
			continue
		}
		if bytes.HasPrefix(b, m) {
			return true
		}
	}
	return false
}

func sniffHost(b []byte) string {
	if h := sniffTLSSNI(b); h != "" {
		return h
	}
	return sniffHTTPHost(b)
}

func sniffTLSSNI(b []byte) string {
	if len(b) < 5 || b[0] != 0x16 || b[1] != 0x03 {
		return ""
	}
	p := 5
	if len(b) < p+4 || b[p] != 0x01 {
		return ""
	}
	p += 4

	if len(b) < p+34 {
		return ""
	}
	p += 34

	if len(b) < p+1 {
		return ""
	}
	p += 1 + int(b[p])

	if len(b) < p+2 {
		return ""
	}
	p += 2 + int(binary.BigEndian.Uint16(b[p:]))

	if len(b) < p+1 {
		return ""
	}
	p += 1 + int(b[p])

	if len(b) < p+2 {
		return ""
	}
	extLen := int(binary.BigEndian.Uint16(b[p:]))
	p += 2
	end := min(p+extLen, len(b))

	for p+4 <= end {
		extType := binary.BigEndian.Uint16(b[p:])
		extSize := int(binary.BigEndian.Uint16(b[p+2:]))
		p += 4
		if p+extSize > end {
			break
		}
		if extType == 0x0000 && extSize >= 5 {
			nameLen := int(binary.BigEndian.Uint16(b[p+3:]))
			if p+5+nameLen <= p+extSize {
				if host := normalizeHost(string(b[p+5 : p+5+nameLen])); validHost(host) {
					return host
				}
			}
		}
		p += extSize
	}
	return ""
}

func sniffHTTPHost(b []byte) string {
	idx := bytes.Index(b, []byte("\r\n\r\n"))
	if idx < 0 {
		return ""
	}
	head := b[:idx]
	nl := bytes.Index(head, []byte("\r\n"))
	if nl < 0 || !isHTTPRequestLine(head[:nl]) {
		return ""
	}
	rest := head[nl+2:]
	for len(rest) > 0 {
		var line []byte
		if next := bytes.Index(rest, []byte("\r\n")); next >= 0 {
			line = rest[:next]
			rest = rest[next+2:]
		} else {
			line = rest
			rest = nil
		}
		if len(line) < 5 {
			continue
		}
		if !isHostHeaderPrefix(line) {
			continue
		}
		if host := normalizeHost(string(line[5:])); validHost(host) {
			return host
		}
	}
	return ""
}

func isHostHeaderPrefix(line []byte) bool {
	return (line[0] == 'H' || line[0] == 'h') &&
		(line[1] == 'O' || line[1] == 'o') &&
		(line[2] == 'S' || line[2] == 's') &&
		(line[3] == 'T' || line[3] == 't') &&
		line[4] == ':'
}

func isHTTPRequestLine(line []byte) bool {
	for _, m := range httpMethodPrefixes {
		if bytes.HasPrefix(line, m) {
			return true
		}
	}
	return false
}

func normalizeHost(h string) string {
	h = strings.TrimSpace(h)
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.TrimPrefix(h, "[")
	return strings.TrimSuffix(h, "]")
}

func validHost(h string) bool {
	if h == "" || len(h) > 253 || net.ParseIP(h) != nil {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if c <= ' ' || c == '/' || c == '\\' || c == ':' ||
			c == '[' || c == ']' || c == '\r' || c == '\n' {
			return false
		}
	}
	return true
}
