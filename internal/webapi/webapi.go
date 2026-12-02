// Package webapi 提供桌面界面的后端：静态资源 + REST 接口 + SSE 事件流。
//
// 前端通过 http://127.0.0.1:<port> 访问，与桌面窗口共用同一个源，
// 因此不需要处理跨域。
package webapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Escapedurance/reversetether/internal/api"
	"github.com/Escapedurance/reversetether/internal/app"
	"github.com/Escapedurance/reversetether/internal/logs"
)

// Server 是界面后端。
type Server struct {
	mgr *app.Manager
	hub *logs.Hub

	// autoStartGet / autoStartSet 由调用方注入，避免本包绑定具体的注册表实现。
	// get 返回 (已启用, 注册表里的命令行, 是否指向了别的 exe)。
	autoStartGet func() (bool, string, bool)
	autoStartSet func(bool) error

	assets fs.FS
	mux    *http.ServeMux
	srv    *http.Server
	ln     net.Listener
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
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/start", s.handleStart)
	mux.HandleFunc("/api/stop", s.handleStop)
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/devices", s.handleDevices)
	mux.HandleFunc("/api/logs", s.handleLogs)
	mux.HandleFunc("/api/autostart", s.handleAutoStart)
	mux.HandleFunc("/api/events", s.handleEvents)
	if assets != nil {
		mux.Handle("/", s.staticHandler())
	}
	s.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
	}
	s.mux = mux
	return s
}

// Handler 返回 HTTP 处理器，便于测试与嵌入其他服务。
func (s *Server) Handler() http.Handler {
	return s.mux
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

// Close 停止服务。
func (s *Server) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.srv.Shutdown(ctx)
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
	if err := decodeBody(r, &req); err != nil {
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
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.mgr.Start(req); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeOK(w)
}

// handleStop 停止共享。
func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("不支持的方法 %s", r.Method))
		return
	}
	var req api.StopRequest
	_ = decodeBody(r, &req)
	if err := s.mgr.Stop(); err != nil {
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
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.mgr.SetConfig(api.Config{
		Mode:    req.Mode,
		Port:    req.Port,
		Proxy:   req.Proxy,
		DNS:     req.DNS,
		WaitSec: req.WaitSec,
		Serial:  req.Serial,
	})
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
	writeJSON(w, http.StatusOK, s.mgr.RefreshDevices())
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
			f.Close()
			fileServer.ServeHTTP(w, r)
			return
		}
		// 单页应用：任何未知路径都回退到 index.html。
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/"
		fileServer.ServeHTTP(w, r2)
	})
}

// decodeBody 解析请求体，空体视为零值。
func decodeBody(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		if err.Error() == "EOF" {
			return nil
		}
		return fmt.Errorf("请求体解析失败: %w", err)
	}
	return nil
}
