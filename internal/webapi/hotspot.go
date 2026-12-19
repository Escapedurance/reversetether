package webapi

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/Escapedurance/reversetether/internal/api"
	"github.com/Escapedurance/reversetether/internal/hotspot"
)

// 界面定时轮询热点状态，缓存短时间内的查询结果以减少对系统网络接口的重复访问。
const hotspotCacheTTL = 2 * time.Second

// HotspotOps 由调用方注入，避免本包绑定具体平台实现。
type HotspotOps struct {
	Query             func() (hotspot.Status, error)
	Start             func(hotspot.Config) (hotspot.Status, error)
	SaveConfig        func(hotspot.Config) (hotspot.Status, error)
	Stop              func() (hotspot.Status, error)
	SetClientBlocked  func(mac, ip string, blocked bool) error
	StartWired        func(publicGUID, privateGUID string) (hotspot.WiredRouterStatus, error)
	StopWired         func() (hotspot.WiredRouterStatus, error)
	ConfigureProxy    func(hotspot.ProxyBridgeConfig) (hotspot.ProxyBridgeStatus, error)
	ConfigureDNS      func(hotspot.DNSProtectionConfig) (hotspot.DNSProtectionStatus, error)
	ConfigureSecurity func(hotspot.SecurityConfig) (hotspot.RouterTelemetry, error)
	Elevate           func() error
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

func (h *hotspotState) invalidate() {
	h.at = time.Time{}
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

func writeHotspotErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, hotspot.ErrAdminRequired):
		writeErr(w, http.StatusForbidden, err)
	case errors.Is(err, hotspot.ErrUnsupported):
		writeErr(w, http.StatusNotImplemented, err)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}

