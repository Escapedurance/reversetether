//go:build !windows

package main

// consoleUTF8 在类 Unix 系统上是空操作：终端本来就是 UTF-8。
func consoleUTF8() func() { return func() {} }
