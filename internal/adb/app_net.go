package adb

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Reverse 建立 adb reverse：设备上的 127.0.0.1:port 转发到电脑的同一端口。
func (c *Client) Reverse(port int) error {
	spec := fmt.Sprintf("tcp:%d", port)
	out, err := c.Run("reverse", spec, spec)
	if err != nil {
		return fmt.Errorf("建立 adb reverse 失败（需要 Android 5.0+ 与 adb 3.0+）: %s", strings.TrimSpace(out))
	}
	return nil
}

// ListReverse 返回当前设备上已建立的端口反转列表。
//
// adb reverse 在设备重连或 adb 服务端重启后会自动失效，
// 因此需要在运行期间持续核对，不能只信建立时的返回值。
func (c *Client) ListReverse() []string {
	out, err := c.Run("reverse", "--list")
	if err != nil {
		return nil
	}
	var list []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		list = append(list, line)
	}
	return list
}

// HasReverse 判断某个端口的端口反转是否仍然存在。
func (c *Client) HasReverse(port int) bool {
	spec := fmt.Sprintf("tcp:%d", port)
	for _, line := range c.ListReverse() {
		// 行的格式是 "<transport> <local> <remote>"，例如 "UsbFfs tcp:31418 tcp:31418"。
		if strings.Contains(line, spec) {
			return true
		}
	}
	return false
}

// RemoveReverse 清理端口反转。
func (c *Client) RemoveReverse(port int) {
	_, _ = c.Run("reverse", "--remove", fmt.Sprintf("tcp:%d", port))
}

func isSafeShellToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		safe := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '-' || c == '_' || c == ':' || c == '/'
		if !safe {
			return false
		}
	}
	return true
}

// SetGlobalProxy 把设备的系统代理指向电脑上的代理端口。
//
// 这是免 root 模式的关键：手机端不需要安装任何东西，
// 只要把系统全局代理指向 adb reverse 过来的端口，遵守系统代理的应用就会走电脑网络。
//
// 三条 settings 命令合并成一次 shell 调用：ADB 通道在部分机型上很脆弱，
// 每条命令都是一次 USB 往返，命令一多就可能把连接压垮。
func (c *Client) SetGlobalProxy(host string, port int) error {
	if !isSafeShellToken(host) || port < 1 || port > 65535 {
		return fmt.Errorf("非法的代理参数: %q:%d", host, port)
	}
	value := fmt.Sprintf("%s:%d", host, port)
	cmd := fmt.Sprintf(
		"settings put global http_proxy %s; "+
			"settings put global global_proxy_host %s; "+
			"settings put global global_proxy_port %d",
		value, host, port)
	out, err := c.Shell(cmd)
	if err != nil {
		return fmt.Errorf("设置系统代理失败: %s", strings.TrimSpace(out))
	}
	return nil
}

// ClearGlobalProxy 清除系统代理设置，恢复手机原本的网络行为。
func (c *Client) ClearGlobalProxy() {
	// 四条命令合并成一次 shell 调用，减少 USB 往返次数。
	_, _ = c.Shell(
		"settings put global http_proxy :0; " +
			"settings delete global http_proxy; " +
			"settings delete global global_proxy_host; " +
			"settings delete global global_proxy_port")
}

// GlobalProxyChecked 读取系统代理，并区分两种「空」：
// 确实没有设置（value="" 且 ok=true），以及读取失败（ok=false）。
//
// 这个区分是必须的。程序启动时的残留清理如果读失败也当成「没设置」，
// 就会跳过清理，手机继续指向一个已经不存在的端口 —— 所有遵守系统代理的
// 应用直接断网，而手机本身的蜂窝/WiFi 完全正常，用户只会说「手机上不了网」。
func (c *Client) GlobalProxyChecked() (string, bool) {
	out, err := c.Shell("settings", "get", "global", "http_proxy")
	v := strings.TrimSpace(out)

	switch {
	case v == "null" || v == ":0":
		return "", true
	case v == "":
		return "", false
	case strings.Contains(v, "error") || strings.Contains(v, "daemon") || strings.Contains(v, "not found"):
		// adb 的报错文本（"error: closed" 等），不是代理值。
		return "", false
	}
	if err != nil {
		return "", false
	}
	return v, true
}

