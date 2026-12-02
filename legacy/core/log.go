package core

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// Status 是对外暴露的运行状态快照。
type statusInfo struct {
	Running    bool   `json:"running"`
	Relay      string `json:"relay"`
	MTU        int    `json:"mtu"`
	RxPackets  int64  `json:"rxPackets"`
	TxPackets  int64  `json:"txPackets"`
	TCPOpened  int64  `json:"tcpOpened"`
	TCPActive  int64  `json:"tcpActive"`
	UDPActive  int64  `json:"udpActive"`
	BytesUp    int64  `json:"bytesUp"`
	BytesDown  int64  `json:"bytesDown"`
	Failures   int64  `json:"failures"`
	UptimeSecs int64  `json:"uptimeSecs"`
}

// Stats returns a JSON snapshot of runtime state, meant to be polled once a second.
func Stats() string {
	mu.Lock()
	e := active
	mu.Unlock()

	if e == nil {
		b, _ := json.Marshal(statusInfo{Running: false})
		return string(b)
	}

	rx, tx, opened, tcpCur, udpCur, up, down, fail := e.stats.Snapshot()
	st := statusInfo{
		Running:    true,
		Relay:      e.relay,
		MTU:        e.mtu,
		RxPackets:  rx,
		TxPackets:  tx,
		TCPOpened:  opened,
		TCPActive:  tcpCur,
		UDPActive:  udpCur,
		BytesUp:    up,
		BytesDown:  down,
		Failures:   fail,
		UptimeSecs: int64(time.Since(e.startedAt).Seconds()),
	}
	b, err := json.Marshal(st)
	if err != nil {
		return `{"running":true}`
	}
	return string(b)
}

// Logs returns the most recent log lines (at most 200) for in-app troubleshooting.
func Logs() string {
	mu.Lock()
	e := active
	mu.Unlock()
	if e == nil {
		return ""
	}
	return e.logs.dump()
}

// ringLog 是一个固定容量的日志环形缓冲。
type ringLog struct {
	mu    sync.Mutex
	lines []string
}

const logCapacity = 200

func (l *ringLog) add(msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, msg)
	if len(l.lines) > logCapacity {
		l.lines = l.lines[len(l.lines)-logCapacity:]
	}
}

func (l *ringLog) dump() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]byte, 0, len(l.lines)*48)
	for _, line := range l.lines {
		out = append(out, line...)
		out = append(out, '\n')
	}
	return string(out)
}

func (e *engine) logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	e.logs.add(time.Now().Format("15:04:05") + " " + msg)
	// 同时写 stderr：Android 上会进 logcat，便于用 adb 看完整日志，
	// 界面日志区只有固定高度，早期的关键行会被挤出可视区域。
	println("rvtcore: " + msg)
}
