package relay

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RulesStatus 描述当前中继生效的中国大陆域名与 GeoIP-CN 规则库状态。
type RulesStatus struct {
	UsingExternal bool      `json:"usingExternal"`
	DomainCount   int       `json:"domainCount"`
	CIDRCount     int       `json:"cidrCount"`
	UpdatedAt     time.Time `json:"updatedAt,omitempty"`
	Source        string    `json:"source"`
}

type rulesMeta struct {
	UpdatedAt   time.Time `json:"updatedAt"`
	DomainCount int       `json:"domainCount"`
	CIDRCount   int       `json:"cidrCount"`
	Source      string    `json:"source"`
}

const (
	rulesDirName        = "rules"
	directDomainsFile   = "direct-domains.txt"
	geoIPCNFile         = "geoip-cn.txt"
	rulesMetaFile       = "meta.json"
	maxRuleDownloadSize = 16 << 20 // 16 MiB 防异常大响应
	minExternalDomains  = 500
	minExternalCIDRs    = 500
)

var (
	// 默认开源规则库镜像（jsDelivr 优先，GitHub Raw 兜底）。
	defaultDirectDomainURLs = []string{
		"https://cdn.jsdelivr.net/gh/Loyalsoldier/v2ray-rules-dat@release/direct-list.txt",
		"https://raw.githubusercontent.com/Loyalsoldier/v2ray-rules-dat/release/direct-list.txt",
	}
	defaultGeoIPCNURLs = []string{
		"https://cdn.jsdelivr.net/gh/17mon/china_ip_list@master/china_ip_list.txt",
		"https://raw.githubusercontent.com/17mon/china_ip_list/master/china_ip_list.txt",
	}

	dynamicDirectDomains atomic.Pointer[map[string]struct{}]
	dynamicGeoIPCN       atomic.Pointer[[]ipv4Range]

	rulesStateMu     sync.RWMutex
	rulesMetaState   rulesMeta
	rulesDirOverride string
)

func rulesCacheDir() (string, error) {
	rulesStateMu.RLock()
	override := rulesDirOverride
	rulesStateMu.RUnlock()
	if override != "" {
		return override, nil
	}
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "rvt", rulesDirName), nil
}

// GetRulesStatus 返回当前生效的分流规则库统计信息。
func GetRulesStatus() RulesStatus {
	rulesStateMu.RLock()
	meta := rulesMetaState
	rulesStateMu.RUnlock()

	extDomains := dynamicDirectDomains.Load()
	extCIDRs := dynamicGeoIPCN.Load()
	if extDomains != nil && extCIDRs != nil {
		src := meta.Source
		if src == "" {
			src = "Loyalsoldier/direct-list + 17mon/china_ip_list"
		}
		return RulesStatus{
			UsingExternal: true,
			DomainCount:   len(*extDomains),
			CIDRCount:     len(*extCIDRs),
			UpdatedAt:     meta.UpdatedAt,
			Source:        src,
		}
	}
	return RulesStatus{
		UsingExternal: false,
		DomainCount:   len(domesticSuffixSet),
		CIDRCount:     len(geoIPCNRanges),
		Source:        "内置精简规则",
	}
}

// LoadCachedRules 从本地用户配置目录静默加载已下载的开源分流规则（无缓存或损坏时静默回退内置规则）。
func LoadCachedRules() bool {
	dir, err := rulesCacheDir()
	if err != nil {
		return false
	}
	domRaw, err := os.ReadFile(filepath.Join(dir, directDomainsFile))
	if err != nil {
		return false
	}
	cidrRaw, err := os.ReadFile(filepath.Join(dir, geoIPCNFile))
	if err != nil {
		return false
	}

	domains := parseDirectDomainsText(strings.NewReader(string(domRaw)))
	ranges := parseCIDRListText(strings.NewReader(string(cidrRaw)))
	if len(domains) < minExternalDomains || len(ranges) < minExternalCIDRs {
		return false
	}
	mergeBuiltinDomesticDomains(domains)

	var meta rulesMeta
	if rawMeta, err := os.ReadFile(filepath.Join(dir, rulesMetaFile)); err == nil {
		_ = json.Unmarshal(rawMeta, &meta)
	}
	if meta.Source == "" {
		meta.Source = "Loyalsoldier/direct-list + 17mon/china_ip_list"
	}
	meta.DomainCount = len(domains)
	meta.CIDRCount = len(ranges)

	applyDynamicRules(domains, ranges, meta)
	return true
}