// GlobalProxy 读取当前系统代理设置，格式形如 "127.0.0.1:8080"；未设置时返回空串。
func (c *Client) GlobalProxy() string {
	out, err := c.Shell("settings", "get", "global", "http_proxy")
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(out)
	if v == "null" || v == ":0" {
		return ""
	}
	return v
}

// HasPackage 判断设备上是否安装了某个包。
//
// pm list packages 在部分 ROM 上会往 stderr 打提示，判据只看输出里有没有
// 目标包名，不看退出码。
func (c *Client) HasPackage(pkg string) bool {
	out, _ := c.Shell("pm", "list", "packages", pkg)
	if strings.Contains(out, "package:"+pkg) {
		return true
	}
	// 部分机型或刚开机阶段 pm list packages 可能偶发空输出，用 pm path 兜底确认一次。
	out2, _ := c.Shell("pm", "path", pkg)
	return strings.Contains(out2, "package:")
}

// InstallAPK 将本地 APK 覆盖安装到设备。
//
// 使用较长超时，避免 30MB+ 安装包在 USB 2.0 或低速闪存机型上误判超时。
func (c *Client) InstallAPK(localPath string) error {
	args := []string{"install", "-r", "-t", localPath}
	if c.serial != "" {
		args = append([]string{"-s", c.serial}, args...)
	}
	out, err := runWithTimeout(c.path, args, installTimeout)
	if err != nil {
		return fmt.Errorf("安装手机端 App 失败: %s", strings.TrimSpace(out))
	}
	if strings.Contains(out, "Failure") {
		return fmt.Errorf("安装手机端 App 失败: %s", strings.TrimSpace(out))
	}
	return nil
}

func isHexString(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !ok {
			return false
		}
	}
	return true
}

// ListPackages 列出设备上已安装的第三方应用包名（按字母序去重），供分应用排除勾选。
func (c *Client) ListPackages() ([]string, error) {
	out, err := c.Shell("pm", "list", "packages", "-3")
	if err != nil && strings.TrimSpace(out) == "" {
		return nil, fmt.Errorf("读取设备应用列表失败: %w", err)
	}
	seen := make(map[string]struct{})
	var pkgs []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "package:") {
			continue
		}
		pkg := strings.TrimSpace(strings.TrimPrefix(line, "package:"))
		if pkg == "" || !isSafePackageName(pkg) {
			continue
		}
		if _, dup := seen[pkg]; dup {
			continue
		}
		seen[pkg] = struct{}{}
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)
	return pkgs, nil
}

func isSafePackageName(pkg string) bool {
	if pkg == "" || len(pkg) > 160 {
		return false
	}
	for i := 0; i < len(pkg); i++ {
		c := pkg[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// SanitizeBypassApps 清洗逗号/空白/换行分隔的排除包名列表，返回去重后的逗号拼接串。
func SanitizeBypassApps(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == ' ' || r == '\t'
	})
	seen := make(map[string]struct{}, len(fields))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if !isSafePackageName(f) {
			continue
		}
		if _, dup := seen[f]; dup {
			continue
		}
		seen[f] = struct{}{}
		out = append(out, f)
	}
	return strings.Join(out, ",")
}

// LaunchTetherApp 拉起手机端隧道应用并自动开始连接。
//
// dns 必须是手机能访问到的上游 DNS（例如电脑探测到的 223.5.5.5），
// 不能填 tun 自己的地址：那样所有查询都发给 tun 自身、无人应答，
// 表现为应用全部"没有网络"，而链路看起来是连上的。
// keyHex 为可选的 64 字符十六进制 256-bit 会话密钥，用于启用 RVTS (AES-256-GCM) 加密认证。
func (c *Client) LaunchTetherApp(pkg string, port int, dns string, keyHex string) (string, error) {
	return c.LaunchTetherAppWithOptions(pkg, port, dns, keyHex, false, "")
}

