package core

import (
	"encoding/json"
	"fmt"
	"time"
)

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
	return e.logs.Text()
}

func (e *engine) logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	e.logs.Add(time.Now().Format("15:04:05") + " " + msg)
	println("rvtcore: " + msg)
}
