// Package legacy 是手机端 App 的 Go 核心与旧版 APK 工程。
//
// core/ 经 gomobile bind 编译成 core.aar，最终打进 rvt-tether.apk 的 libgojni.so，
// 是「全隧道（App 模式）」实际运行的数据面——不是仅供阅读的历史代码，
// 改动它会直接影响手机端行为。android/ 是对应的 Gradle 工程。
//
// 它是独立 module，不参与主 module 的构建与测试。
module github.com/Escapedurance/reversetether/legacy

go 1.27.3

require (
	github.com/Escapedurance/reversetether v0.0.0
	golang.org/x/sys v0.50.0
	gvisor.dev/gvisor v0.0.0-20261126195700-26a23e1b54ab
)

replace github.com/Escapedurance/reversetether => ..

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
