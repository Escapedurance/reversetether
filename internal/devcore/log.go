package devcore

import (
	"fmt"
	"sync"
	"time"
)

// ringLog 是一个固定容量的日志环形缓冲。
type ringLog struct {
	mu    sync.Mutex
	lines []string
}

// logCapacity 是保留的日志行数上限。
const logCapacity = 200

func (l *ringLog) add(msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, msg)
	if len(l.lines) > logCapacity {
		l.lines = l.lines[len(l.lines)-logCapacity:]
	}
}

// dump 返回当前所有日志行。
func (l *ringLog) dump() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, len(l.lines))
	copy(out, l.lines)
	return out
}

func (e *Engine) logf(format string, args ...any) {
	e.logs.add(time.Now().Format("15:04:05") + " " + fmt.Sprintf(format, args...))
}
