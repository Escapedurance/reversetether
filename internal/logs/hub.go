// Package logs 提供一个进程内的日志总线：既保存最近的历史，也向订阅者实时推送。
//
// 桌面界面需要同时展示"过去发生过什么"和"此刻正在发生什么"，
// 所以这里用 ring buffer 存历史、用 channel 广播实时事件。
package logs

import (
	"fmt"
	"sync"
	"time"
)

// Level 是日志级别。
type Level string

const (
	LevelInfo  Level = "info"
	LevelWarn  Level = "warn"
	LevelError Level = "error"
)

// Entry 是一条日志。
type Entry struct {
	Time    time.Time `json:"time"`
	Level   Level     `json:"level"`
	Message string    `json:"message"`
}

// historyLimit 是保留的历史条数上限。
const historyLimit = 1000

// Hub 是日志总线。
type Hub struct {
	mu      sync.Mutex
	history []Entry
	subs    map[int]chan Entry
	nextID  int
}

// New 创建一个日志总线。
func New() *Hub {
	return &Hub{subs: make(map[int]chan Entry)}
}

// Publish 记录一条日志并广播给订阅者。
//
// 订阅者通道满了就丢弃这条：实时面板不该因为消费慢而阻塞业务逻辑。
func (h *Hub) Publish(level Level, format string, args ...any) {
	e := Entry{
		Time:    time.Now(),
		Level:   level,
		Message: fmt.Sprintf(format, args...),
	}

	h.mu.Lock()
	if len(h.history) < historyLimit {
		h.history = append(h.history, e)
	} else {
		copy(h.history, h.history[1:])
		h.history[len(h.history)-1] = e
	}
	// 在持锁期间执行非阻塞发送：既消除每次 Publish 的切片分配，
	// 也彻底避免解绑并发 close(ch) 导致的 send on closed channel panic。
	for _, ch := range h.subs {
		select {
		case ch <- e:
		default:
		}
	}
	h.mu.Unlock()
}

// Info 记录一条普通日志。
func (h *Hub) Info(format string, args ...any) { h.Publish(LevelInfo, format, args...) }

// Warn 记录一条警告。
func (h *Hub) Warn(format string, args ...any) { h.Publish(LevelWarn, format, args...) }

// Error 记录一条错误。
func (h *Hub) Error(format string, args ...any) { h.Publish(LevelError, format, args...) }

// Subscribe 返回一个新订阅通道和取消函数。
func (h *Hub) Subscribe() (<-chan Entry, func()) {
	ch := make(chan Entry, 128)
	h.mu.Lock()
	id := h.nextID
	h.nextID++
	h.subs[id] = ch
	h.mu.Unlock()

	return ch, func() {
		h.mu.Lock()
		if c, ok := h.subs[id]; ok {
			delete(h.subs, id)
			close(c)
		}
		h.mu.Unlock()
	}
}

// Clear 清空当前保留的历史日志。
func (h *Hub) Clear() {
	h.mu.Lock()
	h.history = nil
	h.mu.Unlock()
}

// Since 返回时间晚于 since 的历史日志，按时间升序。
// since 为零值时返回全部历史。
func (h *Hub) Since(since time.Time) []Entry {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Entry, 0, len(h.history))
	for _, e := range h.history {
		if since.IsZero() || e.Time.After(since) {
			out = append(out, e)
		}
	}
	return out
}
