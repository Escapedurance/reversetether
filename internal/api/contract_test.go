package api

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// TestFrontendContractSync 校验核心 Go API 结构体的 JSON 字段与 web/src/types.ts 保持一致，
// 防止前后端字段名各自修改导致界面静默失效。
func TestFrontendContractSync(t *testing.T) {
	tsPath := filepath.Join("..", "..", "web", "src", "types.ts")
	raw, err := os.ReadFile(tsPath)
	if err != nil {
		t.Fatalf("读取前端契约文件 %s 失败: %v", tsPath, err)
	}
	interfaces := parseTSInterfaces(string(raw))

	pairs := []struct {
		tsName string
		sample any
	}{
		{"ModeInfo", ModeInfo{}},
		{"DeviceInfo", DeviceInfo{}},
		{"Stats", Stats{}},
		{"Config", Config{}},
		{"RelayStatus", RelayStatus{}},
		{"DiagnoseItem", DiagnoseItem{}},
		{"DiagnoseReport", DiagnoseReport{}},
		{"RulesStatus", RulesStatus{}},
		{"LinkStatus", LinkStatus{}},
		{"AttachmentInfo", AttachmentInfo{}},
		{"AttachmentsState", AttachmentsState{}},
		{"State", State{}},
		{"LogEntry", LogEntry{}},
		{"StartRequest", StartRequest{}},
		{"StopRequest", StopRequest{}},
		{"ConfigRequest", ConfigRequest{}},
		{"AutoStartRequest", AutoStartRequest{}},
		{"UpdateAttachmentRequest", UpdateAttachmentRequest{}},
		{"ApiResponse", Response{}},
	}

	for _, p := range pairs {
		tsFields, ok := interfaces[p.tsName]
		if !ok {
			t.Errorf("web/src/types.ts 缺少 interface %s", p.tsName)
			continue
		}
		goFields := jsonFieldNames(reflect.TypeOf(p.sample))
		for f := range goFields {
			if !tsFields[f] {
				t.Errorf("%s: Go 含字段 %q，但 web/src/types.ts 未声明", p.tsName, f)
			}
		}
		for f := range tsFields {
			if !goFields[f] {
				t.Errorf("%s: web/src/types.ts 含字段 %q，但 Go 结构体未声明", p.tsName, f)
			}
		}
	}
}

func jsonFieldNames(rt reflect.Type) map[string]bool {
	out := make(map[string]bool)
	for i := 0; i < rt.NumField(); i++ {
		tag := rt.Field(i).Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		if name != "" {
			out[name] = true
		}
	}
	return out
}

var (
	reTSInterface = regexp.MustCompile(`(?m)^export\s+interface\s+(\w+)\s*\{`)
	reTSField     = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\??\s*:`)
)

func parseTSInterfaces(src string) map[string]map[string]bool {
	res := make(map[string]map[string]bool)
	locs := reTSInterface.FindAllStringSubmatchIndex(src, -1)
	for _, loc := range locs {
		name := src[loc[2]:loc[3]]
		bodyStart := loc[1]
		bodyEnd := strings.IndexByte(src[bodyStart:], '}')
		if bodyEnd < 0 {
			continue
		}
		body := src[bodyStart : bodyStart+bodyEnd]
		fields := make(map[string]bool)
		for _, line := range strings.Split(body, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "/*") || strings.HasPrefix(trimmed, "*") {
				continue
			}
			if m := reTSField.FindStringSubmatch(line); len(m) == 2 {
				fields[m[1]] = true
			}
		}
		res[name] = fields
	}
	return res
}
