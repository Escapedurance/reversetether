# 反向网络共享（Reverse Tethering）

[![CI](https://github.com/Escapedurance/reversetether/actions/workflows/ci.yml/badge.svg)](https://github.com/Escapedurance/reversetether/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/go-1.27%2B-blue)](https://go.dev)
[![License](https://img.shields.io/badge/license-MIT-green)](LICENSE)

让 Android 手机通过 USB 借用电脑的网络上网，并内置 Windows 分享 Wi-Fi / 虚拟路由套件。

| 核心能力 | 要求 | 覆盖范围 | 说明 |
| --- | --- | --- | --- |
| **USB 反向共享（App 模式）** | 手机装 `rvt-tether.apk`，无需 root | 全部应用，含 UDP / QUIC | 手机端 `VpnService` 建 tun，飞行模式可用；每次会话生成一次性 256-bit 密钥支持 `RVTS` (AES-256-GCM) 加密协商 |
| **分享 Wi-Fi（虚拟路由 v2）** | Windows 10/11（进阶功能按需提权） | 周边手机/主机/设备 | WinRT SoftAP / 自研虚拟路由、2.4/5/6GHz 频段、单设备禁网、局域网代理桥接、DoT/去广告 DNS、主机高危端口防护与有线网口共享 |
| **无物理网适配（`xposed-fakenet`）** | 可选 LSPosed / Xposed 模块（同级目录 `../xposed-fakenet`） | 强校验物理网的 App/游戏 | 仅在反向共享隧道活跃且无物理网时向目标 App 伪装 Wi-Fi 状态，拔线或正常联网时透明 |

界面是电脑上的桌面应用：Windows 下用 WebView2 嵌入独立窗口，其他平台回退到系统浏览器。

---

## 快速开始

### 方式一：下载预编译 Release（推荐）

前往 GitHub Releases 页面下载对应平台的便携压缩包（内置 `rvt` 与 `rvt-tether.apk`，解压即用，无需安装 Go/Node）：

- Windows：`reversetether-windows-amd64.zip`（解压后直接双击 `rvt.exe`）
- macOS：`reversetether-darwin-arm64.tar.gz`（Apple Silicon）/ `reversetether-darwin-amd64.tar.gz`
- Linux：`reversetether-linux-amd64.tar.gz`
- 校验：`SHA256SUMS.txt` 校验文件哈希，或用 `gh attestation verify <文件> --repo Escapedurance/reversetether` 验证 GitHub Actions 构建溯源证明。

### 方式二：从源码构建

仓库源码分支**不含预编译的 exe**（二进制产物不入库），从源码运行需先构建一次：

```bash
git clone https://github.com/Escapedurance/reversetether.git
cd reversetether
./build.sh desktop          # Windows 用 .\build.ps1 desktop
```

构建完成后：

**Windows 下双击 `dist/rvt.exe`** 即可。以 GUI 子系统编译，不会弹出黑色控制台窗口，
直接打开应用界面。

不想看到窗口（比如挂在后台跑）就加 `-hidden`，进程只留一个托盘图标，
点图标随时把界面叫回来。

也可以双击 `start.vbs`（同样无窗口，缺 exe 时会自动先编译）。

> 仓库已内嵌前端构建产物，`build.sh desktop` 只编译 Go 部分，**不需要装 Node**。

### 关于窗口：三种启动方式都会出现什么

| 启动方式 | 控制台窗口 | 界面窗口 |
|---|---|---|
| 双击 `dist/rvt.exe` | 不出现（GUI 子系统） | 直接打开；加 `-hidden` 则只留托盘 |
| 双击 `start.vbs` | 不出现（wscript 无窗口启动） | 同上 |
| 双击 `start.cmd` | **会闪一下**，随后立刻退出 | 同上 |

`.cmd` 文件被双击时，cmd.exe 必然先开一个控制台，脚本内部无法阻止。
因此 `start.cmd` 只做一件事：把启动立刻转交给 `start.vbs` 然后退出，
控制台只闪一瞬、不会停留。想要彻底零闪现，请用前两种方式。

程序内部调用 `adb.exe` 时统一带 `CREATE_NO_WINDOW` + `HideWindow`，
所以周期性的设备刷新不会弹出任何黑窗口——这是早期版本"黑窗反复闪"的根因。


### App 模式（免 Root，默认）

1. 手机用数据线连电脑，开启「开发者选项 → USB 调试」，在手机上点「允许 USB 调试」
2. 启动应用后点击「开启共享」
3. 若手机尚未安装 `rvt-tether.apk`，程序会自动推送安装；首次启动在手机上点一次「允许 VPN 授权」即可
4. 电脑端每次启动会生成一次性 256-bit 随机密钥并透传给手机端启用 `RVTS` (AES-256-GCM) 双向加密认证；兼容旧版未升级 APK，设置环境变量 `RVT_REQUIRE_AUTH=1` 可强制拒绝明文连接

手机端通过 `VpnService` 建立虚拟网卡，所有应用及 UDP / QUIC 流量均经 `adb reverse` 走电脑中继出网，支持智能分流 / 全局代理 / 纯直连三种路由策略，**飞行模式或无 SIM 卡时同样可用**（若部分应用/游戏在飞行模式下自行拒绝发包，可配合同级目录的 `xposed-fakenet` 模块）。

### 本地安全防护

- **管理 API 令牌鉴权**：桌面端每次启动自动生成 256-bit 随机令牌，除极简单实例探活 `/api/health` 外，所有 `/api/*` 请求均校验 `X-RVT-Token` / `Authorization: Bearer` / `HttpOnly; SameSite=Strict` Cookie，并拦截非本机 Host（防 DNS 重绑定）与跨站请求（防 CSRF）。
- **隧道加密认证（`RVTS`）**：支持基于每次会话随机 256-bit 密钥的 AES-256-GCM 分帧认证加密；默认向后兼容旧版 APK，设置 `RVT_REQUIRE_AUTH=1` 后强制拒绝未认证连接。
- **热点零信任防护**：虚拟路由 v2 默认开启主机高危端口防护（SMB/RDP/WinRM）、可选访客隔离、上游 DoT 加密与防 DNS 重绑定拦截。
- **代码混淆**：支持 Go `garble -literals -tiny -seed=random`、前端 Vite 生产压缩去 `console`/`debugger`/`sourcemap`、以及 `xposed-fakenet` R8 混淆。

---

## 架构

```
┌──────────── Android 设备 ────────────┐      ┌──────────── 电脑 ────────────────────┐
│                                      │      │                                      │
│  rvt-tether.apk (VpnService)         │      │  rvt.exe                             │
│    ├─ tun (10.66.0.1/24, MTU 9000)   │      │    ├─ 隧道中继 (RVTS / RVTM / RVTP)  │
│    ├─ pkg/tuncore (gVisor netstack)  │◄────►│    ├─ 热点虚拟路由 v2 (hotspot)      │
│    └─ 可选 xposed-fakenet 伪装 Wi-Fi  ├─adb─►│    └─ WebAPI (Token + Cookie 鉴权)   │
└──────────────────────────────────────┘reverse│  WebView2 窗口 → React 界面 (SSE)    │
                                              └──────────────────────────────────────┘
```

### 共享数据面与隧道协议（`pkg/tuncore` + `internal/protocol`）

基于 gVisor netstack 的用户态协议栈（`pkg/tuncore`），支持多路复用（`RVTM`）与加密认证（`RVTS`）：

- **加密协议（`RVTS` v2）**：使用每次会话随机生成的 256-bit 密钥 + 双方随机 Nonce 派生独立上下行密钥，握手头与后续全量数据流均经 AES-256-GCM 分帧认证加密。
- **多路复用（`RVTM`）**：在单条底层 TCP 连接上复用多条逻辑流，降低 `adb reverse` 建拆连接开销。
- **兼容协议（`RVTP` v1）**：4 字节魔数 `"RVTP"` + 版本 + 协议号 + 地址族 + 目标地址/端口。

---

## 目录结构

```
reversetether/
├── cmd/
│   └── rvt/                电脑端桌面应用入口（守护进程、托盘、WebView2、热更新）
├── internal/
│   ├── adb/                adb 封装：设备枚举、端口反转、APK 管理、进程状态检测
│   ├── api/                前后端数据契约（State/Config/Stats/LogEntry）及契约同步单测
│   ├── app/                编排层：会话生命周期、上游代理探测、链路诊断、附件校验
│   ├── assets/             内嵌前端构建产物
│   ├── autostart/          Windows 开机自启（注册表读写与安全软件回滚复核）
│   ├── hotspot/            Windows 分享 Wi-Fi / 虚拟路由 v2（WinRT/SoftAP/NAT/DHCP/DoT/防火墙/ICS）
│   ├── logs/               日志总线（历史 + 实时广播）
│   ├── loopback/           本机回环/端口辅助检测
│   ├── netdns/             上游 DNS 探测（Windows 走 GetAdaptersAddresses）
│   ├── protocol/           隧道握手、AES-256-GCM 加密（RVTS）与多路复用（RVTM）
│   ├── relay/              电脑端隧道中继（TCP/UDP/ICMP、智能分流、DoT 连接池、动态代理探活）
│   ├── ui/                 桌面窗口（Windows WebView2 / 托盘 / 单实例互斥体）
│   └── webapi/             界面后端：REST + SSE + Token/CSRF/防重绑定防护
├── pkg/
│   └── tuncore/            共享用户态协议栈（gVisor netstack + 隧道转发）
├── web/                    前端源码（Vite + React 19 + TypeScript）
├── mobile/                 手机端 App 的 Go 核心（gomobile 编译成 core.aar）+ Android APK 工程，
│                           独立 module，承载 App 模式的数据面与 VpnService 客户端
├── .github/workflows/      CI：gofmt / vet / golangci-lint / build / test + 前端类型检查
├── build.sh / build.ps1    构建脚本
└── start.vbs / start.cmd / start.sh   启动器（start.vbs 无窗口，Windows 推荐）
```

---

## 构建

### 依赖

- **Go 1.27.3+**
- **Node.js 20+**（仅重新构建前端时需要；仓库已内嵌构建产物，无 Node 也能直接构建）
- **Android NDK**（仅编译 arm / amd64 设备端程序时需要；arm64 可纯 Go 编译）
- **[go-winres](https://github.com/tc-hib/go-winres)**（仅 Windows 桌面端需要，用来生成
  版本信息与图标的 `.syso`；没装就沿用已有 `.syso`，不影响编译）
- **Python + Pillow**（仅需要重新生成图标时）

### 命令

```bash
./build.sh ui        # 构建前端并同步到 internal/assets/dist
./build.sh desktop   # 编译电脑端桌面应用 → dist/rvt(.exe)
./build.sh device    # 编译设备端程序 → dist/rvtdev-{arm64,arm,amd64}
./build.sh all       # 全部
```

Windows 用 `.\build.ps1 ui|desktop|device|all`。`desktop` 目标会先调用 go-winres
重新生成 `cmd/rvt/rsrc_windows_*.syso`（版本信息 + 图标 + manifest），再编译 exe。

构建过程的完整输出会写入 `build.log`（项目根目录），失败时看这个文件。

### 构建失败：没有生成 dist/rvt.exe

按顺序排查这四条，都是实际踩过的坑：

**1. `go` 不在 PATH**

Windows 上用 zip 包或用户级 sdk 目录安装的 Go 不在 PATH 里，脚本报
`Command not found: go`。`build.ps1` / `build.sh` 会自动探测这几个位置：

```
%USERPROFILE%\bin\gosdk\go\bin
%USERPROFILE%\sdk\go\bin
%USERPROFILE%\go\bin
%LOCALAPPDATA%\Programs\Go\bin
C:\Program Files\Go\bin
C:\Go\bin
```

都不在的话，把 `go.exe` 所在目录加进 PATH，或手动改成你的实际路径。

**2. `rvt.exe` 正在运行，文件被占用**

Windows 不允许覆盖正在运行的可执行文件。先退出应用（任务管理器结束 `rvt.exe`），
否则 `go build` 报 `Access is denied` 或留下 `rvt.exe~` 备份文件。

**3. `build.ps1` 被改成了含中文的非 ASCII 文件**

PowerShell 5.1 把无 BOM 的 `.ps1` 按 ANSI（GBK）解码，中文字节会破坏引号配对，
脚本在解析阶段就整体失败，报 `字符串缺少终止符`，**一行都不会执行**。
该文件必须保持纯 ASCII，注释也用英文。

**4. 只有 `start.vbs` 弹了「构建失败」但看不到原因**

`build.log` 里有完整输出。VBS 启动器的弹窗只是结论，细节都在日志里。


产物：

| 文件 | 大小 | 说明 |
| --- | --- | --- |
| `dist/rvt.exe` | ~8.4 MB | 桌面应用，前端已内嵌 |
| `dist/rvtdev-arm64` | ~6.4 MB | 设备端程序，主流手机架构 |
| `dist/rvtdev-arm` | ~5.7 MB | armeabi-v7a 设备 |
| `dist/rvtdev-amd64` | ~6.6 MB | 模拟器 / x86_64 设备 |

---

## 使用

```bash
./dist/rvt                          # 启动并打开界面窗口
./dist/rvt -hidden                  # 启动但只留托盘图标，不显示窗口
./dist/rvt -addr 127.0.0.1:8787     # 换界面端口
./dist/rvt -no-window               # 只起后端（没有托盘也没有窗口），用浏览器打开界面
```

界面提供：设备状态与 root 检测、模式选择与可用性说明、启停、实时流量与速率曲线、
运行日志、端口/DNS/等待时长设置。

### Windows 上的窗口与日志

Windows 版用 `-H=windowsgui` 编译，**双击运行不会出现控制台窗口**。

代价是标准输出无处可去，因此程序会把输出重定向到**可执行文件同目录的 `rvt.log`**，
排查问题时看这个文件即可。启动失败这类致命错误会弹系统消息框，不会静默退出。

内部错误（panic）会被顶层捕获，现场追加到同目录的 **`rvt-crash.log`**。单独一个文件是因为
`rvt.log` 每次启动都会重写，而守护进程会在崩溃后立刻拉起新进程，正好把现场覆盖掉。

### 多开、端口冲突与 WebView2 数据目录

三个容易撞上的情况，都已处理：

**重复启动**：程序用**命名互斥体**做单实例保护（`Local\RvtReverseTethering`），
进程一起来就加锁。第二次双击时，它把已有窗口还原到前台然后自己退出。

这里不能只靠「探测 8787 端口有没有被占」——第一个实例还在启动（WebView2 初始化要一两秒）
时端口尚未监听，探测会漏判，第二个实例于是换 8788 端口照常启动，形成两个窗口、两条隧道；
用户关掉其中一个，另一个还在跑，手机自然断不掉。旧版本正是栽在这里。

`127.0.0.1:8787` 的 `/api/state` 探测仍然保留，用来兜住「正在运行的是没带互斥体的旧版 exe」。

**端口被其他程序占用**：自动依次尝试相邻 20 个端口（8788、8789…），
实际用的端口会写进 `rvt.log`。不会因为一个端口冲突就启动失败。

**WebView2 数据目录**：默认实现在 `%APPDATA%\rvt.exe`（直接用 exe 文件名，还带扩展名）。
一旦 WebView2 子进程被强杀后锁住该目录，下次启动会卡在环境初始化：
进程在跑、端口被占、但窗口永远不出现。现在显式改用
`%LOCALAPPDATA%\rvt\webview2`，路径干净且专属本程序。

> 如果遇到「程序在跑但看不到窗口」，先看任务管理器里有没有残留的 `rvt.exe`，
> 结束掉再启动。残留的 `msedgewebview2.exe` 可以一并结束。

### 关闭窗口 = 缩到托盘

点标题栏的 **×** 不再退出程序，而是把窗口藏到**系统托盘**（通知区域），
共享继续跑，手机不会断。这是刻意的：手机正靠这台电脑上网时误点关闭，
代价是手机整个断网。

**开机自启例外**：由 `-autostart` 拉起时不弹窗口，只留托盘图标（开机就糊一个窗口
在脸上只会碍事）；手动双击仍然直接打开界面。想手动启动也不显示窗口，加 `-hidden`。

托盘图标上：

- **双击（或单击）**：把窗口叫回来；窗口被最小化过也能还原。
- **右键**：`显示主界面` / `隐藏到托盘` / `退出（停止共享）`。
- 第一次隐藏会弹一个气泡提示，免得以为程序被关掉了。

真正退出只有托盘菜单里的「退出」这一条路。走这条路时和以前关窗口一样：
停隧道、清掉手机上的系统代理，然后进程才结束，不会留下指向死端口的残留代理。

窗口藏起来之后又双击 `rvt.exe`，单实例逻辑会把那个隐藏的窗口重新显示出来。

几个实现细节（踩过的坑）：

- 托盘图标挂在**自己的隐藏窗口**上，消息交给 WebView2 已有的 `GetMessage`
  循环分发，不另起第二个消息循环——两个循环抢同一个线程会让窗口卡死。
- 关闭按钮是**替换窗口过程**（`SetWindowLongPtr(GWLP_WNDPROC)`）实现的：
  截下 `WM_CLOSE` 改成 `SW_HIDE`，只有菜单「退出」时才放行真正的销毁。
- 窗口、托盘、消息循环三者用 `runtime.LockOSThread` 钉在同一个 OS 线程上，
  否则 goroutine 一迁移，窗口就收不到消息。
- 图标直接从 exe 内嵌的资源里取（`ExtractIconEx`），不额外带一份 ico；
  取不到就退回系统默认图标。
- 托盘挂不上（极端情况）时**不替换窗口过程**，退回「关窗即退出」的老行为，
  绝不会出现「程序还在跑却找不到入口」。

> Windows 11 默认把**新出现的托盘图标放进「隐藏的图标」溢出区**（任务栏那个 `^`）。
> 想让它常驻，把它从溢出区拖到任务栏上即可——这是系统设置，程序改不了。

### 进程守护、开机自启与误杀

**守护重启（默认开启）**。双击 `rvt.exe` 时，第一个进程只负责拉起守护进程然后退出；
真正干活的是守护进程 `rvt.exe -guard` 和它拉起的主进程。所以任务管理器里会看到
**两个 `rvt.exe`**，这是正常的：

```
rvt.exe  -guard          ← 守护，崩溃后负责重启
  └─ rvt.exe             ← 主进程，界面和共享都在它里面
```

- 关窗口 / Ctrl-C 属于正常退出（退出码 0），守护进程一起结束，不会赖着不走。
- 异常退出才重启，最多连续 3 次，每次间隔 2 秒；超限后弹框并停止，避免崩溃死循环。
- 想单进程运行（调试用）：加 `-no-guard`。

**开机自启**。界面「设置」里有一个开关，写的是
`HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 的 `RvtTether` 值，不需要管理员权限。
命令行也能改：

```bat
rvt.exe -enable-autostart     :: 写入，指向当前这份 exe
rvt.exe -disable-autostart    :: 删除
```

把 exe 挪到别的目录后，注册表里还是旧路径，界面会显示「已启用，但指向的是旧路径」，
重新开关一次即可更新。

开关立刻弹回关闭状态并提示「被安全软件清除」时，是**安全软件在拦持久化**，不是权限问题。
本机实测：火绒（`usysdiag.exe`/`wsctrl.exe`）的「系统加固」默认拦截未签名程序创建启动项，
而且不弹窗、直接回滚——`SetStringValue` 明明返回成功，窗口关掉再看值已经没了。
同一个值用 PowerShell（已签名宿主）写就能留住，可见与代码无关。写入后会隔 800 ms
用**新打开的键**复核一次，就是为了不给你一个假的「已开启」。

绕过的办法有两个：在火绒「安全设置 → 系统加固」里放行本程序，再点开关；
或者按 `Win+R` 输入 `shell:startup`，把 `rvt.exe` 的快捷方式手动拖进「启动」文件夹。

**降低杀软误报与代码签名**。

- **元数据与按需提权**：`winres/winres.json` 嵌入了完整的 `VERSIONINFO`、图标与 `as invoker` Manifest（仅在开启热点进阶功能时通过独立辅助进程按需触发 UAC），既避免每次启动弹 UAC 或阻断 `HKCU\Run` 开机自启，也能显著降低杀软启发式风险分。`build.ps1` 会调用 [go-winres](https://github.com/tc-hib/go-winres) 生成 `.syso`（未安装则沿用已有 `.syso`）。
- **Release 打包防误报策略**：`.github/workflows/release.yml` 在推送 `v*` 标签或手动触发时自动构建多平台预编译包、16KB 对齐 APK、统一 `SHA256SUMS.txt` 以及 GitHub Build Provenance 溯源证明；**Release 构建默认不开启 `garble` 混淆，也不在便携 ZIP 内附带 `.vbs` 脚本**，避免触发 Windows Defender / SmartScreen / 火绒的误报规则。
- **CI 自动签名（可选）**：在 GitHub 仓库 Secrets 中配置 `WINDOWS_SIGN_PFX_BASE64` 与 `WINDOWS_SIGN_PFX_PASSWORD` 后，Release 流程会自动为 `rvt.exe` 添加 SHA-256 Authenticode 签名与 RFC3161 时间戳（DigiCert / Sectigo）；配置 `ANDROID_KEYSTORE_BASE64`、`ANDROID_KEYSTORE_PASSWORD`、`ANDROID_KEY_ALIAS`、`ANDROID_KEY_PASSWORD` 后，自动签名 Release APK。未配置时平滑跳过/回退，不阻断发布。
- **本地自签名证书**：个人本地编译可一键生成并信任本机代码签名证书，消除本机未知发布者警告：

```powershell
.\scripts\setup-dev-cert.ps1 -InstallTrust
.\build.ps1 desktop
```

> 若公开分发给其他用户，自签名证书无法被他人电脑默认信任，仍需商业代码签名证书（或 Azure Trusted Signing / SignPath），并在发版后通过 Microsoft Security Intelligence / 火绒误报反馈渠道提交白名单样本。

**防止误伤正在运行的实例**。启动时的「残留系统代理清理」会先确认手机上指向的端口
**在本机是否仍有人监听**；有人在监听就说明那是另一个活着的实例，跳过清理。
没有这层保护时，多个图标会把正在工作的那条共享的网络直接掐断。

### 后端 API

界面与后端同源部署，接口在 `/api` 下：

| 接口 | 说明 |
| --- | --- |
| `GET /api/state` | 完整状态（设备、模式可用性、统计、配置） |
| `POST /api/start` | 启动共享 |
| `POST /api/stop` | 停止共享 |
| `POST /api/config` | 保存配置 |
| `GET /api/devices` | 刷新设备列表 |
| `GET /api/logs?since=` | 历史日志 |
| `POST /api/autostart` | 开关开机自启（`{"enabled":true}`） |
| `GET /api/events` | SSE 事件流（`state` / `log`） |

契约定义在 `internal/api/types.go`，前端镜像在 `web/src/types.ts`，两者字段名必须一致。

---

## 实现要点

**为什么代理模式不用 DNS 配置。** 走 HTTP 代理时，应用把域名原样交给代理，
由电脑端解析。手机端完全不需要知道电脑的 DNS，私有 DNS、校园网 DNS 都能直接用。

**为什么全隧道模式用独立路由表。** `ip rule add priority 100 lookup 100` +
`ip route add default dev rvt0 table 100`，不动手机原本的路由表，
停止时删掉 rule 和 table 就完全还原。

**为什么上游代理要每 30 秒复查一次。** 中继启动时只探一次代理是不够的：
rvt 比 Clash / Bettbox 早起来几秒，那 5 秒探测窗口里 7890 还没开始监听，
中继就会判定「直连」并一路直连下去——国内站点正常，境外站点全超时，
用户看到的是「隧道开着但打不开网页」，只能重启程序才能恢复。
现在 `watchUpstream` 每 30 秒检查一次：当前没有上游、又探测到可用代理时，
运行期直接接上（`SetUpstream` 加读写锁，每条连接取一次快照，不会半程换路），
并顺带打开 DoT、清空 DNS 缓存——否则代理接上了、DNS 还在返回污染结果，
表现依旧是打不开。日志里会出现「检测到本机代理 127.0.0.1:7890，已动态接入」。

**反向也要管：代理中途挂了。** 只接不管的话，Clash 一被关掉，中继仍然指着
7890，每条连接都在拨一个没人监听的端口，手机侧就是「隧道开着但全失败」。
`dial()` 现在统计**连代理本身**的连续失败（拒绝连接、写不进 CONNECT、读不到应答），
达到 3 次就先复核一次——复核用的还是 CONNECT 探测，避免把「瞬时打满」误判成挂掉——
确认真没了才退回直连，同时关掉 DoT（没有代理时 8.8.8.8:853 连不上，留着只会让每次
解析先卡 6 秒）并清 DNS 缓存。退回后下一个 30 秒周期会重新探测，代理恢复了自动接回来。

> 代理正常返回 4xx/5xx **不计入**失败：那是目标站点的问题，代理活着。
> 成功一次即清零，避免长时间累积后一次抖动就降级。

**为什么设备端程序必须后台启动。** 它是常驻进程，前台运行会阻塞 adb shell，
所以用 `nohup ... &` 让它脱离当前 shell，日志写到设备上的文件。

**为什么代理用标准库 ReverseProxy。** 普通 HTTP 转发交给 `net/http/httputil`，
hop-by-hop 头、分块编码、压缩协商这些细节它已经处理好了；
只有 CONNECT 隧道需要自己实现（Hijack + 双向拷贝）。

**为什么 WebView2 而不是 Electron/Tauri。** go-webview2 是纯 Go，
内嵌了 `WebView2Loader.dll`，不需要 Node 运行时，也不需要用户装 SDK；
Windows 10/11 自带 WebView2 Runtime。

---

## 已验证 / 未验证

本机（Windows 11 + Go 1.27.4）实测通过：

- `go build ./...`、`go vet ./...` 全绿
- `go test ./...` 全绿：协议层单测、隧道中继端到端 6 项（TCP 回显 / 1 MiB 大包 /
  UDP 分帧 / DNS 改写 / 回环拒绝 / 非法握手）、HTTP 代理与 SOCKS5 代理 3 项、
  界面后端 8 项
- 三个架构的设备端程序交叉编译通过（arm64 纯 Go，arm/amd64 走 NDK）
- 桌面应用单文件启动，WebView2 窗口正常打开并渲染完整界面
- CDP 驱动 headless Chrome 验证界面渲染：6 个区块、9 项统计、SVG 速率图表、
  模式可用性提示、日志过滤与分页均正常，且与真实后端数据联动正确
- 免 root 模式的完整链路（`adb reverse` + `settings put global http_proxy`）
  在有设备时可用

**真机实测**（Redmi 24129PN74C，HyperOS 4 / Android 17，USB 连接）：

- 全隧道 App 模式建立 tun（`10.66.0.1/24`，MTU 1500），中继监听 `127.0.0.1:31416`
- 国内 CDN 大文件：手机经隧道 **3.04 MB/s**，同一资源电脑直连 **3.04 MB/s**——隧道本身没有额外损耗
- 连接回收：活动停止后 90 秒内 ESTABLISHED 由 192 回落到 104，CLOSE_WAIT ≈ 0
- 免 root 代理模式：`adb reverse` + `settings put global http_proxy` 生效，可正常上网

也就是说：**协议、代理、中继、界面、真机链路都验证过。**

**吞吐该怎么归因。** 隧道能跑满线路，出现「只有几十 KB/s」时瓶颈在上游代理节点：
中继经 `127.0.0.1:7890` 访问境外站点，手机的内层 TCP 叠在一条高延迟、有丢包的外层连接上，
窗口塌缩会把速度差放大到十倍级。这种情况换节点或改用国内镜像，比调隧道参数有效得多。

---

## 已知限制

- 代理模式下 UDP / QUIC 不通，不遵守系统代理的 App 不受影响。
- 免 root 模式依赖 `settings put global http_proxy`，部分 ROM 对全局代理有额外限制。
- 全隧道模式依赖内核 tun 能力，部分厂商 ROM 对策略路由有额外限制。
- 隧道是「TCP over TCP」：上游链路一丢包，内层 TCP 的重传会被放大成整条流停顿，
  经代理访问境外站点时可能明显慢于电脑直连。
- 代理模式不做流量整形与限速。
- 不处理手机作为服务端被外部主动连接的场景。

---

## 贡献

欢迎提 issue 和 PR。改动前请先跑一遍：

```bash
go build ./... && go vet ./... && go test ./...
gofmt -l .            # 应无输出
cd web && npm run typecheck && npm run build
```

仓库自带 GitHub Actions，push 和 PR 会自动跑上面这些检查。
细节见 `.github/PULL_REQUEST_TEMPLATE.md`。

---

## License

[MIT](LICENSE)
