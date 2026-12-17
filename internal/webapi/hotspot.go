package webapi

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/Escapedurance/reversetether/internal/api"
	"github.com/Escapedurance/reversetether/internal/hotspot"
)

// 界面每 5 秒轮询一次，缓存短时间内的查询结果以减少对系统网络接口的重复访问。
const hotspotCacheTTL = 3 * time.Second

// HotspotOps 由调用方注入，避免本包绑定具体平台实现。
type HotspotOps struct {
	Query func() (hotspot.Status, error)
	Start func(hotspot.Config) (hotspot.Status, error)
	Stop  func() (hotspot.Status, error)
}

type hotspotState struct {
	ops  HotspotOps
	mu   sync.Mutex
	last hotspot.Status
	at   time.Time
}

func (h *hotspotState) remember(st hotspot.Status) {
	h.last = st
	h.at = time.Now()
}

// SetHotspot 注入分享 WiFi 的实现。不调用时相关接口返回 501。
func (s *Server) SetHotspot(ops HotspotOps) {
	s.hotspot = &hotspotState{ops: ops}
}

func (s *Server) hotspotReady(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method != method {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return false
	}
	if s.hotspot == nil {
		writeErr(w, http.StatusNotImplemented, hotspot.ErrUnsupported)
		return false
	}
	return true
}

func (s *Server) handleHotspot(w http.ResponseWriter, r *http.Request) {
	if !s.hotspotReady(w, r, http.MethodGet) {
		return
	}
	h := s.hotspot
	h.mu.Lock()
	defer h.mu.Unlock()
	if time.Since(h.at) < hotspotCacheTTL {
		writeJSON(w, http.StatusOK, h.last)
		return
	}
	st, err := h.ops.Query()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	h.remember(st)
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleHotspotStart(w http.ResponseWriter, r *http.Request) {
	if !s.hotspotReady(w, r, http.MethodPost) {
		return
	}
	var req api.HotspotStartRequest
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	cfg := hotspot.Config{SSID: req.SSID, Password: req.Password}
	if err := cfg.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	h := s.hotspot
	h.mu.Lock()
	defer h.mu.Unlock()
	st, err := h.ops.Start(cfg)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	h.remember(st)
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleHotspotStop(w http.ResponseWriter, r *http.Request) {
	if !s.hotspotReady(w, r, http.MethodPost) {
		return
	}
	h := s.hotspot
	h.mu.Lock()
	defer h.mu.Unlock()
	st, err := h.ops.Stop()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	h.remember(st)
	writeJSON(w, http.StatusOK, st)
}
