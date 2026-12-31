// 与后端 internal/api/types.go 保持一致的数据契约。
// 字段名必须完全一致，避免前端静默失效。

export type Mode = 'apk';

export type RouteMode = 'smart' | 'proxy' | 'direct';

export interface ModeInfo {
  id: Mode;
  name: string;
  summary: string;
  available: boolean;
  unavailable: string;
}

export interface DeviceInfo {
  serial: string;
  state: string;
  model: string;
  android: string;
  abi: string;
  ready: boolean;
  running?: boolean;
  port?: number;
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
  tcpActive: number;
  udpActive: number;
}

export interface Config {
  mode: Mode;
  port: number;
  dns: string;
  waitSec: number;
  serial: string;
  routeMode?: RouteMode;
  proxyAddr?: string;
  udpDirect?: boolean;
  allowQUIC?: boolean;
  enableIPv6?: boolean;
  bypassApps?: string;
  directDomains?: string;
  proxyDomains?: string;
  autoConnect?: boolean;
  trace?: boolean;
}

export interface RelayStatus {
  routeMode: RouteMode;
  upstream: string;
  udpMode: 'direct' | 'proxy' | 'blackhole-direct' | string;
  dotEnabled: boolean;
  dotAddr?: string;
  allowQUIC: boolean;
  enableIPv6?: boolean;
  trace: boolean;
}

export interface DiagnoseItem {
  id: string;
  name: string;
  status: 'ok' | 'warn' | 'error';
  latencyMs?: number;
  detail: string;
}

export interface DiagnoseReport {
  checkedAt: string;
  upstream?: string;
  items: DiagnoseItem[];
}

export interface RulesStatus {
  usingExternal: boolean;
  domainCount: number;
  cidrCount: number;
  updatedAt?: string;
  source: string;
}

export interface LinkStatus {
  ok: boolean;
  message: string;
  reverseAlive: boolean;
  deviceOnline: boolean;
  checkedAt: string;
}

export type AttachmentStatus =
  | 'latest'
  | 'outdated'
  | 'not_installed'
  | 'local_missing'
  | 'no_device'
  | 'unknown';

export interface AttachmentInfo {
  id: 'apk' | string;
  name: string;
  status: AttachmentStatus;
  upToDate: boolean;
  canUpdate: boolean;
  localFile?: string;
  localHash?: string;
  remoteHash?: string;
  remoteVersion?: string;
  message: string;
}

export interface AttachmentsState {
  serial?: string;
  checkedAt?: string;
  allLatest: boolean;
  items: AttachmentInfo[];
}

export interface State {
  running: boolean;
  activeCount?: number;
  mode: Mode;
  available: ModeInfo[];
  device: DeviceInfo | null;
  devices: DeviceInfo[];
  config: Config;
  stats: Stats;
  uptimeSecs: number;
  lastError: string;
  /** 最近一次设备枚举失败的原因；空表示枚举正常 */
  adbError?: string;
  /** 正在自动重启 adb 服务端以自愈 */
  adbRestarting?: boolean;
  version: string;
  serverTime: string;
  linkStatus: LinkStatus;
  /** 当前运行中继的实时出口与分流状态 */
  relayStatus?: RelayStatus;
  /** 开机自启项是否已启用 */
  autoStart: boolean;
  /** 注册表里记录的命令行；路径失效时用来提示用户 */
  autoStartCmd?: string;
  /** 已启用，但指向的不是当前这份 exe（用户移动过程序） */
  autoStartStale?: boolean;
  /** 当前选中设备的附件版本检查状态 */
  attachments?: AttachmentsState;
}

export interface LogEntry {
  time: string; // RFC3339
  level: 'info' | 'warn' | 'error';
  message: string;
}

export interface StartRequest {
  mode: Mode;
  port: number;
  dns: string;
  waitSec: number;
  serial: string;
  routeMode?: RouteMode;
  proxyAddr?: string;
  udpDirect?: boolean;
  allowQUIC?: boolean;
  enableIPv6?: boolean;
  bypassApps?: string;
  directDomains?: string;
  proxyDomains?: string;
  autoConnect?: boolean;
  trace?: boolean;
}

