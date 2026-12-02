package relay

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// deadAddr 是一个必定连不上的地址（本机 1 号端口没有监听）。
const deadAddr = "127.0.0.1:1"

// startFakeProxy 起一个只会回固定状态行的假代理。
func startFakeProxy(t *testing.T, status string) (addr string, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("起假代理失败: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						return
					}
					if line == "\r\n" || line == "\n" {
						break
					}
				}
				fmt.Fprintf(c, "HTTP/1.1 %s\r\n\r\n", status)
				_, _ = io.Copy(io.Discard, br)
			}(c)
		}
	}()
	return ln.Addr().String(), func() { ln.Close() }
}

// 代理被关掉后，不能一直往死端口上撞：达到阈值就退回直连，让国内站点先恢复。
func TestDialDropsDeadUpstream(t *testing.T) {
	s := NewServer("", "10.0.0.2", false, nil)
	s.SetUpstream(deadAddr)
	s.SetDoTDNS("8.8.8.8:853", "dns.google")

	for i := 0; i < proxyFailLimit; i++ {
		if _, err := s.dial("www.example.com:443"); err == nil {
			t.Fatal("死代理不该连得上")
		}
	}

	if got := s.Upstream(); got != "" {
		t.Fatalf("连续 %d 次失败后应退回直连，实际仍指向 %q", proxyFailLimit, got)
	}
	if s.dotEnabled() {
		t.Fatal("退回直连时必须关掉 DoT，否则每次解析都要先等 6 秒超时")
	}
}

// 不到阈值不能动：偶发一两次失败就退回直连，境外站点会跟着白挂。
func TestDialKeepsUpstreamBelowThreshold(t *testing.T) {
	s := NewServer("", "10.0.0.2", false, nil)
	s.SetUpstream(deadAddr)

	for i := 0; i < proxyFailLimit-1; i++ {
		_, _ = s.dial("www.example.com:443")
	}
	if got := s.Upstream(); got != deadAddr {
		t.Fatalf("失败次数没到阈值就摘了上游：%q", got)
	}
}

// 成功一次就把计数清零，之后要重新攒够 threshold 次才会降级。
func TestDialSuccessResetsStreak(t *testing.T) {
	addr, stop := startFakeProxy(t, "200 OK")
	defer stop()

	s := NewServer("", "10.0.0.2", false, nil)

	// 先连失败两次（小于阈值）。
	s.SetUpstream(deadAddr)
	for i := 0; i < proxyFailLimit-1; i++ {
		_, _ = s.dial("www.example.com:443")
	}
	if got := s.Upstream(); got != deadAddr {
		t.Fatalf("前两次失败不该降级，实际 %q", got)
	}

	// 换成能用的代理，成功一次清零。
	s.SetUpstream(addr)
	conn, err := s.dial("www.example.com:443")
	if err != nil {
		t.Fatalf("假代理应当返回 200: %v", err)
	}
	conn.Close()

	// 再失败两次，仍不到阈值。
	s.SetUpstream(deadAddr)
	for i := 0; i < proxyFailLimit-1; i++ {
		_, _ = s.dial("www.example.com:443")
	}
	if got := s.Upstream(); got != deadAddr {
		t.Fatalf("成功一次后计数没清零，提前降级成了 %q", got)
	}
}

// 代理活着、只是拒绝某个目标（4xx/5xx）不算代理故障，而且要清零计数。
func TestDialProxyRejectionDoesNotCount(t *testing.T) {
	addr, stop := startFakeProxy(t, "502 Bad Gateway")
	defer stop()

	s := NewServer("", "10.0.0.2", false, nil)
	s.SetUpstream(addr)

	for i := 0; i < proxyFailLimit*2; i++ {
		if _, err := s.dial("www.example.com:443"); err == nil {
			t.Fatal("502 不该当成连接成功")
		}
	}
	if got := s.Upstream(); got != addr {
		t.Fatalf("代理还在应答就不该摘掉，实际 %q", got)
	}
}

// 达到阈值时先复核：复核说代理还活着，就不能降级（瞬时打满会误判）。
func TestDialCheckerPreventsDrop(t *testing.T) {
	s := NewServer("", "10.0.0.2", false, nil)
	s.SetUpstream(deadAddr)

	var checks atomic.Int32
	s.SetUpstreamChecker(func(addr string) bool {
		checks.Add(1)
		return addr == deadAddr // 假装它其实还能用
	})

	for i := 0; i < proxyFailLimit*2; i++ {
		_, _ = s.dial("www.example.com:443")
	}
	if got := s.Upstream(); got != deadAddr {
		t.Fatalf("复核通过却仍然降级成了 %q", got)
	}
	if checks.Load() == 0 {
		t.Fatal("达到阈值时没有做复核")
	}
}

// 复核之后确认代理真没了才降级，并且只摘一次（并发连接不会重复刷日志/重复摘）。
func TestDropUpstreamIsIdempotent(t *testing.T) {
	s := NewServer("", "10.0.0.2", false, nil)
	s.SetUpstream(deadAddr)

	if !s.dropUpstream(deadAddr, nil) {
		t.Fatal("第一次摘上游应当返回 true")
	}
	if s.dropUpstream(deadAddr, nil) {
		t.Fatal("已经摘掉了，第二次不该再返回 true")
	}
	if got := s.Upstream(); got != "" {
		t.Fatalf("摘掉后 upstream 应为空，实际 %q", got)
	}
}

// 摘掉之后，复查协程应当把代理重新接回来。
func TestWatchUpstreamReattachesAfterDrop(t *testing.T) {
	addr, stop := startFakeProxy(t, "200 OK")
	defer stop()

	s := NewServer("", "10.0.0.2", false, nil)
	s.SetUpstream(deadAddr)
	s.SetUpstreamProbe(func() string { return addr })

	// 先让它因为连续失败而退回直连。
	for i := 0; i < proxyFailLimit; i++ {
		_, _ = s.dial("www.example.com:443")
	}
	if s.Upstream() != "" {
		t.Fatal("前置条件不成立：应当已经退回直连")
	}

	stopWatch := runWatch(t, s, 10*time.Millisecond)
	defer stopWatch()

	deadline := time.Now().Add(2 * time.Second)
	for s.Upstream() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := s.Upstream(); got != addr {
		t.Fatalf("退回直连后没能重新接上：%q", got)
	}
}
