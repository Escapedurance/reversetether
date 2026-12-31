package hotspot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const fwLedgerFileName = "fw-rules-ledger.json" //nolint:unused // 仅在 Windows 平台使用

type fwRuleLedger struct {
	Rules []string `json:"rules"`
}

//nolint:unused // 仅在 Windows 平台使用
func defaultFWLedgerPath() string {
	dir, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(dir) == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "rvt", fwLedgerFileName)
}

func loadFWLedger(path string) []string {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var ledger fwRuleLedger
	if err := json.Unmarshal(raw, &ledger); err != nil {
		return nil
	}
	seen := make(map[string]struct{}, len(ledger.Rules))
	out := make([]string, 0, len(ledger.Rules))
	for _, name := range ledger.Rules {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func saveFWLedger(path string, rules map[string]bool) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if len(rules) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	names := make([]string, 0, len(rules))
	for n := range rules {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(fwRuleLedger{Rules: names})
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
