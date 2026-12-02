// Package autostart 负责「开机自动启动」这一项：读写当前用户的启动项注册表。
//
// 只写 HKCU\Software\Microsoft\Windows\CurrentVersion\Run，不碰 HKLM，
// 因此不需要管理员权限，也不会影响这台机器上的其他用户。
package autostart

// AutostartArg 是写入启动项的命令行参数。
//
// main 用它区分「用户手动启动」和「系统开机拉起」两种来源，
// 后者不应该抢焦点、也不应该弹任何对话框。
const AutostartArg = "-autostart"

// valueName 是注册表值名。程序自己在卸载/关闭自启时按这个名字删除。
const valueName = "RvtTether"
