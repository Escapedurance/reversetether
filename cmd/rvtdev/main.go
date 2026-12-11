//go:build linux

package main

import (
	"encoding/hex"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Escapedurance/reversetether/internal/devcore"
	"github.com/Escapedurance/reversetether/internal/protocol"
	"github.com/Escapedurance/reversetether/internal/tun"
)

func main() {
	var (
		relayAddr = flag.String("relay", "127.0.0.1:31416", "电脑端中继地址（通过 adb reverse 转发）")
		tunIPv4   = flag.String("tun-ipv4", "10.66.0.1/24", "tun 设备 IPv4 地址")
		tunIPv6   = flag.String("tun-ipv6", "fd66::1/64", "tun 设备 IPv6 地址，留空表示不配置")
		tunName   = flag.String("tun-name", "rvtutun", "tun 设备名")
		mtu       = flag.Int("mtu", 1500, "tun MTU")
		cleanup   = flag.Bool("cleanup", false, "只清理残留策略路由与 tun 设备后退出")
		watchdog  = flag.Bool("watchdog", true, "中继连续不可达时自动撤销路由并退出，防止手机变流量黑洞")
		keyFile   = flag.String("key-file", "", "包含 64 位十六进制会话密钥的文件路径（读取后立即销毁）")
	)
	flag.Parse()

	if os.Geteuid() != 0 {
		fatalf("需要 root 权限（请用 su 启动）")
	}

	var authKey []byte
	if *keyFile != "" {
		raw, err := os.ReadFile(*keyFile)
		_ = os.Remove(*keyFile)
		if err != nil {
			fatalf("读取隧道密钥文件失败: %v", err)
		}
		decoded, err := hex.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || len(decoded) != protocol.KeySize {
			fatalf("隧道密钥格式无效")
		}
		authKey = decoded
	}

	if *cleanup {
		tun.CleanupAll(*tunName)
		logf("已清理残留策略路由与 %s", *tunName)
		return
	}

	// 启动前先做一次清理，避免上次异常退出残留的网卡/路由干扰本次建链。
	tun.CleanupAll(*tunName)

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
		AuthKey:   authKey,
	})
	if err != nil {
		dev.TeardownRoutes()
		fatalf("启动数据面失败: %v", err)
	}

	var shutdownOnce sync.Once
	shutdown := func(reason string) {
		shutdownOnce.Do(func() {
			logf("%s，正在清理路由并退出...", reason)
			engine.Close()
			dev.TeardownRoutes()
			_ = dev.Close()
			os.Exit(0)
		})
	}

	// 5. 收到终止信号时清理路由并退出。
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		s := <-sig
		shutdown(fmt.Sprintf("收到退出信号 (%v)", s))
	}()

	logf("设备端已就绪，等待流量... (pid %d)", os.Getpid())

	// 定期输出统计，并检测电脑端中继是否仍然存活：
	// 若电脑程序崩溃、被强杀或 USB 拔出，连续 3 次（15 秒）连不上中继就主动撤路由退出，
	// 归还手机原生网络，不再留下流量黑洞。
	const maxRelayMisses = 3
	relayMisses := 0
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if *watchdog {
			if probeRelay(*relayAddr) {
				relayMisses = 0
			} else {
				relayMisses++
				logf("中继 %s 不可达 (%d/%d)", *relayAddr, relayMisses, maxRelayMisses)
				if relayMisses >= maxRelayMisses {
					shutdown("电脑端中继已断开")
				}
			}
		}
		s := engine.Stats()
		logf("流量 上行 %d 字节 下行 %d 字节 TCP %d UDP %d 失败 %d",
			s.BytesUp, s.BytesDown, s.TCPActive, s.UDPActive, s.Failures)
	}
}

func probeRelay(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "[rvtdev] "+format+"\n", args...)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "[rvtdev] 错误: "+format+"\n", args...)
	os.Exit(1)
}
