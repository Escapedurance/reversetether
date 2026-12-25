//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

const cpUTF8 = 65001

// consoleUTF8 把控制台输入/输出代码页切到 UTF-8，让中文提示在默认 GBK(936)
// 控制台里也能正确显示；返回的函数用于退出时还原，避免污染用户的窗口。
//
// 只在 stderr 确实连着控制台时才操作：重定向到文件或管道时保持原样，
// 那时写出的 UTF-8 字节正是对的。
func consoleUTF8() func() {
	h := windows.Handle(os.Stderr.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return func() {}
	}

	oldOut, err := windows.GetConsoleOutputCP()
	if err != nil {
		return func() {}
	}
	oldIn, _ := windows.GetConsoleCP()

	if oldOut != cpUTF8 {
		_ = windows.SetConsoleOutputCP(cpUTF8)
	}
	if oldIn != 0 && oldIn != cpUTF8 {
		_ = windows.SetConsoleCP(cpUTF8)
	}

	return func() {
		_ = windows.SetConsoleOutputCP(oldOut)
		if oldIn != 0 {
			_ = windows.SetConsoleCP(oldIn)
		}
	}
}
