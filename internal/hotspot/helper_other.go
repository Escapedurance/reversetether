//go:build !windows

package hotspot

import (
	"os"
	"syscall"
	"time"
)

func spawnElevatedHelper() (*helperClient, error) {
	return nil, ErrUnsupported
}

func watchParentExit(pid int, onExit func()) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		p, err := os.FindProcess(pid)
		if err != nil || p.Signal(syscall.Signal(0)) != nil {
			onExit()
			return
		}
	}
}
