// Package webapi 提供桌面界面的后端：静态资源 + REST 接口 + SSE 事件流。
//
// 前端通过 http://127.0.0.1:<port> 访问，与桌面窗口共用同一个源，
// 因此不需要处理跨域。
package webapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Escapedurance/reversetether/internal/api"
	"github.com/Escapedurance/reversetether/internal/app"
	"github.com/Escapedurance/reversetether/internal/logs"
	"github.com/Escapedurance/reversetether/internal/relay"
)

const authCookieName = "rvt_token"

// Shutdown 会一直等「已建立但还没发出请求」的连接（浏览器和 Go 客户端都会预建连接），
// 最长 5 秒。本服务只服务本机，宽限期内没排空就直接强制关闭，不让退出被这类连接拖住。
const shutdownGrace = 200 * time.Millisecond

// GenerateToken 生成 256-bit 随机十六进制会话令牌。
func GenerateToken() (string, error) {
	var b [32]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		return "", fmt.Errorf("生成会话令牌失败: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// Server 是界面后端。
type Server struct {
	mgr *app.Manager
	hub *logs.Hub

	// autoStartGet / autoStartSet 由调用方注入，避免本包绑定具体的注册表实现。
	// get 返回 (已启用, 注册表里的命令行, 是否指向了别的 exe)。
	autoStartGet func() (bool, string, bool)
	autoStartSet func(bool) error

	hotspot *hotspotState

	assets    fs.FS
	bootID    string
	authMu    sync.RWMutex
	authToken string
	mux       *http.ServeMux
	srv       *http.Server
	ln        net.Listener
	closeOnce sync.Once
	done      chan struct{}
}

// SetAuthToken 配置本地管理接口的会话令牌。设置后除 /api/health 外的 /api/* 接口均需携带有效令牌。
func (s *Server) SetAuthToken(token string) {
	s.authMu.Lock()
	s.authToken = strings.TrimSpace(token)
	s.authMu.Unlock()
}

// AuthToken 返回当前配置的会话令牌（未启用时为空）。
func (s *Server) AuthToken() string {
	s.authMu.RLock()
	t := s.authToken
	s.authMu.RUnlock()
	return t
}

// SetAutoStart 注入开机自启的读写实现。传 nil 时界面上的开关会被隐藏。
func (s *Server) SetAutoStart(get func() (bool, string, bool), set func(bool) error) {
	s.autoStartGet = get
	s.autoStartSet = set
}

// New 创建服务。assets 是前端构建产物，为空时不提供静态资源。
func New(mgr *app.Manager, assets fs.FS) *Server {
	s := &Server{
		mgr:    mgr,
		hub:    mgr.Hub(),
		assets: assets,
		bootID: strconv.FormatInt(time.Now().UnixNano(), 10),
		done:   make(chan struct{}),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/start", s.handleStart)
	mux.HandleFunc("/api/stop", s.handleStop)
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/devices", s.handleDevices)
	mux.HandleFunc("/api/device/packages", s.handleDevicePackages)
	mux.HandleFunc("/api/attachments/check", s.handleCheckAttachments)
	mux.HandleFunc("/api/attachments/update", s.handleUpdateAttachments)
	mux.HandleFunc("/api/logs", s.handleLogs)
	mux.HandleFunc("/api/logs/clear", s.handleClearLogs)
	mux.HandleFunc("/api/diagnose", s.handleDiagnose)
	mux.HandleFunc("/api/rules/status", s.handleRulesStatus)
	mux.HandleFunc("/api/rules/update", s.handleRulesUpdate)
	mux.HandleFunc("/api/rules/reset", s.handleRulesReset)
	mux.HandleFunc("/api/autostart", s.handleAutoStart)
	mux.HandleFunc("/api/hotspot", s.handleHotspot)
	mux.HandleFunc("/api/hotspot/config", s.handleHotspotConfig)
	mux.HandleFunc("/api/hotspot/start", s.handleHotspotStart)
	mux.HandleFunc("/api/hotspot/stop", s.handleHotspotStop)
	mux.HandleFunc("/api/hotspot/client/block", s.handleHotspotClientBlock)
	mux.HandleFunc("/api/hotspot/wired/start", s.handleHotspotWiredStart)
	mux.HandleFunc("/api/hotspot/wired/stop", s.handleHotspotWiredStop)
	mux.HandleFunc("/api/hotspot/proxy", s.handleHotspotProxy)
	mux.HandleFunc("/api/hotspot/dns", s.handleHotspotDNS)
	mux.HandleFunc("/api/hotspot/security", s.handleHotspotSecurity)
	mux.HandleFunc("/api/hotspot/elevate", s.handleHotspotElevate)
	mux.HandleFunc("/api/events", s.handleEvents)
	if assets != nil {
		mux.Handle("/", s.staticHandler())
	}
	s.srv = &http.Server{
		Handler:           securityMiddleware(s.authMiddleware(mux)),
		ReadHeaderTimeout: 15 * time.Second,
	}
	s.mux = mux
	return s
}

// Handler 返回 HTTP 处理器，便于测试与嵌入其他服务。
func (s *Server) Handler() http.Handler {
	return s.srv.Handler
}

// Listen 在 addr 上监听并开始服务，返回实际地址。
func (s *Server) Listen(addr string) (string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	s.ln = ln
	go func() {
		_ = s.srv.Serve(ln)
	}()
	return ln.Addr().String(), nil
}

// Close 停止服务，先通知活跃 SSE 连接立即退出，避免 Shutdown 白等 2 秒超时。
func (s *Server) Close() {
	s.closeOnce.Do(func() {
		close(s.done)
	})
	ctx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	if err := s.srv.Shutdown(ctx); err != nil {
		_ = s.srv.Close()
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOK(w http.ResponseWriter) {
	writeJSON(w, http.StatusOK, api.Response{OK: true})
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, api.Response{OK: false, Error: err.Error()})
}

// handleHealth 是免鉴权的极简探活接口，仅供单实例检测使用，不暴露任何设备或配置信息。
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "app": "rvt"})
}

// authMiddleware 校验本机会话令牌，防止本机其他非法应用越权调用控制 API。
func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		expected := s.AuthToken()
		if expected == "" {
			next.ServeHTTP(w, r)
			return
		}

		// 单实例探活端点免鉴权。
		if r.URL.Path == "/api/health" {
			next.ServeHTTP(w, r)
			return
		}

		// 非 API 静态页面：若 URL 带有合法 ?token=...，种下 HttpOnly Cookie 并立即 302
		// 重定向至剥离 token 的干净路径，避免令牌残留在浏览器历史、Referer 或前端 JS 存储中。
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			if q := r.URL.Query().Get("token"); q != "" && tokenEqual(q, expected) {
				http.SetCookie(w, &http.Cookie{
					Name:     authCookieName,
					Value:    expected,
					Path:     "/",
					HttpOnly: true,
					SameSite: http.SameSiteStrictMode,
				})
				cleanURL := *r.URL
				qv := cleanURL.Query()
				qv.Del("token")
				cleanURL.RawQuery = qv.Encode()
				http.Redirect(w, r, cleanURL.RequestURI(), http.StatusFound)
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		if !s.requestAuthorized(r, expected) {
			writeErr(w, http.StatusUnauthorized, fmt.Errorf("未授权访问：缺少有效的会话令牌"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requestAuthorized(r *http.Request, expected string) bool {
	if h := strings.TrimSpace(r.Header.Get("X-RVT-Token")); h != "" && tokenEqual(h, expected) {
		return true
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		if tokenEqual(strings.TrimSpace(strings.TrimPrefix(auth, "Bearer ")), expected) {
			return true
		}
	}
	if c, err := r.Cookie(authCookieName); err == nil && c.Value != "" && tokenEqual(c.Value, expected) {
		return true
	}
	// EventSource 不支持自定义 Header，允许 /api/events GET 携带 ?token=。
	if r.URL.Path == "/api/events" && r.Method == http.MethodGet {
		if q := r.URL.Query().Get("token"); q != "" && tokenEqual(q, expected) {
			return true
		}
	}
	return false
}

func tokenEqual(got, expected string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}

// handleState 返回完整状态。
func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	writeJSON(w, http.StatusOK, s.state())
}

// state 在管理器状态之上补齐开机自启信息。
//
// SSE 每秒推一次状态，这里每秒都会读一次注册表。实测开销可以忽略，
// 换来的是「用户在别处改了启动项，界面一秒内就能反映」。
func (s *Server) state() api.State {
	st := s.mgr.State()
	if s.autoStartGet != nil {
		st.AutoStart, st.AutoStartCmd, st.AutoStartStale = s.autoStartGet()
	}
	return st
}

// handleAutoStart 开关开机自启。
func (s *Server) handleAutoStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	if s.autoStartSet == nil {
		writeErr(w, http.StatusNotImplemented, fmt.Errorf("当前平台不支持开机自启"))
		return
	}
	var req api.AutoStartRequest
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.autoStartSet(req.Enabled); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w)
}

// handleStart 启动共享。
func (s *Server) handleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	var req api.StartRequest
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := validateConfigInput(req.Mode, req.Port, req.DNS, req.WaitSec, req.Serial); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := validateRoutingInput(req.RouteMode, req.ProxyAddr); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.mgr.Start(req); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeOK(w)
}

// handleStop 停止共享（指定 serial 时仅停该设备，否则停全部会话）。
func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	var req api.StopRequest
	_ = decodeBody(w, r, &req)
	if err := validateSerialInput(req.Serial); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.mgr.StopSerial(req.Serial); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w)
}

