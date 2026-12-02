// Package legacy 保存了旧版基于 APK 的实现，仅作历史参考。
//
// 它是独立 module，不参与主 module 的构建与测试。
// 需要查看旧实现时进入本目录阅读 README.md。
module github.com/Escapedurance/reversetether/legacy

go 1.27.3

require (
	golang.org/x/sys v0.50.0
	gvisor.dev/gvisor v0.0.0-20261126195700-26a23e1b54ab
)

require (
	github.com/google/btree v1.1.2 // indirect
	golang.org/x/exp v0.0.0-20250711185948-6ae5c78190dc // indirect
	golang.org/x/mobile v0.0.0-20261117202452-47699113848a // indirect
	golang.org/x/mod v0.43.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/time v0.15.0 // indirect
	golang.org/x/tools v0.53.0 // indirect
)

tool golang.org/x/mobile/cmd/gobind