// LaunchTetherAppWithOptions 拉起手机端隧道应用，支持透传可选 IPv6 开关与分应用排除包名列表。
func (c *Client) LaunchTetherAppWithOptions(pkg string, port int, dns string, keyHex string, enableIPv6 bool, bypassApps string) (string, error) {
	if !isSafeShellToken(pkg) || port < 1 || port > 65535 || !isSafeShellToken(dns) {
		return "", fmt.Errorf("非法的启动参数: pkg=%q port=%d dns=%q", pkg, port, dns)
	}
	if keyHex != "" && !isHexString(keyHex) {
		return "", fmt.Errorf("非法的会话密钥格式")
	}
	args := []string{
		"am", "start", "-n", pkg + "/.MainActivity",
		"--ei", "tunnel_port", strconv.Itoa(port),
		"--es", "tunnel_dns", dns,
		"--ez", "autostart", "true",
	}
	if keyHex != "" {
		args = append(args, "--es", "tunnel_key", keyHex)
	}
	if enableIPv6 {
		args = append(args, "--ez", "enable_ipv6", "true")
	}
	if cleaned := SanitizeBypassApps(bypassApps); cleaned != "" {
		args = append(args, "--es", "bypass_apps", cleaned)
	}
	return c.Shell(args...)
}

// APKRunning 判断手机端应用的进程是否存活。
func (c *Client) APKRunning(pkg string) bool {
	out, _ := c.Shell("pidof", pkg)
	return strings.TrimSpace(out) != ""
}

// ForceStopPackage 强制停止应用，连带关闭它建立的 VpnService 与 tun。
func (c *Client) ForceStopPackage(pkg string) {
	_, _ = c.Shell("am", "force-stop", pkg)
}

