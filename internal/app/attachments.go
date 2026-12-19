package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Escapedurance/reversetether/internal/adb"
	"github.com/Escapedurance/reversetether/internal/api"
)

const attachmentIDAPK = "apk"

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func shellSHA256(client device, cmd []string, remotePath string) (string, bool, error) {
	out, err := client.Shell(cmd...)
	if sum, ok := parseSHA256Output(out); ok {
		return sum, false, nil
	}
	lower := strings.ToLower(out)
	if strings.Contains(lower, "no such file") || (strings.Contains(lower, "not found") && strings.Contains(lower, remotePath)) {
		return "", false, nil
	}
	cmdMissing := strings.Contains(lower, "not found") || strings.Contains(lower, "inaccessible")
	if err != nil {
		return "", cmdMissing, fmt.Errorf("%v: %s", err, strings.TrimSpace(out))
	}
	if strings.TrimSpace(out) == "" {
		return "", cmdMissing, nil
	}
	return "", cmdMissing, fmt.Errorf("无法解析远端校验输出: %s", strings.TrimSpace(out))
}

func remoteFileSHA256(client device, remotePath string) (string, error) {
	sum, cmdMissing, err := shellSHA256(client, []string{"sha256sum", remotePath}, remotePath)
	if !cmdMissing {
		return sum, err
	}
	// 部分精简 ROM 没有独立 sha256sum 软链，回退调用 toybox。
	sum2, _, err2 := shellSHA256(client, []string{"toybox", "sha256sum", remotePath}, remotePath)
	return sum2, err2
}

func parseSHA256Output(out string) (string, bool) {
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return "", false
	}
	sum := strings.ToLower(fields[0])
	if len(sum) != 64 {
		return "", false
	}
	for i := 0; i < len(sum); i++ {
		c := sum[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
		if !isHex {
			return "", false
		}
	}
	return sum, true
}

func shortHash(sum string) string {
	if len(sum) <= 12 {
		return sum
	}
	return sum[:12]
}

func remoteAPKPath(client device, pkg string) (string, error) {
	out, err := client.Shell("pm", "path", pkg)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "package:") {
			p := strings.TrimSpace(strings.TrimPrefix(line, "package:"))
			if p != "" {
				return p, nil
			}
		}
	}
	if err != nil {
		return "", err
	}
	return "", nil
}

func remoteAPKVersion(client device, pkg string) string {
	out, err := client.Shell("dumpsys", "package", pkg)
	if err != nil && strings.TrimSpace(out) == "" {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "versionName=") {
			return strings.TrimSpace(strings.TrimPrefix(line, "versionName="))
		}
	}
	return ""
}

func (m *Manager) CheckAttachments(serial string) api.AttachmentsState {
	dev, ok := m.resolveReadyDevice(serial)
	if !ok {
		return emptyAttachmentsState()
	}

	client, err := m.device(dev.Serial)
	if err != nil {
		st := api.AttachmentsState{
			Serial:    dev.Serial,
			CheckedAt: time.Now(),
			AllLatest: false,
			Items: []api.AttachmentInfo{
				{
					ID:      attachmentIDAPK,
					Name:    "手机端 App",
					Status:  api.AttachmentUnknown,
					Message: fmt.Sprintf("无法连接设备: %v", err),
				},
			},
		}
		m.storeAttachments(dev.Serial, st)
		return st
	}

	apkInfo := checkAPKAttachment(client)
	st := api.AttachmentsState{
		Serial:    dev.Serial,
		CheckedAt: time.Now(),
		AllLatest: apkInfo.UpToDate,
		Items:     []api.AttachmentInfo{apkInfo},
	}

	m.mu.Lock()
	if apkInfo.Status == api.AttachmentLatest || apkInfo.Status == api.AttachmentOutdated || (apkInfo.Status == api.AttachmentUnknown && apkInfo.RemoteVersion != "") {
		m.apkChecked[dev.Serial] = true
		m.apkInstalled[dev.Serial] = true
	} else if apkInfo.Status == api.AttachmentNotInstalled {
		m.apkChecked[dev.Serial] = true
		m.apkInstalled[dev.Serial] = false
	}
	m.mu.Unlock()

	m.storeAttachments(dev.Serial, st)
	return st
}

func (m *Manager) ensureAttachmentsChecked(dev adb.Device) {
	if !dev.Ready() {
		return
	}
	m.mu.Lock()
	_, exists := m.attachments[dev.Serial]
	m.mu.Unlock()
	if exists {
		return
	}
	m.CheckAttachments(dev.Serial)
}

func (m *Manager) storeAttachments(serial string, st api.AttachmentsState) {
	m.mu.Lock()
	if m.attachments == nil {
		m.attachments = map[string]api.AttachmentsState{}
	}
	m.attachments[serial] = st
	m.mu.Unlock()
}

func (m *Manager) cachedAttachments(serial string) api.AttachmentsState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if serial != "" {
		if st, ok := m.attachments[serial]; ok {
			return st
		}
	}
	return emptyAttachmentsState()
}

func emptyAttachmentsState() api.AttachmentsState {
	return api.AttachmentsState{
		AllLatest: false,
		Items: []api.AttachmentInfo{
			{
				ID:      attachmentIDAPK,
				Name:    "手机端 App",
				Status:  api.AttachmentNoDevice,
				Message: "等待已就绪的 Android 设备",
			},
		},
	}
}

