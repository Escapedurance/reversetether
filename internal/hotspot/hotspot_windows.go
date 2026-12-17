package hotspot

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

//go:embed hotspot.ps1
var script string

const (
	runTimeout = 45 * time.Second
	utf8BOM    = "\xef\xbb\xbf"
)

// 脚本落盘执行并带 BOM：PowerShell 5.1 只有靠 BOM 才会按 UTF-8 读取脚本文件。
func writeScript() (string, error) {
	f, err := os.CreateTemp("", "rvt-hotspot-*.ps1")
	if err != nil {
		return "", fmt.Errorf("创建临时脚本失败：%w", err)
	}
	defer f.Close()
	if _, err := f.WriteString(utf8BOM + script); err != nil {
		return "", fmt.Errorf("写入临时脚本失败：%w", err)
	}
	return f.Name(), nil
}

// 密码走环境变量而不是命令行参数：命令行在进程列表里对同机其他用户可见。
func run(action string, cfg Config) (Status, error) {
	path, err := writeScript()
	if err != nil {
		return Status{}, err
	}
	defer os.Remove(path)

	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Env = append(os.Environ(),
		"RVT_HOTSPOT_ACTION="+action,
		"RVT_HOTSPOT_SSID="+cfg.SSID,
		"RVT_HOTSPOT_PASSWORD="+cfg.Password,
	)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return Status{}, fmt.Errorf("调用系统热点接口失败：%w：%s", err, errb.String())
	}
	var st Status
	raw := bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(out.Bytes()), []byte(utf8BOM)))
	if err := json.Unmarshal(raw, &st); err != nil {
		return Status{}, fmt.Errorf("解析热点状态失败：%w：输出 %q，错误 %q", err, out.String(), errb.String())
	}
	st.Error = describe(st.Error)
	return st, nil
}

// 脚本只输出英文错误码，在这里翻译成界面文案。
func describe(code string) string {
	switch {
	case code == "":
		return ""
	case code == "no_profile":
		return "当前没有可共享的联网连接"
	case strings.HasPrefix(code, "capability:"):
		return "系统不允许共享：" + strings.TrimPrefix(code, "capability:")
	case strings.HasPrefix(code, "start_failed:"):
		return "启动失败：" + strings.TrimPrefix(code, "start_failed:")
	case strings.HasPrefix(code, "stop_failed:"):
		return "关闭失败：" + strings.TrimPrefix(code, "stop_failed:")
	}
	return code
}

func Query() (Status, error)           { return run("query", Config{}) }
func Start(cfg Config) (Status, error) { return run("start", cfg) }
func Stop() (Status, error)            { return run("stop", Config{}) }
