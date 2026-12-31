package app

import (
	"context"
	"testing"
	"time"
)

func TestParseSystemProxyAddr(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"127.0.0.1:7890", "127.0.0.1:7890"},
		{"http://127.0.0.1:7897/", "127.0.0.1:7897"},
		{"localhost:2081", "127.0.0.1:2081"},
		{"http=127.0.0.1:10809;https=127.0.0.1:10809;socks=127.0.0.1:10808", "127.0.0.1:10809"},
		{"https=localhost:7898", "127.0.0.1:7898"},
		{"[::1]:7890", "[::1]:7890"},
		{"192.168.1.10:7890", ""},
		{"proxy.corp.local:8080", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := parseSystemProxyAddr(tc.in); got != tc.want {
			t.Errorf("parseSystemProxyAddr(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsHTTPConnect200(t *testing.T) {
	cases := []struct {
		line string
		want bool
	}{
		{"HTTP/1.1 200 Connection established\r\n", true},
		{"HTTP/1.0 200 OK\r\n", true},
		{"HTTP/1.1 200\r\n", true},
		{"HTTP/1.1 405 Method Not Allowed\r\n", false},
		{"HTTP/1.1 502 Bad Gateway\r\n", false},
		{"200 Welcome FTP\r\n", false},
		{"SSH-2.0-OpenSSH_9.0\r\n", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := isHTTPConnect200(tc.line); got != tc.want {
			t.Errorf("isHTTPConnect200(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

func TestProbeFirstProxyRespectsPriorityAndCancelsSlow(t *testing.T) {
	candidates := []string{"127.0.0.1:1", "127.0.0.1:2", "127.0.0.1:3"}
	start := time.Now()
	got := probeFirstProxy(candidates, time.Second, func(ctx context.Context, addr string, _ time.Duration) bool {
		switch addr {
		case "127.0.0.1:1":
			return false
		case "127.0.0.1:2":
			time.Sleep(20 * time.Millisecond)
			return true
		default:
			select {
			case <-ctx.Done():
				return false
			case <-time.After(2 * time.Second):
				return true
			}
		}
	})
	if got != "127.0.0.1:2" {
		t.Fatalf("got %q, want 127.0.0.1:2", got)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("probeFirstProxy took too long (%v), expected early return on winner", elapsed)
	}
}

func TestIsKnownProxyProcess(t *testing.T) {
	for _, name := range []string{"clash-verge.exe", "mihomo.exe", "sing-box.exe", "v2rayN.exe", "Hiddify.exe", "bowel.exe", "FlClash.exe"} {
		if !isKnownProxyProcess(name) {
			t.Errorf("expected %q to be recognized as known proxy process", name)
		}
	}
	for _, name := range []string{"chrome.exe", "node.exe", "rvt.exe", ""} {
		if isKnownProxyProcess(name) {
			t.Errorf("expected %q NOT to be recognized as known proxy process", name)
		}
	}
}
