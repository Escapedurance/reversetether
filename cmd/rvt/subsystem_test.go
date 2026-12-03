//go:build windows

package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// peSubsystem 读 PE 头的 Subsystem 字段：2 = GUI，3 = 控制台。
func peSubsystem(path string) (uint16, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	head := make([]byte, 0x40)
	if _, err := f.ReadAt(head, 0); err != nil {
		return 0, err
	}
	lfOff := int64(binary.LittleEndian.Uint32(head[0x3c:]))

	// PE 签名 4 字节 + COFF 头 20 字节 + 可选头 68 字节处才是 Subsystem。
	buf := make([]byte, 2)
	if _, err := f.ReadAt(buf, lfOff+4+20+68); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint16(buf), nil
}

// TestDesktopBinaryIsGUISubsystem 锁住「双击不弹 cmd 窗口」这条硬要求。
//
// 用户已经为这件事反馈过三次，每次都是同一个原因：手工 `go build` 忘了带
// -H=windowsgui，产物 Subsystem 变成 3，Windows 双击时配一个黑窗口。
// 构建脚本是对的，出错的是临时绕过脚本的那双手，所以这里直接验产物。
//
// 构建产物不存在时跳过（干净的 checkout 上不该因为没编译就判失败）。
func TestDesktopBinaryIsGUISubsystem(t *testing.T) {
	paths := []string{
		filepath.Join("..", "..", "dist", "rvt.exe"),
		filepath.Join("..", "..", "构建设备端", "rvt.exe"),
	}
	checked := 0
	for _, p := range paths {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			continue
		}
		sub, err := peSubsystem(p)
		if err != nil {
			t.Fatalf("读取 %s 的 PE 头失败: %v", p, err)
		}
		checked++
		if sub != 2 {
			t.Errorf("%s 的 Subsystem = %d（2 = GUI，3 = 控制台）：双击会留下一个 cmd 窗口。\n"+
				"请用 ./build.sh desktop（或 build.ps1 desktop）重新构建，不要裸 go build",
				p, sub)
		}
	}
	if checked == 0 {
		t.Skip("还没有构建产物，跳过")
	}
}
