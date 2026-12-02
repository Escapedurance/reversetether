# 反向网络共享 · 前端界面

「反向网络共享」桌面工具的操作界面。Vite + React + TypeScript 单页应用，构建产物输出到 `web/dist/`，供 Go 端用 `go:embed` 打包进可执行文件。

界面为中文文案、桌面工具风格，全部使用手写 CSS，未引入任何重量级 UI 框架。

## 依赖

运行时依赖：

| 包 | 版本 | 用途 |
| --- | --- | --- |
| `react` | ^19.3.1 | UI 运行时 |
| `react-dom` | ^19.3.1 | DOM 渲染 |

开发依赖：

| 包 | 版本 | 用途 |
| --- | --- | --- |
| `vite` | ^7.3.8 | 构建工具 |
| `@vitejs/plugin-react` | ^5.2.0 | React 快速刷新 / JSX 转换 |
| `typescript` | ^5.9.3 | 类型检查 |
| `@types/react` | ^19.3.3 | React 类型定义 |
| `@types/react-dom` | ^19.3.0 | ReactDOM 类型定义 |

图表为手写 SVG 折线图（`src/components/RateChart.tsx`），未使用 recharts 等图表库。

## 命令

```bash
npm install        # 安装依赖
npm run dev        # 开发服务器，默认 http://localhost:5173
npm run build      # 类型检查 + 生产构建，产物在 dist/
npm run preview    # 本地预览构建产物
npm run typecheck  # 仅做类型检查
```

`npm run build` 等价于 `tsc -b && vite build`，TypeScript 开启 `strict`，任何类型错误都会让构建失败。

### 构建配置说明

- `vite.config.ts` 中 `base: './'`：资源使用相对路径引用。Go 端把 `dist/` 嵌入后无论挂在哪个路径下都能正确加载。
- `build.outDir` 为 `dist`，`build.assetsDir` 为 `assets`。
- `server.proxy` 与 `preview.proxy` 把 `/api` 转发到 `http://127.0.0.1:8787`，仅用于本地开发。生产环境由 Go 后端同源提供 UI 与 API，不经过代理。

### 目录结构

```
web/
├── index.html
├── package.json
├── vite.config.ts
├── tsconfig.json / tsconfig.app.json / tsconfig.node.json
├── dist/                 # 构建产物（go:embed 的输入）
└── src/
    ├── main.tsx          # 入口
    ├── App.tsx           # 页面组装
    ├── types.ts          # 与后端一致的数据契约
    ├── api.ts            # HTTP 客户端
    ├── format.ts         # 字节数 / 速率 / 时间格式化
    ├── styles.css        # 全部样式
    ├── hooks/
    │   ├── useBackend.ts     # 状态聚合：初始拉取 + SSE 增量
    │   ├── useEventStream.ts # SSE 连接与指数退避重连
    │   └── useRateHistory.ts # 速率环形缓冲（60 点）
    └── components/
        ├── StatusBar.tsx     # 顶部状态栏
        ├── DeviceCard.tsx    # 设备卡片
        ├── ModeSelector.tsx  # 模式选择卡片
        ├── StatsPanel.tsx    # 流量统计
        ├── RateChart.tsx     # SVG 折线图
        ├── LogPanel.tsx      # 实时日志
        └── SettingsPanel.tsx # 设置表单
```

## 后端 API 契约摘要