// handleConfig 保存配置。
func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	var req api.ConfigRequest
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := validateConfigInput(req.Mode, req.Port, req.DNS, req.WaitSec, req.Serial); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := validateRoutingInput(req.RouteMode, req.ProxyAddr); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.mgr.SetConfig(api.Config(req))
	if req.Serial != "" {
		s.mgr.SetSerial(req.Serial)
	}
	writeOK(w)
}

// handleDevices 返回设备列表。
func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	writeJSON(w, http.StatusOK, s.mgr.ForceRefreshDevices())
}

// handleDevicePackages 返回指定设备上已安装的第三方应用包名列表（供分应用排除勾选）。
func (s *Server) handleDevicePackages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	serial := strings.TrimSpace(r.URL.Query().Get("serial"))
	if err := validateSerialInput(serial); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	pkgs, err := s.mgr.ListPackages(serial)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"packages": pkgs})
}

func (s *Server) handleCheckAttachments(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	var req api.CheckAttachmentsRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeBody(w, r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	if err := validateSerialInput(req.Serial); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	st := s.mgr.CheckAttachments(req.Serial)
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleUpdateAttachments(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	var req api.UpdateAttachmentRequest
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := validateSerialInput(req.Serial); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.Target) == "" {
		req.Target = "apk"
	}
	if err := s.mgr.UpdateAttachments(req); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeOK(w)
}

func validateSerialInput(serial string) error {
	if len(serial) > 128 || strings.ContainsAny(serial, " \t\r\n;|&$`\"'\\") {
		return fmt.Errorf("设备序列号格式非法")
	}
	return nil
}

func validateRoutingInput(mode api.RouteMode, proxyAddr string) error {
	switch mode {
	case "", api.RouteSmart, api.RouteProxy, api.RouteDirect:
	default:
		return fmt.Errorf("不支持的分流模式 %q", mode)
	}
	p := strings.TrimSpace(proxyAddr)
	if p != "" {
		if _, err := relay.ParseUpstreamAddr(p); err != nil {
			return err
		}
	}
	return nil
}

// handleClearLogs 清空历史日志缓冲。
func (s *Server) handleClearLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	s.hub.Clear()
	writeOK(w)
}

