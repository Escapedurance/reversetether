// 与后端 internal/api/types.go 保持一致的数据契约。
// 字段名必须完全一致，避免前端静默失效。

export type Mode = 'proxy' | 'tunnel';

export interface ModeInfo {
  id: Mode;
  name: string;
  summary: string;
  available: boolean;
  unavailable: string;
  needsRoot: boolean;
}

export interface DeviceInfo {
  serial: string;
  state: string;
  model: string;
  android: string;
  abi: string;
  rooted: boolean;
  ready: boolean;
}

export interface Stats {
  active: number;
  total: number;
  bytesUp: number;
  bytesDown: number;
  failures: number;
  upSpeed: number;
  downSpeed: number;
  tcpConns: number;
  socksConns: number;
  tcpActive: number;
  udpActive: number;
}

export interface Config {
  mode: Mode;
  port: number;
  proxyPort: number;
  dns: string;
  waitSec: number;
  serial: string;
}

export interface LinkStatus {
  ok: boolean;
  message: string;
  reverseAlive: boolean;
  deviceOnline: boolean;
  proxyMatches: boolean;
  checkedAt: string;
}

export interface State {
  running: boolean;
  mode: Mode;
  available: ModeInfo[];
  device: DeviceInfo | null;
  devices: DeviceInfo[];
  config: Config;
  stats: Stats;
  uptimeSecs: number;
  proxyAddr: string;
  socksAddr: string;
  phoneProxy: string;
  rooted: boolean;
  lastError: string;
  /** 最近一次设备枚举失败的原因；空表示枚举正常 */
  adbError?: string;
  /** 正在自动重启 adb 服务端以自愈 */
  adbRestarting?: boolean;
  version: string;
  serverTime: string;
  linkStatus: LinkStatus;
  /** 开机自启项是否已启用 */
  autoStart: boolean;
  /** 注册表里记录的命令行；路径失效时用来提示用户 */
  autoStartCmd?: string;
  /** 已启用，但指向的不是当前这份 exe（用户移动过程序） */
  autoStartStale?: boolean;
}

export interface LogEntry {
  time: string; // RFC3339
  level: 'info' | 'warn' | 'error';
  message: string;
}

export interface StartRequest {
  mode: Mode;
  port: number;
  proxyPort: number;
  dns: string;
  waitSec: number;
  serial: string;
}

export interface StopRequest {
  mode: Mode;
}

export interface ConfigRequest {  mode: Mode;
  port: number;
  proxyPort: number;
  dns: string;
  waitSec: number;
  serial: string;
}

export interface ApiResponse {
  ok: boolean;
  error?: string;
}

export interface AutoStartRequest {
  enabled: boolean;
}
