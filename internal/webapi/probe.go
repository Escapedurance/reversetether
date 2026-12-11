package webapi

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/Escapedurance/reversetether/internal/api"
)

// IsRunningInstance 判断 addr 上是否已经有本程序的另一个实例在提供服务。
//
// 用途：第二次双击图标时，端口已被自己的老实例占住，此时不应该报错退出，
// 而应该把老实例的窗口叫到前面。判据是 /api/state 能返回带 version 的状态，
// 这是本程序独有的接口，其他程序不会碰巧满足。
func IsRunningInstance(addr string) bool {
	client := &http.Client{Timeout: 1500 * time.Millisecond}

	// 优先探测免鉴权的极简健康检查端点。
	if resp, err := client.Get("http://" + addr + "/api/health"); err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var h struct {
				OK  bool   `json:"ok"`
				App string `json:"app"`
			}
			if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&h); err == nil && h.OK && h.App == "rvt" {
				return true
			}
		}
	}

	// 兼容旧版未带 /api/health 的运行中实例。
	resp, err := client.Get("http://" + addr + "/api/state")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}

	var st api.State
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&st); err != nil {
		return false
	}
	return st.Version != ""
}