// ResetCachedRules 清除本地外部规则缓存并立即恢复内置精简规则。
func ResetCachedRules() error {
	dynamicDirectDomains.Store(nil)
	dynamicGeoIPCN.Store(nil)
	rulesStateMu.Lock()
	rulesMetaState = rulesMeta{}
	rulesStateMu.Unlock()

	dir, err := rulesCacheDir()
	if err != nil {
		return nil
	}
	for _, name := range []string{directDomainsFile, geoIPCNFile, rulesMetaFile} {
		_ = os.Remove(filepath.Join(dir, name))
	}
	return nil
}

// UpdateOnlineRules 从开源规则仓库拉取最新中国大陆域名与 GeoIP-CN 列表，校验通过后落盘并热生效。
// upstreamProxy 为可选本机代理地址（如 127.0.0.1:7890），用于在直连 GitHub/CDN 失败时自动回退代理下载。
func UpdateOnlineRules(ctx context.Context, upstreamProxy string) (RulesStatus, error) {
	return updateOnlineRulesFrom(ctx, defaultDirectDomainURLs, defaultGeoIPCNURLs, upstreamProxy, minExternalDomains, minExternalCIDRs)
}

func updateOnlineRulesFrom(
	ctx context.Context,
	domainURLs []string,
	cidrURLs []string,
	upstreamProxy string,
	minDom int,
	minCIDR int,
) (RulesStatus, error) {
	domBody, err := fetchFirstValid(ctx, domainURLs, upstreamProxy)
	if err != nil {
		return GetRulesStatus(), fmt.Errorf("下载国内域名规则失败: %w", err)
	}
	domains := parseDirectDomainsText(strings.NewReader(domBody))
	if len(domains) < minDom {
		return GetRulesStatus(), fmt.Errorf("域名规则条目数过少（仅解析出 %d 条，低于安全阈值 %d），已拒绝覆盖", len(domains), minDom)
	}

	cidrBody, err := fetchFirstValid(ctx, cidrURLs, upstreamProxy)
	if err != nil {
		return GetRulesStatus(), fmt.Errorf("下载国内 GeoIP-CN 规则失败: %w", err)
	}
	ranges := parseCIDRListText(strings.NewReader(cidrBody))
	if len(ranges) < minCIDR {
		return GetRulesStatus(), fmt.Errorf("GeoIP-CN 网段数过少（仅解析出 %d 段，低于安全阈值 %d），已拒绝覆盖", len(ranges), minCIDR)
	}

	mergeBuiltinDomesticDomains(domains)

	dir, err := rulesCacheDir()
	if err != nil {
		return GetRulesStatus(), fmt.Errorf("获取规则缓存目录失败: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return GetRulesStatus(), fmt.Errorf("创建规则缓存目录失败: %w", err)
	}

	meta := rulesMeta{
		UpdatedAt:   time.Now(),
		DomainCount: len(domains),
		CIDRCount:   len(ranges),
		Source:      "Loyalsoldier/direct-list + 17mon/china_ip_list",
	}
	metaBytes, _ := json.MarshalIndent(meta, "", "  ")

	if err := writeFileAtomic(filepath.Join(dir, directDomainsFile), []byte(domBody)); err != nil {
		return GetRulesStatus(), fmt.Errorf("保存域名规则失败: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(dir, geoIPCNFile), []byte(cidrBody)); err != nil {
		return GetRulesStatus(), fmt.Errorf("保存 GeoIP 规则失败: %w", err)
	}
	_ = writeFileAtomic(filepath.Join(dir, rulesMetaFile), metaBytes)

	applyDynamicRules(domains, ranges, meta)
	return GetRulesStatus(), nil
}

func applyDynamicRules(domains map[string]struct{}, ranges []ipv4Range, meta rulesMeta) {
	domCopy := domains
	rangeCopy := ranges
	dynamicDirectDomains.Store(&domCopy)
	dynamicGeoIPCN.Store(&rangeCopy)
	rulesStateMu.Lock()
	rulesMetaState = meta
	rulesStateMu.Unlock()
}

func mergeBuiltinDomesticDomains(target map[string]struct{}) {
	for s := range domesticSuffixSet {
		target[s] = struct{}{}
	}
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// parseDirectDomainsText 解析 Loyalsoldier direct-list.txt / Clash 域名规则纯文本。
// 兼容裸域名、`domain:xxx`、`full:xxx`、`DOMAIN-SUFFIX,xxx`、`+.xxx` 格式，自动忽略注释与正则/关键字行。
func parseDirectDomainsText(r io.Reader) map[string]struct{} {
	set := make(map[string]struct{}, 4096)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		// 剥离行尾注释
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		switch {
		case strings.HasPrefix(lower, "regexp:") || strings.HasPrefix(lower, "keyword:") || strings.HasPrefix(lower, "include:"):
			continue
		case strings.HasPrefix(lower, "domain:"):
			lower = strings.TrimPrefix(lower, "domain:")
		case strings.HasPrefix(lower, "full:"):
			lower = strings.TrimPrefix(lower, "full:")
		case strings.HasPrefix(lower, "domain-suffix,"):
			rest := strings.TrimPrefix(lower, "domain-suffix,")
			if comma := strings.IndexByte(rest, ','); comma >= 0 {
				rest = rest[:comma]
			}
			lower = rest
		case strings.HasPrefix(lower, "domain,"):
			rest := strings.TrimPrefix(lower, "domain,")
			if comma := strings.IndexByte(rest, ','); comma >= 0 {
				rest = rest[:comma]
			}
			lower = rest
		}
		// 去掉常见属性后缀（如 @cn）与通配前缀
		if at := strings.IndexByte(lower, '@'); at >= 0 {
			lower = strings.TrimSpace(lower[:at])
		}
		lower = strings.TrimPrefix(lower, "+.")
		lower = strings.TrimPrefix(lower, "*.")
		lower = strings.TrimPrefix(lower, ".")
		lower = strings.TrimSuffix(lower, ".")
		if isValidDomainRule(lower) {
			set[lower] = struct{}{}
		}
	}
	return set
}

func isValidDomainRule(d string) bool {
	if len(d) < 3 || len(d) > 253 || !strings.ContainsRune(d, '.') || isNumericHost(d) {
		return false
	}
	for i := 0; i < len(d); i++ {
		c := d[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

// parseCIDRListText 解析纯文本 IPv4 CIDR 列表（每行一个 x.x.x.x/mask，或 Clash IP-CIDR,x.x.x.x/mask）。
func parseCIDRListText(r io.Reader) []ipv4Range {
	var cidrs []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		upper := strings.ToUpper(line)
		if strings.HasPrefix(upper, "IP-CIDR,") {
			rest := line[len("IP-CIDR,"):]
			if comma := strings.IndexByte(rest, ','); comma >= 0 {
				rest = rest[:comma]
			}
			line = strings.TrimSpace(rest)
		}
		if strings.Contains(line, "/") {
			cidrs = append(cidrs, line)
		}
	}
	if len(cidrs) == 0 {
		return nil
	}
	return buildGeoIPRanges(cidrs)
}

func fetchFirstValid(ctx context.Context, urls []string, upstreamProxy string) (string, error) {
	var clients []*http.Client
	// 优先尝试直连（jsDelivr 国内通常直连最快）；若配置了上游代理，再追加代理客户端兜底。
	clients = append(clients, newRuleHTTPClient(""))
	if strings.TrimSpace(upstreamProxy) != "" {
		if c := newRuleHTTPClient(upstreamProxy); c != nil {
			clients = append(clients, c)
		}
	}

	var lastErr error
	for _, client := range clients {
		for _, rawURL := range urls {
			body, err := fetchTextURL(ctx, client, rawURL)
			if err == nil {
				return body, nil
			}
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("未配置有效的规则下载地址")
	}
	return "", lastErr
}

func newRuleHTTPClient(upstreamProxy string) *http.Client {
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   8 * time.Second,
			KeepAlive: 15 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout: 8 * time.Second,
	}
	if strings.TrimSpace(upstreamProxy) != "" {
		spec, err := ParseUpstreamAddr(upstreamProxy)
		if err != nil || spec.HostPort == "" {
			return nil
		}
		if spec.Scheme == "http" {
			u := &url.URL{Scheme: "http", Host: spec.HostPort}
			if spec.HasAuth() {
				u.User = url.UserPassword(spec.Username, spec.Password)
			}
			tr.Proxy = http.ProxyURL(u)
		} else {
			// SOCKS5 代理通过 dialSOCKS5TCP 建立底层连接
			tr.DialContext = func(_ context.Context, _, addr string) (net.Conn, error) {
				tmp := &Server{dialer: net.Dialer{Timeout: 8 * time.Second}}
				return tmp.dialSOCKS5TCP(spec, addr)
			}
		}
	}
	return &http.Client{
		Transport: tr,
		Timeout:   20 * time.Second,
	}
}

func fetchTextURL(ctx context.Context, client *http.Client, rawURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "ReverseTether-RulesUpdater/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d (%s)", resp.StatusCode, rawURL)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRuleDownloadSize+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxRuleDownloadSize {
		return "", fmt.Errorf("规则文件超过上限 16 MiB")
	}
	return string(data), nil
}
