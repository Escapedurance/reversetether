//go:build linux

package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Escapedurance/reversetether/internal/devcore"
	"github.com/Escapedurance/reversetether/internal/tun"
)

func main() {
	var (
		relayAddr = flag.String("relay", "127.0.0.1:31416", "电脑端中继地址（通过 adb reverse 转发）")
		tunIPv4   = flag.String("tun-ipv4", "10.66.0.1/24", "tun 设备 IPv4 地址")
		tunIPv6   = flag.String("tun-ipv6", "fd66::1/64", "tun 设备 IPv6 地址，留空表示不配置")
		tunName   = flag.String("tun-name", "rvtutun", "tun 设备名")
		mtu       = flag.Int("mtu", 1500, "tun MTU")
	)
	flag.Parse()

	if os.Geteuid() != 0 {
		fatalf("需要 root 权限（请用 su 启动）")
	}

	// 1. 建立 tun 设备。
	dev, err := tun.Create(*tunName)
	if err != nil {
		fatalf("创建 tun 设备失败: %v", err)
	}
	defer dev.Close()

	// 2. 配置地址并拉起网卡。
	if err := dev.Configure(*tunIPv4, *tunIPv6); err != nil {
		fatalf("配置 tun 设备失败: %v", err)
	}
	logf("tun 设备 %s 已就绪，地址 %s", dev.Name, *tunIPv4)

	// 3. 建立策略路由，让所有流量走 tun。
	if err := dev.SetupRoutes(); err != nil {
		fatalf("配置路由失败: %v", err)
	}
	logf("路由已切换到 tun，流量将经由电脑中继转发")

	// 4. 启动数据面。
	engine, err := devcore.New(devcore.Config{
		TunFD:     dev.FD,
		MTU:       *mtu,
		RelayAddr: *relayAddr,
		TunIPv4:   *tunIPv4,
		TunIPv6:   *tunIPv6,
	})
	if err != nil {
		dev.TeardownRoutes()
		fatalf("启动数据面失败: %v", err)
	}

	// 5. 收到终止信号时清理路由并退出。
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		logf("收到退出信号，正在清理...")
		engine.Close()
		dev.TeardownRoutes()
		os.Exit(0)
	}()

	logf("设备端已就绪，等待流量... (pid %d)", os.Getpid())

	// 定期输出统计，便于电脑端读取。
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		s := engine.Stats()
		logf("流量 上行 %d 字节 下行 %d 字节 TCP %d UDP %d 失败 %d",
			s.BytesUp, s.BytesDown, s.TCPActive, s.UDPActive, s.Failures)
	}
}

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "[rvtdev] "+format+"\n", args...)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "[rvtdev] 错误: "+format+"\n", args...)
	os.Exit(1)
}
