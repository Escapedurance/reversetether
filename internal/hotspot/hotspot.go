// Package hotspot 通过系统自带的移动热点，把电脑当前联网的连接共享给其他设备。
package hotspot

import (
	"errors"
	"fmt"
	"unicode/utf8"
)

type Status struct {
	Supported  bool   `json:"supported"`
	Running    bool   `json:"running"`
	SSID       string `json:"ssid"`
	Clients    int    `json:"clients"`
	MaxClients int    `json:"maxClients"`
	Error      string `json:"error"`
}

// Config 的两个字段同时为空时，沿用系统里已保存的热点名称与密码，本程序不保存密码。
type Config struct {
	SSID     string
	Password string
}

var ErrUnsupported = errors.New("当前平台不支持分享 WiFi")

func (c Config) Validate() error {
	if c.SSID == "" && c.Password == "" {
		return nil
	}
	if n := len(c.SSID); n < 1 || n > 32 {
		return fmt.Errorf("网络名称需为 1 至 32 字节，当前 %d 字节", n)
	}
	if n := utf8.RuneCountInString(c.Password); n < 8 || n > 63 {
		return fmt.Errorf("密码需为 8 至 63 个字符，当前 %d 个", n)
	}
	return nil
}