// ForceStopPackageChecked 强制停止应用，并等到进程真的消失再返回。
//
// 停止共享时必须用这个版本：force-stop 是异步的，命令返回的一瞬间进程
// 往往还在收尾，如果这时整个程序直接退出，手机上的 VpnService 可能继续
// 挂着 —— 用户看到的就是"电脑端关了，手机 VPN 还连着、但完全没网"。
func (c *Client) ForceStopPackageChecked(pkg string) error {
	if out, err := c.Shell("am", "force-stop", pkg); err != nil {
		return fmt.Errorf("force-stop 执行失败: %v %s", err, strings.TrimSpace(out))
	}
	for i := 0; i < 10; i++ {
		if !c.APKRunning(pkg) {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("应用进程仍在运行")
}

// APKTunnelUp 判断手机端 App 是否真的建立了 tun，而不是仅仅开着界面。
//
// 只看进程存活是不够的：用户可能只是把 App 打开了，没点「启动隧道」，
// 这时它一个包都不接管，杀掉它反而像"应用自己闪退"。真正会和代理模式
// 冲突的只有 tun 建立之后。
func (c *Client) APKTunnelUp(pkg string) bool {
	if !c.APKRunning(pkg) {
		return false
	}

	// 首选直接读接口表。注意必须用 `ip -o link`：Android 17 上
	// `ip link show` 会被 SELinux 拒掉（request send failed: Permission denied），
	// 带 -o 不带 show 反而正常返回。
	if out, _ := c.Shell("ip", "-o", "link"); strings.Contains(out, "mtu ") {
		return hasTunInterface(out)
	}

	// 退化路径：接口表读不到时看路由决策的出口是不是 tun。
	out, _ := c.Shell("ip", "route", "get", "1.1.1.1")
	return strings.Contains(out, "dev tun")
}

// hasTunInterface 从 `ip -o link` 的输出里找 tun 接口。
//
// 每行形如 "7: tun0: <POINTOPOINT,MULTICAST,NOARP,UP,LOWER_UP> mtu 1500 ..."。
// 只认 tun + 数字，避免把 tunl0 之类的其它接口算进来。
func hasTunInterface(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		idx := strings.Index(line, ": tun")
		if idx < 0 {
			continue
		}
		rest := line[idx+len(": tun"):]
		if rest != "" && rest[0] >= '0' && rest[0] <= '9' {
			return true
		}
	}
	return false
}

// HasDefaultNetwork 判断手机当前是否有可用的默认网络（移动数据或 WiFi）。
//
// 这一条很关键：Android 应用联网前会先查活动网络，没有就直接判失败、
// 弹出"没有网络"，根本不会把请求交给系统代理。所以手机把移动数据和 WiFi
// 都关掉时，代理模式必然失效——界面上看起来"共享已连接"，应用却全部报离线。
func (c *Client) HasDefaultNetwork() bool {
	// 用 ip route get 而不是 ip route show default：
	// Android 把默认路由放在每个网络自己的路由表里（如 table 1017），
	// 主表里查不到 default，用 show default 会误判成「没有网络」。
	// ip route get 会真实走一遍路由决策，输出形如
	//   1.1.1.1 via 10.121.67.253 dev rmnet_data1 table 1017 src ...
	// 没有可用网络时输出 RTNETLINK answers: Network is unreachable。
	out, _ := c.Shell("ip route get 1.1.1.1")
	if strings.Contains(out, "unreachable") {
		return false
	}
	return strings.Contains(out, "dev ")
}

// HasPhysicalNetwork 判断手机是否有物理网络（移动数据 / WiFi）在提供服务。
//
// 不能用 HasDefaultNetwork 代替：全隧道下 tun 自己也带默认路由，
// ip route get 在飞行模式下照样返回 tun 设备，判断会假阳性。
// 这里读 ConnectivityService 的"活动默认网络"，它只统计物理网络，VPN 不算。
//
// 这条判断在 root 模式下决定成败：Android 10 起 netd 的 ndc resolver 已被
// 移除，root 路径没有任何合法手段给系统下发 DNS，手机的域名解析完全依赖
// 物理网络提供的 DNS 服务器地址。没有物理网络 = 所有域名解析失败。
func (c *Client) HasPhysicalNetwork() bool {
	// 不用 `grep -m1`：部分老旧/精简 ROM 的 toolbox/toybox 不支持 `-m1`，
	// 直接在 Go 侧解析更通用。
	out, err := c.Shell("dumpsys", "connectivity")
	if err != nil {
		// 查不到就别拦：宁可让隧道起来再由使用侧暴露问题，
		// 也不要因为一条 dumpsys 解析失败把功能整体挡住。
		return true
	}
	return parsePhysicalNetwork(out)
}

// parsePhysicalNetwork 从 `dumpsys connectivity` 输出中判断是否存在物理网络。
//
// 兼容策略：
//  1. Android 11+：存在 "Active default network: none" 时明确返回 false；
//     存在 "Active default network: <netId>" 时返回 true。
//  2. Android 8~10 / 定制 ROM：若没有 "Active default network" 字段，
//     则检查 NetworkAgentInfo 中是否有非 VPN 的 CONNECTED 物理网络
//     （WIFI / MOBILE / CELLULAR / ETHERNET）。
//  3. 输出为空或无法识别格式时返回 true（宽容放行，不误杀可用设备）。
func parsePhysicalNetwork(out string) bool {
	if strings.TrimSpace(out) == "" {
		return true
	}

	sawNetworkAgent := false
	hasConnectedPhysical := false

	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "Active default network:") {
			val := strings.TrimSpace(strings.TrimPrefix(line, "Active default network:"))
			return val != "" && !strings.EqualFold(val, "none") && !strings.EqualFold(val, "null")
		}
		if strings.Contains(line, "NetworkAgentInfo") {
			sawNetworkAgent = true
			if strings.Contains(line, "CONNECTED/CONNECTED") || strings.Contains(line, "state: CONNECTED") {
				// 排除纯 VPN 网络（ni{[type: VPN...]} 或 type: VPN）
				upper := strings.ToUpper(line)
				if !strings.Contains(upper, "TYPE: VPN") && !strings.Contains(upper, "NI{VPN") {
					hasConnectedPhysical = true
				}
			}
		}
	}

	if sawNetworkAgent {
		return hasConnectedPhysical
	}
	return true
}

// CanReachHostPort 检查设备的回环地址上某个端口是否可连。
//
// 用于确认 adb reverse 真的建立了 —— 命令返回成功不代表链路可用，
// 设备重连后反转会自动失效，此时必须重建而不是让手机指向死端口。
func (c *Client) CanReachHostPort(port int) bool {
	// 优先 toybox nc，部分旧机型或精简 ROM 只有 nc / busybox nc。
	cmd := fmt.Sprintf(
		"(toybox nc -w 2 127.0.0.1 %d </dev/null 2>/dev/null || "+
			"nc -w 2 127.0.0.1 %d </dev/null 2>/dev/null || "+
			"busybox nc -w 2 127.0.0.1 %d </dev/null 2>/dev/null); echo $?",
		port, port, port)
	out, err := c.Shell(cmd)
	if err != nil {
		return false
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	return last == "0"
}