func (s *Server) refreshAndWriteHotspot(w http.ResponseWriter, h *hotspotState) {
	h.invalidate()
	if h.ops.Query == nil {
		writeOK(w)
		return
	}
	st, err := h.ops.Query()
	if err != nil {
		writeHotspotErr(w, err)
		return
	}
	h.remember(st)
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleHotspot(w http.ResponseWriter, r *http.Request) {
	if !s.hotspotReady(w, r, http.MethodGet) {
		return
	}
	h := s.hotspot
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ops.Query == nil {
		writeErr(w, http.StatusNotImplemented, hotspot.ErrUnsupported)
		return
	}
	if time.Since(h.at) < hotspotCacheTTL {
		writeJSON(w, http.StatusOK, h.last)
		return
	}
	st, err := h.ops.Query()
	if err != nil {
		writeHotspotErr(w, err)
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
	cfg := hotspot.Config{
		SSID:     req.SSID,
		Password: req.Password,
		Band:     req.Band,
		SourceID: req.SourceID,
	}
	if err := cfg.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	h := s.hotspot
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ops.Start == nil {
		writeErr(w, http.StatusNotImplemented, hotspot.ErrUnsupported)
		return
	}
	st, err := h.ops.Start(cfg)
	if err != nil {
		writeHotspotErr(w, err)
		return
	}
	h.remember(st)
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleHotspotConfig(w http.ResponseWriter, r *http.Request) {
	if !s.hotspotReady(w, r, http.MethodPost) {
		return
	}
	var req api.HotspotStartRequest
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	cfg := hotspot.Config{
		SSID:     req.SSID,
		Password: req.Password,
		Band:     req.Band,
		SourceID: req.SourceID,
	}
	if err := cfg.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	h := s.hotspot
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ops.SaveConfig == nil {
		writeErr(w, http.StatusNotImplemented, hotspot.ErrUnsupported)
		return
	}
	st, err := h.ops.SaveConfig(cfg)
	if err != nil {
		writeHotspotErr(w, err)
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
	if h.ops.Stop == nil {
		writeErr(w, http.StatusNotImplemented, hotspot.ErrUnsupported)
		return
	}
	st, err := h.ops.Stop()
	if err != nil {
		writeHotspotErr(w, err)
		return
	}
	h.remember(st)
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleHotspotClientBlock(w http.ResponseWriter, r *http.Request) {
	if !s.hotspotReady(w, r, http.MethodPost) {
		return
	}
	var req api.HotspotClientBlockRequest
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.IP == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("缺少客户端 IP 地址"))
		return
	}
	h := s.hotspot
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ops.SetClientBlocked == nil {
		writeErr(w, http.StatusNotImplemented, hotspot.ErrUnsupported)
		return
	}
	if err := h.ops.SetClientBlocked(req.MAC, req.IP, req.Blocked); err != nil {
		writeHotspotErr(w, err)
		return
	}
	s.refreshAndWriteHotspot(w, h)
}

func (s *Server) handleHotspotWiredStart(w http.ResponseWriter, r *http.Request) {
	if !s.hotspotReady(w, r, http.MethodPost) {
		return
	}
	var req api.HotspotWiredStartRequest
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.PublicGUID == "" || req.PrivateGUID == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请选择共享来源网卡和目标有线网卡"))
		return
	}
	h := s.hotspot
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ops.StartWired == nil {
		writeErr(w, http.StatusNotImplemented, hotspot.ErrUnsupported)
		return
	}
	if _, err := h.ops.StartWired(req.PublicGUID, req.PrivateGUID); err != nil {
		writeHotspotErr(w, err)
		return
	}
	s.refreshAndWriteHotspot(w, h)
}

func (s *Server) handleHotspotWiredStop(w http.ResponseWriter, r *http.Request) {
	if !s.hotspotReady(w, r, http.MethodPost) {
		return
	}
	h := s.hotspot
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ops.StopWired == nil {
		writeErr(w, http.StatusNotImplemented, hotspot.ErrUnsupported)
		return
	}
	if _, err := h.ops.StopWired(); err != nil {
		writeHotspotErr(w, err)
		return
	}
	s.refreshAndWriteHotspot(w, h)
}

func (s *Server) handleHotspotProxy(w http.ResponseWriter, r *http.Request) {
	if !s.hotspotReady(w, r, http.MethodPost) {
		return
	}
	var req api.HotspotProxyRequest
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	h := s.hotspot
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ops.ConfigureProxy == nil {
		writeErr(w, http.StatusNotImplemented, hotspot.ErrUnsupported)
		return
	}
	if _, err := h.ops.ConfigureProxy(hotspot.ProxyBridgeConfig{
		Enabled:  req.Enabled,
		Port:     req.Port,
		Upstream: req.Upstream,
	}); err != nil {
		writeHotspotErr(w, err)
		return
	}
	s.refreshAndWriteHotspot(w, h)
}

func (s *Server) handleHotspotDNS(w http.ResponseWriter, r *http.Request) {
	if !s.hotspotReady(w, r, http.MethodPost) {
		return
	}
	var req api.HotspotDNSRequest
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Enabled {
		if _, err := hotspot.ResolveDNSPreset(req.Preset, req.CustomDNS); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	h := s.hotspot
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ops.ConfigureDNS == nil {
		writeErr(w, http.StatusNotImplemented, hotspot.ErrUnsupported)
		return
	}
	if _, err := h.ops.ConfigureDNS(hotspot.DNSProtectionConfig{
		Enabled:   req.Enabled,
		Preset:    req.Preset,
		CustomDNS: req.CustomDNS,
		AdBlock:   req.AdBlock,
	}); err != nil {
		writeHotspotErr(w, err)
		return
	}
	s.refreshAndWriteHotspot(w, h)
}

func (s *Server) handleHotspotSecurity(w http.ResponseWriter, r *http.Request) {
	if !s.hotspotReady(w, r, http.MethodPost) {
		return
	}
	var req api.HotspotSecurityRequest
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	h := s.hotspot
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ops.ConfigureSecurity == nil {
		writeErr(w, http.StatusNotImplemented, hotspot.ErrUnsupported)
		return
	}
	if _, err := h.ops.ConfigureSecurity(hotspot.SecurityConfig{
		HostShield:       req.HostShield,
		GuestIsolation:   req.GuestIsolation,
		EncryptedDNS:     req.EncryptedDNS,
		RebindingDefense: req.RebindingDefense,
	}); err != nil {
		writeHotspotErr(w, err)
		return
	}
	s.refreshAndWriteHotspot(w, h)
}

func (s *Server) handleHotspotElevate(w http.ResponseWriter, r *http.Request) {
	if !s.hotspotReady(w, r, http.MethodPost) {
		return
	}
	h := s.hotspot
	h.mu.Lock()
	elevate := h.ops.Elevate
	h.mu.Unlock()
	if elevate == nil {
		writeErr(w, http.StatusNotImplemented, hotspot.ErrUnsupported)
		return
	}
	if err := elevate(); err != nil {
		writeHotspotErr(w, err)
		return
	}
	writeOK(w)
}
