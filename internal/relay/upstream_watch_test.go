package relay

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// runWatch 起一个可精确等待退出的复查协程，避免测试结束时它还在跑。
func runWatch(t *testing.T, s *Server, interval time.Duration) (cancel func()) {
	t.Helper()
	ctx, cancelCtx := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.watchUpstream(ctx, interval)
	}()
	return func() {
		cancelCtx()
		<-done
	}
}

// 启动时漏掉代理（rvt 比代理软件早起来）是真实故障：手机境外站点全部超时。
// 复查必须在运行中把代理接上。
func TestWatchUpstreamAttachesLateProxy(t *testing.T) {
	s := NewServer("", "10.0.0.2", false, nil)
	var calls atomic.Int32
	s.SetUpstreamProbe(func() string {
		calls.Add(1)
		return "127.0.0.1:7890"
	})
	attached := make(chan string, 1)
	s.SetUpstreamAttached(func(addr string) { attached <- addr })
	if got := s.Upstream(); got != "" {
		t.Fatalf("初始应为直连，实际 upstream=%q", got)
	}

	stop := runWatch(t, s, 10*time.Millisecond)
	defer stop()

	deadline := time.Now().Add(2 * time.Second)
	for s.Upstream() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := s.Upstream(); got != "127.0.0.1:7890" {
		t.Fatalf("复查没把代理接上，upstream=%q", got)
	}
	if calls.Load() == 0 {
		t.Fatal("探测回调一次都没被调用")
	}
	select {
	case addr := <-attached:
		if addr != "127.0.0.1:7890" {
			t.Fatalf("接上回调收到的地址是 %q", addr)
		}
	case <-time.After(time.Second):
		t.Fatal("接上代理后没有通知调用方（DoT 就打不开了）")
	}
}

// 已经有上游时不该反复探测：探测要花时间，正常状态下每 30 秒只是读个字段。
func TestWatchUpstreamSkipsProbeWhenAlreadySet(t *testing.T) {
	s := NewServer("", "10.0.0.2", false, nil)
	s.SetUpstream("127.0.0.1:7891")
	var calls atomic.Int32
	s.SetUpstreamProbe(func() string {
		calls.Add(1)
		return "127.0.0.1:7890"
	})

	stop := runWatch(t, s, 5*time.Millisecond)
	time.Sleep(80 * time.Millisecond)
	stop()

	if got := s.Upstream(); got != "127.0.0.1:7891" {
		t.Fatalf("已有上游被改写成了 %q", got)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("已有上游时不该探测，却调用了 %d 次", n)
	}
}

// 探测一直失败时保持直连，但下一个周期还要继续试。
func TestWatchUpstreamKeepsRetrying(t *testing.T) {
	s := NewServer("", "10.0.0.2", false, nil)
	var calls atomic.Int32
	s.SetUpstreamProbe(func() string {
		calls.Add(1)
		return ""
	})

	stop := runWatch(t, s, 5*time.Millisecond)
	time.Sleep(80 * time.Millisecond)
	stop()

	if got := s.Upstream(); got != "" {
		t.Fatalf("没有可用代理时不该设置上游，实际 %q", got)
	}
	if n := calls.Load(); n < 2 {
		t.Fatalf("探测失败后应继续复查，实际只调用了 %d 次", n)
	}
}

// 没注入回调（例如测试里直接起 Serve）时，复查协程要立刻退出，不能空转。
func TestWatchUpstreamWithoutProbeExits(t *testing.T) {
	s := NewServer("", "10.0.0.2", false, nil)
	done := make(chan struct{})
	go func() {
		s.watchUpstream(context.Background(), time.Hour)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("没有探测回调时 watchUpstream 应当立即返回")
	}
}
