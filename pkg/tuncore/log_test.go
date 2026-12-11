package tuncore

import (
	"strings"
	"testing"
)

func TestRingLogKeepsNewestLines(t *testing.T) {
	var l RingLog
	for i := 0; i < logCapacity+50; i++ {
		l.Add(strings.Repeat("x", 1) + string(rune('a'+i%26)))
	}

	lines := l.Lines()
	if len(lines) != logCapacity {
		t.Fatalf("保留行数 = %d，期望上限 %d", len(lines), logCapacity)
	}
	// 丢弃的必须是最旧的：dump 的最后一行要是最后一次写入。
	last := strings.Repeat("x", 1) + string(rune('a'+(logCapacity+49)%26))
	if lines[len(lines)-1] != last {
		t.Errorf("最后一行 = %q，期望 %q（丢的是最新的就麻烦了）", lines[len(lines)-1], last)
	}
}

// TestRingLogDumpIsCopy 保证调用方改返回值不会污染缓冲区。
func TestRingLogDumpIsCopy(t *testing.T) {
	var l RingLog
	l.Add("原始内容")

	got := l.Lines()
	got[0] = "被改了"

	if again := l.Lines(); again[0] != "原始内容" {
		t.Errorf("缓冲区被外部改动污染: %q", again[0])
	}
}

func TestRingLogConcurrentAdd(t *testing.T) {
	var l RingLog
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			for j := 0; j < 10; j++ {
				l.Add("并发写入")
			}
			done <- struct{}{}
		}()
	}
	for i := 0; i < 8; i++ {
		<-done
	}

	// 8 × 10 = 80，低于上限，所以只要没丢行就应当正好 80 条。
	if got := len(l.Lines()); got != 80 {
		t.Errorf("并发写入后行数 = %d，期望 80（丢行说明没加锁）", got)
	}
}