export interface StopRequest {
  mode: Mode;
  serial?: string;
}

export interface ConfigRequest {
  mode: Mode;
  port: number;
  dns: string;
  waitSec: number;
  serial: string;
  routeMode?: RouteMode;
  proxyAddr?: string;
  udpDirect?: boolean;
  allowQUIC?: boolean;
  enableIPv6?: boolean;
  bypassApps?: string;
  directDomains?: string;
  proxyDomains?: string;
  autoConnect?: boolean;
  trace?: boolean;
}

export interface ApiResponse {
  ok: boolean;
  error?: string;
}

export interface AutoStartRequest {
  enabled: boolean;
}

export interface UpdateAttachmentRequest {
  serial: string;
  target: 'apk' | 'all';
}

export interface ShareProfile {
  id: string;
  name: string;
  adapterName: string;
  type: 'wifi' | 'ethernet' | 'cellular' | 'vpn' | 'other' | string;
  connected: boolean;
  default: boolean;
  sharable: boolean;
}

export interface WiredAdapter {
  guid: string;
  name: string;
  deviceName: string;
  mediaType: 'ethernet' | 'wifi' | 'other' | string;
  connected: boolean;
  sharingEnabled: boolean;
  sharingRole: 'public' | 'private' | '';
}

export interface HotspotClient {
  mac: string;
  ip: string;
  hostName: string;
  vendor: string;
  blocked: boolean;
}

export interface HotspotTraffic {
  bytesSent: number;
  bytesRecv: number;
  upSpeed: number;
  downSpeed: number;
}

export interface ProxyBridgeStatus {
  enabled: boolean;
  running: boolean;
  port: number;
  listenAddr: string;
  upstream: string;
  pacUrl: string;
  firewallOk: boolean;
  error?: string;
}

export interface WiredRouterStatus {
  supported: boolean;
  running: boolean;
  publicGuid?: string;
  publicName?: string;
  privateGuid?: string;
  privateName?: string;
  error?: string;
}

export interface DNSProtectionStatus {
  enabled: boolean;
  active: boolean;
  preset: string;
  customDns?: string;
  upstream?: string;
  adBlock: boolean;
  blockedQueries: number;
  totalQueries: number;
  listenAddr?: string;
  error?: string;
}

export interface RouterSecurityConfig {
  hostShield: boolean;
  guestIsolation: boolean;
  encryptedDns: boolean;
  rebindingDefense: boolean;
}

export interface RouterTelemetry {
  version: string;
  health: 'healthy' | 'healing' | 'degraded' | 'idle' | string;
  uptimeSecs: number;
  healCount: number;
  lastHealNote?: string;
  mtu: number;
  dnsCacheHits: number;
  dnsAvgLatencyMs: number;
  dnsDoTActive: boolean;
  rebindingBlocked: number;
  security: RouterSecurityConfig;
}

export interface HotspotStatus {
  supported: boolean;
  running: boolean;
  ssid: string;
  passphrase: string;
  band: 'auto' | '2.4' | '5' | '6' | string;
  supportedBands: string[];
  clients: number;
  maxClients: number;
  clientList: HotspotClient[];
  sourceId: string;
  sourceName: string;
  profiles: ShareProfile[];
  traffic: HotspotTraffic;
  gatewayIp: string;
  subnet?: string;
  engine?: 'self' | 'system' | string;
  natMode?: 'winnat' | 'system' | 'none' | string;
  isAdmin: boolean;
  wired: WiredRouterStatus;
  wiredAdapters: WiredAdapter[];
  proxyBridge: ProxyBridgeStatus;
  dns: DNSProtectionStatus;
  router?: RouterTelemetry;
  error: string;
}

export interface HotspotStartOptions {
  ssid?: string;
  password?: string;
  band?: string;
  sourceId?: string;
}

export interface HotspotProxyOptions {
  enabled: boolean;
  port?: number;
  upstream?: string;
}

export interface HotspotDNSOptions {
  enabled: boolean;
  preset: string;
  customDns?: string;
  adBlock: boolean;
}