// handleDiagnose 执行一键网络链路体检。
func (s *Server) handleDiagnose(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	writeJSON(w, http.StatusOK, s.mgr.Diagnose())
}

// handleRulesStatus 返回当前中继分流规则库统计状态。
func (s *Server) handleRulesStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	writeJSON(w, http.StatusOK, s.mgr.RulesStatus())
}

// handleRulesUpdate 在线拉取最新开源中国大陆分流规则并热生效。
func (s *Server) handleRulesUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	st, err := s.mgr.UpdateRules(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handleRulesReset 清除外部缓存并恢复内置分流规则。
func (s *Server) handleRulesReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	st, err := s.mgr.ResetRules()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handleLogs 返回历史日志。since 为空时返回全部。
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	var since time.Time
	if v := r.URL.Query().Get("since"); v != "" {
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			since = t
		}
	}
	entries := s.hub.Since(since)
	out := make([]api.LogEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, api.LogEntry{
			Time:    e.Time,
			Level:   string(e.Level),
			Message: e.Message,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// handleEvents 是 SSE 事件流，推送状态与日志。
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("当前连接不支持事件流"))
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	logCh, cancel := s.hub.Subscribe()
	defer cancel()

	send := func(event string, data any) bool {
		b, err := json.Marshal(data)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	// 先推一次完整状态，避免前端刚连上时界面空白。
	if !send("state", s.state()) {
		return
	}
	// 发送实例启动标识：开发态热重载时前端据此识别后端已重启并自动刷新。
	if !send("boot", map[string]string{"id": s.bootID}) {
		return
	}
	// 历史日志也补一次。
	for _, e := range s.hub.Since(time.Time{}) {
		if !send("log", api.LogEntry{Time: e.Time, Level: string(e.Level), Message: e.Message}) {
			return
		}
	}

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-r.Context().Done():
			return
		case e, ok := <-logCh:
			if !ok {
				return
			}
			if !send("log", api.LogEntry{Time: e.Time, Level: string(e.Level), Message: e.Message}) {
				return
			}
		case <-ticker.C:
			if !send("state", s.state()) {
				return
			}
		}
	}
}