后端在本机 `http://127.0.0.1:8787` 提供接口。前端以同源方式访问 `/api/*` 路径。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/state` | 返回完整 `State` 对象 |
| GET | `/api/devices` | 返回 `DeviceInfo[]` |
| GET | `/api/logs?since=<RFC3339>` | 返回 `LogEntry[]` |
| POST | `/api/start` | body `StartRequest`，返回 `{ok, error?}` |
| POST | `/api/stop` | body `StopRequest`，返回 `{ok, error?}` |
| POST | `/api/config` | body `ConfigRequest`，返回 `{ok, error?}` |
| GET | `/api/events` | SSE 长连接 |

### SSE 事件格式

每条消息形如 `data: {json}\n\n`，JSON 为：

```jsonc
{ "type": "state", "data": { /* State */ } }
{ "type": "log",   "data": { /* LogEntry */ } }
```

前端行为：

- 页面加载时先 `GET /api/state` + `GET /api/logs` 拉一次，之后完全依赖 SSE 增量更新。
- 断线后按指数退避重连：`1s → 2s → 4s → …`，最长退避 `30s`；重连成功后重置退避计数。
- 顶部状态栏实时显示通道状态（已连接 / 断开重连中 / 连接中）。

### 数据类型

完整定义见 `src/types.ts`，与后端 `internal/api/types.go` 一一对应，字段名必须保持一致。

- `Mode`：`'proxy' | 'tunnel'`
- `ModeInfo`：`id / name / summary / available / unavailable / needsRoot`
- `DeviceInfo`：`serial / state / model / android / abi / rooted / ready`
- `Stats`：`active / total / bytesUp / bytesDown / failures / upSpeed / downSpeed / tcpConns / socksConns / tcpActive / udpActive`
- `Config`：`mode / port / proxyPort / dns / waitSec / serial`
- `State`：`running / mode / available / device / devices / config / stats / uptimeSecs / proxyAddr / socksAddr / phoneProxy / rooted / lastError / version / serverTime`
- `LogEntry`：`time`（RFC3339）/ `level`（`info | warn | error`）/ `message`

请求体：

- `StartRequest`：`mode / port / proxyPort / dns / waitSec / serial`
- `StopRequest`：`mode`
- `ConfigRequest`：`mode / port / proxyPort / dns / waitSec / serial`

### 错误处理

- 后端返回 `{ok: false, error: "..."}` 时，前端抛出 `ApiError`，在页面顶部显示红色错误条（可手动关闭）。
- `State.lastError` 非空时显示橙色「后端错误」条，常驻直到后端清空。
- 网络不可达时提示「无法连接本地服务」。

## 界面行为说明

### 两种模式

- **免 Root 代理（proxy）**：手机端无需安装任何东西。电脑起 HTTP + SOCKS5 代理，`adb reverse` 把端口转给手机，手机系统全局代理指向电脑。**只有遵守系统代理的应用会走电脑网络**；不遵守代理的 App 与 UDP / QUIC 流量不会经过电脑。界面在选中该模式时顶部常驻蓝色提示条，模式卡片内也逐条列出了限制。
- **Root 全隧道（tunnel）**：需要手机已 Root，手机端跑独立程序做 IP 层全量转发，不装 APK。设备未 Root 时该模式的单选项与分段控件按钮均被禁用，并显示后端返回的 `unavailable` 原因。

模式可用性以 `State.available` 里的 `available` / `unavailable` 字段为准，不由前端自行推断。

### 其它交互

- 顶部主按钮在未连接时为「连接共享」，连接后变为「断开共享」，请求期间显示「连接中」并禁用。
- 设备卡片显示机型、Android 版本、序列号、ABI、Root 状态、adb 状态；多设备时提供下拉选择。设备未就绪时按 `state` 给出针对性提示（未授权 / offline / 未检测到设备）。
- 流量统计区展示累计上下行流量、当前速率、活动连接、累计连接、失败数、TCP/SOCKS 与 TCP/UDP 细分。速率折线图在页面内维护 60 点环形缓冲，采样最小间隔 1 秒；SSE 推送与 1 秒定时器双通道采样，后端长时间不推送时曲线也不会停住。
- 日志面板自动滚动到底部，可暂停滚动（暂停后手动上滚会恢复自动跟随），可按级别过滤（全部 / 警告 / 错误，其中「警告」包含 warn 与 error）。info / warn / error 分别使用灰、黄、红三色。
- 设置区包含隧道端口、代理端口、上游 DNS、等待设备秒数、设备序列号，保存调用 `POST /api/config`。DNS 留空表示由后端自动探测。
- 字节数格式化为 `B / KiB / MiB / GiB`，速率同理（如 `64.0 KiB/s`）。
