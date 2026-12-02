//go:build !windows

package autostart

import "errors"

// ErrUnsupported 表示当前平台没有实现开机自启。
//
// 这个程序的主战场是 Windows；其他平台走浏览器界面，自启交给系统服务管理更合适。
var ErrUnsupported = errors.New("当前平台不支持开机自启")

func Enable() error  { return ErrUnsupported }
func Disable() error { return ErrUnsupported }

func Enabled() (bool, string) { return false, "" }
func PointsToSelf() bool      { return false }
