package hotspot

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	helperTokenHeader = "X-RVT-Helper-Token"
	helperMaxBodySize = 64 * 1024
)

type helperBootstrap struct {
	Token     string `json:"token"`
	ParentPID int    `json:"parentPid"`
}

type helperReady struct {
	Addr string `json:"addr"`
}

type helperEnvelope[T any] struct {
	Result T      `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

type helperClientBlockReq struct {
	MAC     string `json:"mac"`
	IP      string `json:"ip"`
	Blocked bool   `json:"blocked"`
}

type helperWiredStartReq struct {
	PublicGUID  string `json:"publicGuid"`
	PrivateGUID string `json:"privateGuid"`
}

type helperPingResp struct {
	IsAdmin bool `json:"isAdmin"`
}

func generateHelperToken() (string, error) {
	var b [32]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// HelperServer 是在独立提权进程中运行的最小权限热点 RPC 服务端。
// 仅监听 127.0.0.1 随机端口，所有请求均校验一次性 256-bit 令牌。
type HelperServer struct {
	mgr    *Manager
	token  string
	srv    *http.Server
	ln     net.Listener
	doneCh chan struct{}
	once   sync.Once
}

// NewHelperServer 创建受令牌保护的热点提权 RPC 服务端。
func NewHelperServer(mgr *Manager, token string) (*HelperServer, error) {
	if mgr == nil {
		return nil, errors.New("hotspot helper: manager is nil")
	}
	if len(token) < 32 {
		return nil, errors.New("hotspot helper: token too short")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	hs := &HelperServer{
		mgr:    mgr,
		token:  token,
		ln:     ln,
		doneCh: make(chan struct{}),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/rpc/ping", hs.handlePing)
	mux.HandleFunc("/rpc/query", hs.handleQuery)
	mux.HandleFunc("/rpc/saveConfig", hs.handleSaveConfig)
	mux.HandleFunc("/rpc/start", hs.handleStart)
	mux.HandleFunc("/rpc/stop", hs.handleStop)
	mux.HandleFunc("/rpc/setClientBlocked", hs.handleSetClientBlocked)
	mux.HandleFunc("/rpc/startWired", hs.handleStartWired)
	mux.HandleFunc("/rpc/stopWired", hs.handleStopWired)
	mux.HandleFunc("/rpc/configureProxyBridge", hs.handleConfigureProxyBridge)
	mux.HandleFunc("/rpc/configureDNSProtection", hs.handleConfigureDNSProtection)
	mux.HandleFunc("/rpc/configureSecurity", hs.handleConfigureSecurity)
	mux.HandleFunc("/rpc/shutdown", hs.handleShutdown)

	hs.srv = &http.Server{
		Handler:           hs.authMiddleware(mux),
		ReadHeaderTimeout: 5 * time.Second,
	}
	return hs, nil
}

// Addr 返回服务端实际监听地址（127.0.0.1:<port>）。
func (s *HelperServer) Addr() string {
	return s.ln.Addr().String()
}

// Serve 阻塞运行 RPC 服务直到收到 shutdown 请求或外部关闭。
func (s *HelperServer) Serve() error {
	err := s.srv.Serve(s.ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Close 优雅停止 RPC 服务并释放热点与防火墙策略。
func (s *HelperServer) Close() {
	s.once.Do(func() {
		close(s.doneCh)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.srv.Shutdown(ctx)
		s.mgr.Shutdown()
	})
}

func (s *HelperServer) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeHelperResp[any](w, http.StatusMethodNotAllowed, nil, errors.New("method not allowed"))
			return
		}
		got := strings.TrimSpace(r.Header.Get(helperTokenHeader))
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			writeHelperResp[any](w, http.StatusUnauthorized, nil, errors.New("unauthorized helper request"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func decodeHelperBody[T any](r *http.Request, dst *T) error {
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, helperMaxBodySize+1))
	if err != nil {
		return err
	}
	if len(body) > helperMaxBodySize {
		return errors.New("request body too large")
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	return json.Unmarshal(body, dst)
}

func writeHelperResp[T any](w http.ResponseWriter, code int, res T, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	env := helperEnvelope[T]{Result: res}
	if err != nil {
		env.Error = err.Error()
	}
	_ = json.NewEncoder(w).Encode(env)
}

func (s *HelperServer) handlePing(w http.ResponseWriter, _ *http.Request) {
	writeHelperResp(w, http.StatusOK, helperPingResp{IsAdmin: s.mgr.IsAdmin()}, nil)
}

func (s *HelperServer) handleQuery(w http.ResponseWriter, _ *http.Request) {
	st, err := s.mgr.Query()
	writeHelperResp(w, http.StatusOK, st, err)
}

func (s *HelperServer) handleSaveConfig(w http.ResponseWriter, r *http.Request) {
	var cfg Config
	if err := decodeHelperBody(r, &cfg); err != nil {
		writeHelperResp(w, http.StatusBadRequest, Status{}, err)
		return
	}
	st, err := s.mgr.SaveConfig(cfg)
	writeHelperResp(w, http.StatusOK, st, err)
}

func (s *HelperServer) handleStart(w http.ResponseWriter, r *http.Request) {
	var cfg Config
	if err := decodeHelperBody(r, &cfg); err != nil {
		writeHelperResp(w, http.StatusBadRequest, Status{}, err)
		return
	}
	st, err := s.mgr.Start(cfg)
	writeHelperResp(w, http.StatusOK, st, err)
}

func (s *HelperServer) handleStop(w http.ResponseWriter, _ *http.Request) {
	st, err := s.mgr.Stop()
	writeHelperResp(w, http.StatusOK, st, err)
}

func (s *HelperServer) handleSetClientBlocked(w http.ResponseWriter, r *http.Request) {
	var req helperClientBlockReq
	if err := decodeHelperBody(r, &req); err != nil {
		writeHelperResp[any](w, http.StatusBadRequest, nil, err)
		return
	}
	err := s.mgr.SetClientBlocked(req.MAC, req.IP, req.Blocked)
	writeHelperResp[any](w, http.StatusOK, nil, err)
}

func (s *HelperServer) handleStartWired(w http.ResponseWriter, r *http.Request) {
	var req helperWiredStartReq
	if err := decodeHelperBody(r, &req); err != nil {
		writeHelperResp(w, http.StatusBadRequest, WiredRouterStatus{}, err)
		return
	}
	st, err := s.mgr.StartWired(req.PublicGUID, req.PrivateGUID)
	writeHelperResp(w, http.StatusOK, st, err)
}

func (s *HelperServer) handleStopWired(w http.ResponseWriter, _ *http.Request) {
	st, err := s.mgr.StopWired()
	writeHelperResp(w, http.StatusOK, st, err)
}

func (s *HelperServer) handleConfigureProxyBridge(w http.ResponseWriter, r *http.Request) {
	var cfg ProxyBridgeConfig
	if err := decodeHelperBody(r, &cfg); err != nil {
		writeHelperResp(w, http.StatusBadRequest, ProxyBridgeStatus{}, err)
		return
	}
	st, err := s.mgr.ConfigureProxyBridge(cfg)
	writeHelperResp(w, http.StatusOK, st, err)
}

func (s *HelperServer) handleConfigureDNSProtection(w http.ResponseWriter, r *http.Request) {
	var cfg DNSProtectionConfig
	if err := decodeHelperBody(r, &cfg); err != nil {
		writeHelperResp(w, http.StatusBadRequest, DNSProtectionStatus{}, err)
		return
	}
	st, err := s.mgr.ConfigureDNSProtection(cfg)
	writeHelperResp(w, http.StatusOK, st, err)
}

func (s *HelperServer) handleConfigureSecurity(w http.ResponseWriter, r *http.Request) {
	var cfg SecurityConfig
	if err := decodeHelperBody(r, &cfg); err != nil {
		writeHelperResp(w, http.StatusBadRequest, RouterTelemetry{}, err)
		return
	}
	st, err := s.mgr.ConfigureSecurity(cfg)
	writeHelperResp(w, http.StatusOK, st, err)
}

func (s *HelperServer) handleShutdown(w http.ResponseWriter, _ *http.Request) {
	writeHelperResp[any](w, http.StatusOK, nil, nil)
	go func() {
		time.Sleep(50 * time.Millisecond)
		s.Close()
	}()
}

// RunHelper 作为独立的管理员提权辅助进程运行，仅承载热点与系统网络策略，不启动 UI/ADB/中继。
// 读取一次性引导文件后立即删除，并监听父进程退出以自动清理防火墙/NAT 规则。
func RunHelper(bootstrapPath string, upstreamDetector func() string) error {
	if strings.TrimSpace(bootstrapPath) == "" {
		return errors.New("hotspot helper: bootstrap path is required")
	}
	raw, err := os.ReadFile(bootstrapPath)
	_ = os.Remove(bootstrapPath)
	if err != nil {
		return fmt.Errorf("hotspot helper: read bootstrap: %w", err)
	}
	var boot helperBootstrap
	if err := json.Unmarshal(raw, &boot); err != nil {
		return fmt.Errorf("hotspot helper: parse bootstrap: %w", err)
	}

	// 提权辅助进程启动时先幂等清理上次崩溃遗留的防火墙规则。
	ReconcileStaleFirewallRules()
	mgr := NewManager(upstreamDetector)
	srv, err := NewHelperServer(mgr, boot.Token)
	if err != nil {
		return err
	}

	readyBytes, _ := json.Marshal(helperReady{Addr: srv.Addr()})
	readyPath := bootstrapPath + ".ready"
	tmpPath := readyPath + ".tmp"
	if err := os.WriteFile(tmpPath, readyBytes, 0o600); err != nil {
		srv.Close()
		return err
	}
	if err := os.Rename(tmpPath, readyPath); err != nil {
		_ = os.Remove(tmpPath)
		srv.Close()
		return err
	}

	if boot.ParentPID > 0 {
		go watchParentExit(boot.ParentPID, srv.Close)
	}
	return srv.Serve()
}

// helperClient 是非提权主进程访问提权辅助进程的 RPC 客户端。
type helperClient struct {
	addr  string
	token string
	http  *http.Client
}

func newHelperClient(addr, token string) *helperClient {
	return &helperClient{
		addr:  addr,
		token: token,
		http: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

func helperCall[Req any, Resp any](c *helperClient, method string, req Req) (Resp, error) {
	var zero Resp
	payload, err := json.Marshal(req)
	if err != nil {
		return zero, err
	}
	httpReq, err := http.NewRequest(http.MethodPost, "http://"+c.addr+"/rpc/"+method, bytes.NewReader(payload))
	if err != nil {
		return zero, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set(helperTokenHeader, c.token)

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return zero, err
	}
	defer resp.Body.Close()

	var env helperEnvelope[Resp]
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&env); err != nil {
		return zero, fmt.Errorf("hotspot helper decode %s: %w", method, err)
	}
	if resp.StatusCode >= 400 {
		if env.Error != "" {
			return zero, errors.New(env.Error)
		}
		return zero, fmt.Errorf("hotspot helper %s: HTTP %d", method, resp.StatusCode)
	}
	if env.Error != "" {
		return env.Result, errors.New(env.Error)
	}
	return env.Result, nil
}

func (c *helperClient) Ping() (bool, error) {
	res, err := helperCall[struct{}, helperPingResp](c, "ping", struct{}{})
	if err != nil {
		return false, err
	}
	return res.IsAdmin, nil
}

func (c *helperClient) Shutdown() {
	_, _ = helperCall[struct{}, struct{}](c, "shutdown", struct{}{})
}

//nolint:unused // 仅在 Windows 平台使用
func helperBootstrapPath() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(dir) == "" {
		dir = os.TempDir()
	}
	base := filepath.Join(dir, "rvt")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(base, fmt.Sprintf("hotspot-helper-%d-%d.json", os.Getpid(), time.Now().UnixNano())), nil
}