// staticHandler 提供前端静态资源，并对未知路径回退到 index.html（单页应用路由）。
func (s *Server) staticHandler() http.Handler {
	fileServer := http.FileServer(http.FS(s.assets))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}
		if f, err := s.assets.Open(path); err == nil {
			_ = f.Close()
			if strings.HasPrefix(path, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			fileServer.ServeHTTP(w, r)
			return
		}
		// 单页应用：任何未知路径都回退到 index.html。
		w.Header().Set("Cache-Control", "no-cache")
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/"
		fileServer.ServeHTTP(w, r2)
	})
}

// decodeBody 解析请求体，限制最大 64 KiB 防止超大包耗尽内存，空体视为零值。
func decodeBody(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		if err == io.EOF {
			return nil
		}
		return fmt.Errorf("请求体解析失败: %w", err)
	}
	return nil
}

// securityMiddleware 防御 DNS 重绑定、跨站请求伪造（CSRF）与常见响应头风险。
func securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}

		if r.Host != "" && !isLoopbackHost(r.Host) {
			writeErr(w, http.StatusForbidden, fmt.Errorf("禁止非本机 Host 访问"))
			return
		}

		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" {
				writeErr(w, http.StatusForbidden, fmt.Errorf("拒绝跨站请求"))
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" && !isLoopbackOrigin(origin) {
				writeErr(w, http.StatusForbidden, fmt.Errorf("拒绝非本机 Origin 请求"))
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

func isLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return isLoopbackHost(u.Host)
}

func validateConfigInput(mode api.Mode, port int, dns string, waitSec int, serial string) error {
	switch mode {
	case "", api.ModeAPK:
	default:
		return fmt.Errorf("未知的模式 %q（仅支持 apk）", mode)
	}
	if port < 0 || port > 65535 {
		return fmt.Errorf("端口 %d 超出有效范围 (0-65535)", port)
	}
	if waitSec < 0 || waitSec > 300 {
		return fmt.Errorf("等待超时 %d 秒超出范围 (0-300)", waitSec)
	}
	if dns = strings.TrimSpace(dns); dns != "" && net.ParseIP(dns) == nil {
		return fmt.Errorf("无效的 DNS IP 地址: %q", dns)
	}
	for i := 0; i < len(serial); i++ {
		c := serial[i]
		if c <= ' ' || c == ';' || c == '|' || c == '&' || c == '$' || c == '`' || c == '"' || c == '\'' {
			return fmt.Errorf("设备序列号包含非法字符")
		}
	}
	return nil
}
