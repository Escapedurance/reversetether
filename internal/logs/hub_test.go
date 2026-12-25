package logs

import (
	"sync"
	"testing"
)

func TestHubConcurrentPublishUnsubscribe(t *testing.T) {
	h := New()
	var wg sync.WaitGroup

	// 并发高频发布与订阅/取消订阅，验证不会触发 send on closed channel panic。
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 2000; j++ {
				h.Info("worker %d msg %d", id, j)
			}
		}(i)
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				ch, cancel := h.Subscribe()
				select {
				case <-ch:
				default:
				}
				cancel()
			}
		}()
	}
	wg.Wait()
}
