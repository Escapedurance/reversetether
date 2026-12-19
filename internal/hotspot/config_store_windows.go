//go:build windows

package hotspot

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cryptprotectUIForbidden = 0x1
)

var (
	modCrypt32             = windows.NewLazySystemDLL("crypt32.dll")
	procCryptProtectData   = modCrypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = modCrypt32.NewProc("CryptUnprotectData")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func dpapiProtect(plain []byte) (string, error) {
	if len(plain) == 0 {
		return "", nil
	}
	in := dataBlob{
		cbData: uint32(len(plain)),
		pbData: &plain[0],
	}
	var out dataBlob
	r1, _, err := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0, 0, 0, 0,
		cryptprotectUIForbidden,
		uintptr(unsafe.Pointer(&out)),
	)
	if r1 == 0 {
		return "", fmt.Errorf("DPAPI 加密密码失败: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.pbData)))
	enc := make([]byte, out.cbData)
	copy(enc, unsafe.Slice(out.pbData, out.cbData))
	return base64.StdEncoding.EncodeToString(enc), nil
}

func dpapiUnprotect(encoded string) (string, error) {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) == 0 {
		return "", err
	}
	in := dataBlob{
		cbData: uint32(len(raw)),
		pbData: &raw[0],
	}
	var out dataBlob
	r1, _, callErr := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0, 0, 0, 0,
		cryptprotectUIForbidden,
		uintptr(unsafe.Pointer(&out)),
	)
	if r1 == 0 {
		return "", fmt.Errorf("DPAPI 解密密码失败: %w", callErr)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.pbData)))
	dec := make([]byte, out.cbData)
	copy(dec, unsafe.Slice(out.pbData, out.cbData))
	return string(dec), nil
}

type persistedHotspotFile struct {
	SSID        string `json:"ssid"`
	PasswordEnc string `json:"passwordEnc"`
	Band        string `json:"band,omitempty"`
	SourceID    string `json:"sourceId,omitempty"`
}

var (
	configStoreMu     sync.Mutex
	configStoreLoaded bool
	configStoreCache  Config
)

func hotspotConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("定位用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "ReverseTether", "hotspot_config.json"), nil
}

func loadPersistedConfig() Config {
	configStoreMu.Lock()
	defer configStoreMu.Unlock()
	if configStoreLoaded {
		return configStoreCache
	}
	configStoreLoaded = true

	p, err := hotspotConfigPath()
	if err != nil {
		return Config{}
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return Config{}
	}
	var disk persistedHotspotFile
	if err := json.Unmarshal(data, &disk); err != nil {
		return Config{}
	}
	pass, _ := dpapiUnprotect(disk.PasswordEnc)
	cfg := Config{
		SSID:     strings.TrimSpace(disk.SSID),
		Password: pass,
		Band:     strings.TrimSpace(disk.Band),
		SourceID: normalizeGUIDString(disk.SourceID),
	}
	configStoreCache = cfg
	return cfg
}

func savePersistedConfig(cfg Config) error {
	configStoreMu.Lock()
	defer configStoreMu.Unlock()

	cur := configStoreCache
	if !configStoreLoaded {
		// 先尝试加载已有配置再增量合并。
		if p, err := hotspotConfigPath(); err == nil {
			if data, rErr := os.ReadFile(p); rErr == nil {
				var disk persistedHotspotFile
				if json.Unmarshal(data, &disk) == nil {
					pass, _ := dpapiUnprotect(disk.PasswordEnc)
					cur = Config{
						SSID:     strings.TrimSpace(disk.SSID),
						Password: pass,
						Band:     strings.TrimSpace(disk.Band),
						SourceID: normalizeGUIDString(disk.SourceID),
					}
				}
			}
		}
		configStoreLoaded = true
	}

	if s := strings.TrimSpace(cfg.SSID); s != "" {
		cur.SSID = s
	}
	if cfg.Password != "" {
		cur.Password = cfg.Password
	}
	if cfg.Band != "" {
		cur.Band = cfg.Band
	}
	if cfg.SourceID != "" {
		cur.SourceID = normalizeGUIDString(cfg.SourceID)
	}

	encPass, err := dpapiProtect([]byte(cur.Password))
	if err != nil {
		return err
	}
	disk := persistedHotspotFile{
		SSID:        cur.SSID,
		PasswordEnc: encPass,
		Band:        cur.Band,
		SourceID:    cur.SourceID,
	}
	raw, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}
	p, err := hotspotConfigPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("写入热点配置失败: %w", err)
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("保存热点配置失败: %w", err)
	}

	configStoreCache = cur
	return nil
}

// SaveConfig 持久化保存热点名称、防破解密码、频段与共享来源（DPAPI 加密落盘），
// 同时异步尽力同步至 Windows 系统移动热点配置，不受系统移动热点策略限制。
func SaveConfig(cfg Config) (Status, error) {
	cfg.SSID = strings.TrimSpace(cfg.SSID)
	if err := cfg.Validate(); err != nil {
		return Status{}, err
	}
	if err := savePersistedConfig(cfg); err != nil {
		return Status{}, err
	}
	if cfg.SSID != "" || cfg.Password != "" {
		globalSelfAP.rememberCreds(cfg.SSID, cfg.Password)
	}
	if cfg.SourceID != "" {
		setSelectedSourceID(cfg.SourceID)
	}

	// 尽力同步到 Windows 原生热点配置（后台异步执行，不阻塞保存响应，失败不影响自研引擎）。
	if (cfg.SSID != "" && cfg.Password != "") || cfg.Band != "" {
		go func(c Config) {
			_, _ = withWinRT(func() (Status, error) {
				mgr, _, _, unsupported, err := openTetheringManager(getSelectedSourceID())
				if err != nil || unsupported != "" || mgr == nil {
					return Status{}, nil
				}
				defer mgr.release()
				_ = configureAP(mgr, c)
				return Status{}, nil
			})
		}(cfg)
	}

	return Query()
}