func (m *Manager) resolveReadyDevice(serial string) (adb.Device, bool) {
	m.mu.Lock()
	devices := make([]adb.Device, len(m.devices))
	copy(devices, m.devices)
	selected := m.selected
	m.mu.Unlock()

	target := strings.TrimSpace(serial)
	if target == "" {
		target = selected
	}
	if target != "" {
		for _, d := range devices {
			if d.Serial == target && d.Ready() {
				return d, true
			}
		}
	}
	for _, d := range devices {
		if d.Ready() {
			return d, true
		}
	}
	return adb.Device{}, false
}

func checkAPKAttachment(client device) api.AttachmentInfo {
	info := api.AttachmentInfo{
		ID:   attachmentIDAPK,
		Name: "手机端 App",
	}

	localPath, hasLocal := findAPKFunc()
	var localSum string
	if hasLocal {
		info.LocalFile = filepath.Base(localPath)
		sum, err := fileSHA256(localPath)
		if err != nil {
			info.Status = api.AttachmentUnknown
			info.Message = fmt.Sprintf("读取本地 %s 失败: %v", info.LocalFile, err)
			return info
		}
		localSum = sum
		info.LocalHash = shortHash(sum)
	}

	remotePath, pathErr := remoteAPKPath(client, apkPackage)
	installed := remotePath != ""
	if !installed && pathErr == nil {
		// 特殊机型 pm path 偶发空输出，再用 HasPackage 兜底确认。
		installed = client.HasPackage(apkPackage)
	}
	if !installed {
		if !hasLocal {
			info.Status = api.AttachmentLocalMissing
			info.Message = fmt.Sprintf("设备未安装，且本地缺少 %s", apkFileName)
			return info
		}
		info.Status = api.AttachmentNotInstalled
		info.CanUpdate = true
		info.Message = fmt.Sprintf("设备未安装，可一键安装本地 %s", info.LocalFile)
		return info
	}

	info.RemoteVersion = remoteAPKVersion(client, apkPackage)

	if !hasLocal {
		info.Status = api.AttachmentLocalMissing
		info.Message = fmt.Sprintf("设备已安装，但本地未找到 %s，无法比对是否为最新", apkFileName)
		return info
	}

	if remotePath == "" {
		info.Status = api.AttachmentUnknown
		info.CanUpdate = true
		info.Message = "设备已安装，但无法读取安装路径以校验版本"
		return info
	}

	remoteSum, err := remoteFileSHA256(client, remotePath)
	if err != nil || remoteSum == "" {
		info.Status = api.AttachmentUnknown
		info.CanUpdate = true
		info.Message = "设备已安装，但无法读取设备端 APK 校验值，可点击更新覆盖安装"
		return info
	}
	info.RemoteHash = shortHash(remoteSum)

	if strings.EqualFold(localSum, remoteSum) {
		info.Status = api.AttachmentLatest
		info.UpToDate = true
		info.Message = "已是最新版本（与本地安装包一致）"
		return info
	}

	info.Status = api.AttachmentOutdated
	info.CanUpdate = true
	info.Message = fmt.Sprintf("检测到新版本（设备 %s ≠ 本地 %s）", info.RemoteHash, info.LocalHash)
	return info
}

func (m *Manager) UpdateAttachments(req api.UpdateAttachmentRequest) error {
	if m.Running() {
		return errors.New("共享正在运行，请先断开共享后再更新手机端 App")
	}

	dev, ok := m.resolveReadyDevice(req.Serial)
	if !ok {
		return adb.ErrNoDevice
	}

	target := strings.ToLower(strings.TrimSpace(req.Target))
	if target != "all" && target != attachmentIDAPK {
		return fmt.Errorf("未知附件目标 %q（仅支持 apk 或 all）", req.Target)
	}

	client, err := m.device(dev.Serial)
	if err != nil {
		return err
	}

	if err := m.installLocalAPK(client, dev.Serial); err != nil {
		return err
	}

	m.CheckAttachments(dev.Serial)
	return nil
}

func (m *Manager) installLocalAPK(client device, serial string) error {
	apkPath, ok := findAPKFunc()
	if !ok {
		return fmt.Errorf("本地未找到 %s", apkFileName)
	}
	m.hub.Info("正在将本地 %s 安装/更新到设备 %s ...", filepath.Base(apkPath), serial)
	if err := client.InstallAPK(apkPath); err != nil {
		return err
	}
	m.mu.Lock()
	m.apkChecked[serial] = true
	m.apkInstalled[serial] = true
	m.mu.Unlock()
	m.hub.Info("手机端 App 已更新至最新版本")
	return nil
}

func (m *Manager) ensureAPKUpToDate(client device) {
	apkPath, ok := findAPKFunc()
	if !ok {
		return
	}
	localSum, err := fileSHA256(apkPath)
	if err != nil {
		return
	}
	remotePath, err := remoteAPKPath(client, apkPackage)
	if err != nil || remotePath == "" {
		return
	}
	remoteSum, err := remoteFileSHA256(client, remotePath)
	if err != nil || remoteSum == "" {
		return
	}
	if strings.EqualFold(localSum, remoteSum) {
		return
	}

	m.hub.Info("检测到手机端 App 有新版本（设备 %s ≠ 本地 %s），正在自动更新 %s ...",
		shortHash(remoteSum), shortHash(localSum), filepath.Base(apkPath))
	if err := client.InstallAPK(apkPath); err != nil {
		m.hub.Warn("自动更新手机端 App 失败（%v），将继续使用设备当前版本", err)
		return
	}
	m.hub.Info("手机端 App 自动更新完成")
	m.CheckAttachments(client.Serial())
}
