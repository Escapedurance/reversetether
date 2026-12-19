import { memo, useEffect, useMemo, useState } from 'react';
import { formatBytes, formatRate } from '../format';
import type { HotspotBackend } from '../hooks/useHotspot';
import type { HotspotClient } from '../types';
import { WifiQrCode } from './WifiQrCode';

const SSID_MAX_BYTES = 32;
const PASSWORD_MIN = 8;
const PASSWORD_MAX = 63;

type DrawerKey = 'security' | 'dns' | 'proxy' | 'wired' | null;

const BAND_LABELS: Record<string, string> = {
  auto: '自动',
  '2.4': '2.4G',
  '5': '5G',
  '6': '6G',
};

const BAND_FULL_LABELS: Record<string, string> = {
  auto: '自动频段',
  '2.4': '2.4 GHz',
  '5': '5 GHz',
  '6': '6 GHz',
};

const PROFILE_TYPE_LABELS: Record<string, string> = {
  ethernet: '有线',
  wifi: 'Wi-Fi',
  vpn: 'VPN',
  cellular: '蜂窝',
  other: '网络',
};

const DNS_PRESETS = [
  { id: 'system', name: '自动', ip: '跟随系统' },
  { id: 'alidns', name: '阿里 DNS', ip: '223.5.5.5' },
  { id: 'cloudflare', name: 'Cloudflare', ip: '1.1.1.1' },
  { id: 'cloudflare_family', name: '家庭安全', ip: '1.1.1.3' },
  { id: 'quad9', name: 'Quad9 安全', ip: '9.9.9.9' },
  { id: 'google', name: 'Google', ip: '8.8.8.8' },
  { id: 'custom', name: '自定义', ip: 'IPv4' },
];

const QUICK_EMOJIS = ['🚀', '⚡', '☕', '🎮', '📶'];

function utf8Bytes(s: string): number {
  return new TextEncoder().encode(s).length;
}

function validate(ssid: string, password: string): string {
  if (!ssid && !password) return '';
  const bytes = utf8Bytes(ssid);
  if (bytes < 1 || bytes > SSID_MAX_BYTES) {
    return `网络名称需为 1 至 ${SSID_MAX_BYTES} 字节，当前 ${bytes} 字节`;
  }
  const chars = Array.from(password).length;
  if (chars < PASSWORD_MIN || chars > PASSWORD_MAX) {
    return `密码需为 ${PASSWORD_MIN} 至 ${PASSWORD_MAX} 个字符，当前 ${chars} 个`;
  }
  return '';
}

const RANDOM_SSID_PREFIXES = [
  'AirLink',
  'NovaNet',
  'FastWiFi',
  'MeshNet',
  'CloudAP',
  'HomeNet',
  'DirectAP',
  'SparkNet',
];
const SSID_ALPHANUM = 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789';
const PASS_UPPER = 'ABCDEFGHJKLMNPQRSTUVWXYZ';
const PASS_LOWER = 'abcdefghijkmnpqrstuvwxyz';
const PASS_DIGIT = '23456789';
const PASS_SYMBOL = '!@#$%^&*-_=+?~';
const PASS_ALL = PASS_UPPER + PASS_LOWER + PASS_DIGIT + PASS_SYMBOL;

/** 使用拒绝采样消除取模偏差，基于 Web Crypto CSPRNG 生成 [0, max) 均匀随机整数。 */
function secureRandInt(max: number): number {
  if (max <= 1) return 0;
  const limit = Math.floor(0x100000000 / max) * max;
  const buf = new Uint32Array(1);
  let v = 0;
  do {
    crypto.getRandomValues(buf);
    v = buf[0];
  } while (v >= limit);
  return v % max;
}

function generateRandomSSID(): string {
  const prefix = RANDOM_SSID_PREFIXES[secureRandInt(RANDOM_SSID_PREFIXES.length)];
  let suffix = '';
  for (let i = 0; i < 6; i++) {
    suffix += SSID_ALPHANUM[secureRandInt(SSID_ALPHANUM.length)];
  }
  return `${prefix}-${suffix}`;
}

/**
 * 生成 20 位防暴力破解 WPA2-PSK 强密码（约 122 bit 熵）：
 * 强制覆盖大写、小写、数字与 WPA2/扫码安全的特殊符号，并用 CSPRNG 执行 Fisher-Yates 洗牌。
 */
function generateStrongPassword(length = 20): string {
  const n = Math.min(Math.max(length, 16), PASSWORD_MAX);
  const chars = [
    PASS_UPPER[secureRandInt(PASS_UPPER.length)],
    PASS_LOWER[secureRandInt(PASS_LOWER.length)],
    PASS_DIGIT[secureRandInt(PASS_DIGIT.length)],
    PASS_SYMBOL[secureRandInt(PASS_SYMBOL.length)],
  ];
  for (let i = 4; i < n; i++) {
    chars.push(PASS_ALL[secureRandInt(PASS_ALL.length)]);
  }
  for (let i = chars.length - 1; i > 0; i--) {
    const j = secureRandInt(i + 1);
    [chars[i], chars[j]] = [chars[j], chars[i]];
  }
  return chars.join('');
}

function evaluatePasswordStrength(pass: string): {
  level: 'weak' | 'medium' | 'strong' | 'fortress';
  label: string;
  bits: number;
} | null {
  if (!pass) return null;
  let pool = 0;
  if (/[a-z]/.test(pass)) pool += 26;
  if (/[A-Z]/.test(pass)) pool += 26;
  if (/[0-9]/.test(pass)) pool += 10;
  if (/[^A-Za-z0-9]/.test(pass)) pool += 28;
  const len = Array.from(pass).length;
  const bits = pool > 1 ? Math.round(len * Math.log2(pool)) : 0;
  if (len < PASSWORD_MIN || bits < 48) {
    return { level: 'weak', label: '偏弱，易被破解', bits };
  }
  if (bits < 72) {
    return { level: 'medium', label: '中等强度', bits };
  }
  if (bits < 100) {
    return { level: 'strong', label: '高强度', bits };
  }
  return { level: 'fortress', label: '防破解强密码', bits };
}

function clientKind(c: HotspotClient): 'phone' | 'console' | 'pc' {
  const hint = `${c.vendor} ${c.hostName}`.toLowerCase();
  if (hint.includes('nintendo') || hint.includes('sony') || hint.includes('xbox') || hint.includes('playstation')) {
    return 'console';
  }
  if (
    hint.includes('apple') ||
    hint.includes('iphone') ||
    hint.includes('ipad') ||
    hint.includes('xiaomi') ||
    hint.includes('redmi') ||
    hint.includes('huawei') ||
    hint.includes('samsung') ||
    hint.includes('oppo') ||
    hint.includes('vivo') ||
    hint.includes('oneplus') ||
    hint.includes('pixel') ||
    hint.includes('android') ||
    hint.includes('随机')
  ) {
    return 'phone';
  }
  return 'pc';
}

/* ==================== 简洁线性图标 ==================== */

function WifiIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.1" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M5 12.55a11 11 0 0 1 14.08 0" />
      <path d="M1.42 9a16 16 0 0 1 21.16 0" />
      <path d="M8.53 16.11a6 6 0 0 1 6.95 0" />
      <circle cx="12" cy="19.5" r="1.2" fill="currentColor" />
    </svg>
  );
}

function EyeIcon({ open }: { open: boolean }) {
  return open ? (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7-10-7-10-7Z" />
      <circle cx="12" cy="12" r="3" />
    </svg>
  ) : (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M17.94 17.94A10.94 10.94 0 0 1 12 19c-6.5 0-10-7-10-7a21.8 21.8 0 0 1 5.06-5.94" />
      <path d="M9.9 4.24A10.94 10.94 0 0 1 12 5c6.5 0 10 7 10 7a21.8 21.8 0 0 1-2.16 3.19" />
      <path d="M14.12 14.12a3 3 0 1 1-4.24-4.24" />
      <path d="M1 1l22 22" />
    </svg>
  );
}

function CopyIcon({ copied }: { copied: boolean }) {
  return copied ? (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M20 6 9 17l-5-5" />
    </svg>
  ) : (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <rect x="9" y="9" width="13" height="13" rx="2" />
      <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
    </svg>
  );
}

function ShieldIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10Z" />
    </svg>
  );
}

function ProxyIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <circle cx="12" cy="12" r="9" />
      <path d="M3 12h18" />
      <path d="M12 3a14.5 14.5 0 0 1 0 18 14.5 14.5 0 0 1 0-18Z" />
    </svg>
  );
}

function EthernetIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <rect x="4" y="4" width="16" height="12" rx="2" />
      <path d="M9 16v4M15 16v4M8 8v3M12 8v3M16 8v3" />
    </svg>
  );
}

function ChevronIcon({ open }: { open: boolean }) {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2.1"
      strokeLinecap="round"
      strokeLinejoin="round"
      className={`ws-chevron${open ? ' open' : ''}`}
      aria-hidden="true"
    >
      <path d="m6 9 6 6 6-6" />
    </svg>
  );
}

function DeviceKindIcon({ kind }: { kind: 'phone' | 'console' | 'pc' }) {
  if (kind === 'phone') {
    return (
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <rect x="6" y="2" width="12" height="20" rx="2.5" />
        <path d="M12 18h.01" />
      </svg>
    );
  }
  if (kind === 'console') {
    return (
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <rect x="2" y="6" width="20" height="12" rx="4" />
        <path d="M6 12h4M8 10v4M15 11h.01M18 13h.01" />
      </svg>
    );
  }
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <rect x="3" y="4" width="18" height="12" rx="2" />
      <path d="M2 20h20" />
    </svg>
  );
}

interface Props {
  hotspot: HotspotBackend;
  compact?: boolean;
  onOpenFull?: () => void;
}

export const HotspotCard = memo(function HotspotCard({ hotspot, compact = false, onOpenFull }: Props) {
  const {
    status,
    busy,
    error,
    clearError,
    saveConfig,
    start,
    stop,
    setClientBlocked,
    startWired,
    stopWired,
    configureProxy,
    configureDNS,
    configureSecurity,
    elevate,
  } = hotspot;

  const [openDrawer, setOpenDrawer] = useState<DrawerKey>(null);
  const [ssid, setSsid] = useState('');
  const [password, setPassword] = useState('');
  const [band, setBand] = useState('auto');
  const [sourceId, setSourceId] = useState('');
  const [reveal, setReveal] = useState(false);
  const [passReveal, setPassReveal] = useState(false);
  const [copiedKey, setCopiedKey] = useState('');
  const [savedTip, setSavedTip] = useState(false);
  const [savingConfig, setSavingConfig] = useState(false);
  const [elevatingMsg, setElevatingMsg] = useState('');

  // 网络增强参数
  const [proxyPort, setProxyPort] = useState('7899');
  const [proxyUpstream, setProxyUpstream] = useState('');
  const [dnsPreset, setDnsPreset] = useState('system');
  const [dnsCustom, setDnsCustom] = useState('');
  const [dnsAdBlock, setDnsAdBlock] = useState(true);
  const [wiredPublic, setWiredPublic] = useState('');
  const [wiredPrivate, setWiredPrivate] = useState('');

  useEffect(() => {
    if (!copiedKey) return;
    const t = window.setTimeout(() => setCopiedKey(''), 1800);
    return () => window.clearTimeout(t);
  }, [copiedKey]);

  useEffect(() => {
    if (!savedTip) return;
    const t = window.setTimeout(() => setSavedTip(false), 2200);
    return () => window.clearTimeout(t);
  }, [savedTip]);

  useEffect(() => {
    if (!status) return;
    if (status.dns?.enabled) {
      if (status.dns.preset) setDnsPreset(status.dns.preset);
      if (status.dns.customDns) setDnsCustom(status.dns.customDns);
      setDnsAdBlock(status.dns.adBlock);
    }
    if (status.wiredAdapters?.length) {
      if (!wiredPublic) {
        const defPub =
          status.wiredAdapters.find((a) => a.guid === status.wired.publicGuid) ||
          status.wiredAdapters.find((a) => a.connected && a.mediaType === 'wifi') ||
          status.wiredAdapters.find((a) => a.connected);
        if (defPub) setWiredPublic(defPub.guid);
      }
      if (!wiredPrivate) {
        const defPriv =
          status.wiredAdapters.find((a) => a.guid === status.wired.privateGuid) ||
          status.wiredAdapters.find((a) => a.mediaType === 'ethernet' && a.guid !== wiredPublic);
        if (defPriv) setWiredPrivate(defPriv.guid);
      }
    }
  }, [status, wiredPublic, wiredPrivate]);

  const running = status?.running ?? false;
  const supported = status?.supported ?? true;
  const isAdmin = status?.isAdmin ?? false;
  const isSelfEngine = status?.engine === 'self';
  const natMode = status?.natMode ?? '';
  const engineLabel =
    isSelfEngine
      ? natMode === 'winnat'
        ? '自研路由 v2 · WinNAT'
        : '自研路由 v2'
      : natMode === 'winnat'
        ? '系统热点 · WinNAT 接管'
        : '系统热点';
  const router = status?.router;
  const security = router?.security ?? {
    hostShield: true,
    guestIsolation: false,
    encryptedDns: true,
    rebindingDefense: true,
  };
  const trimmedSsid = ssid.trim();
  const effectiveSsid = trimmedSsid || status?.ssid || '';
  const effectivePass = password || status?.passphrase || '';
  const formError =
    running || compact
      ? ''
      : trimmedSsid || password
        ? validate(effectiveSsid, effectivePass)
        : '';
  const shownError = formError || error || status?.error || '';
  const clients = status?.clients ?? 0;
  const maxClients = status?.maxClients ?? 8;
  const clientList = status?.clientList ?? [];
  const activeSsid = trimmedSsid || status?.ssid || '';
  const activePass = password || status?.passphrase || '';
  const supportedBands = useMemo(
    () => (status?.supportedBands?.length ? status.supportedBands : ['auto', '2.4', '5']),
    [status?.supportedBands],
  );

  const copyText = (key: string, text: string) => {
    if (!text) return;
    void navigator.clipboard?.writeText(text).then(() => setCopiedKey(key));
  };

  const toggle = () => {
    if (busy || !supported) return;
    if (running) {
      void stop();
      return;
    }
    if (formError) return;
    void start(
      compact
        ? {}
        : {
            ssid: trimmedSsid || password ? effectiveSsid : '',
            password: trimmedSsid || password ? effectivePass : '',
            band: band || 'auto',
            sourceId,
          },
    );
  };

  const persistCredentials = async (nextSsid: string, nextPass: string) => {
    const cleanSsid = nextSsid.trim();
    if (validate(cleanSsid, nextPass)) return;
    setSavingConfig(true);
    const ok = await saveConfig({
      ssid: cleanSsid,
      password: nextPass,
      band: band || 'auto',
      sourceId,
    });
    setSavingConfig(false);
    if (ok) {
      setSavedTip(true);
    }
  };

  const handleSaveConfig = () => {
    if (busy || savingConfig || running || formError) return;
    const targetSsid = trimmedSsid || status?.ssid || '';
    const targetPass = password || status?.passphrase || '';
    void persistCredentials(targetSsid, targetPass);
  };

  const handleElevate = async () => {
    const ok = await elevate();
    if (ok) {
      setElevatingMsg('已通过系统授权启动管理员实例，当前窗口即将自动交接…');
    }
  };

  const appendEmoji = (emoji: string) => {
    const base = ssid || status?.ssid || 'MyWiFi';
    const next = `${base}${emoji}`;
    if (utf8Bytes(next) <= SSID_MAX_BYTES) {
      setSsid(next);
      if (!password && status?.passphrase) {
        setPassword(status.passphrase);
      }
    }
  };

  const handleRandomSsid = () => {
    const nextSsid = generateRandomSSID();
    const nextPass = password || status?.passphrase || generateStrongPassword(20);
    setSsid(nextSsid);
    setPassword(nextPass);
    void persistCredentials(nextSsid, nextPass);
  };

  const handleRandomPassword = () => {
    const nextSsid = trimmedSsid || status?.ssid || generateRandomSSID();
    const nextPass = generateStrongPassword(20);
    setSsid(nextSsid);
    setPassword(nextPass);
    setReveal(true);
    void persistCredentials(nextSsid, nextPass);
  };

  const handleRandomCredentials = () => {
    const nextSsid = generateRandomSSID();
    const nextPass = generateStrongPassword(20);
    setSsid(nextSsid);
    setPassword(nextPass);
    setReveal(true);
    void persistCredentials(nextSsid, nextPass);
  };

  const toggleDrawer = (key: Exclude<DrawerKey, null>) => {
    setOpenDrawer((prev) => (prev === key ? null : key));
  };

  const copyShareBundle = () => {
    if (!activeSsid) return;
    const lines = [`Wi-Fi 名称：${activeSsid}`];
    if (activePass) lines.push(`密码：${activePass}`);
    if (status?.proxyBridge?.running) {
      lines.push(`代理地址：${status.proxyBridge.listenAddr}`);
      lines.push(`PAC：${status.proxyBridge.pacUrl}`);
    }
    copyText('bundle', lines.join('\n'));
  };

  /* ==================== 首页紧凑卡片（总览控制台） ==================== */
  if (compact) {
    const bandTag = BAND_LABELS[status?.band || 'auto'] || '自动';
    const traffic = status?.traffic;
    return (
      <section className={`card hotspot-mini${running ? ' on' : ''}`}>
        <div className="hotspot-mini-top">
          <div className="hotspot-mini-id">
            <span className={`hotspot-badge ${busy ? 'busy' : running ? 'on' : ''}`}>
              <WifiIcon />
            </span>
            <div className="hotspot-mini-text">
              <div className="hotspot-mini-title-row">
                <h2 className="card-title">分享 WiFi</h2>
                <span
                  role="status"
                  aria-atomic="true"
                  className={`tag ${running ? 'tag-ok' : 'tag-muted'}`}
                >
                  {busy ? '切换中…' : running ? `${clients}/${maxClients} 台` : '未开启'}
                </span>
                {running && status?.band && status.band !== 'auto' && (
                  <span className="tag tag-info">{bandTag}</span>
                )}
              </div>
              <p className="hotspot-mini-sub">
                {!supported
                  ? status?.error || '当前电脑不支持分享 WiFi'
                  : running
                    ? `${status?.ssid || '系统热点'} · ↓ ${formatRate(traffic?.downSpeed ?? 0)} · ↑ ${formatRate(traffic?.upSpeed ?? 0)}`
                    : status?.ssid
                      ? `预设热点：${status.ssid}`
                      : '将电脑网络广播为无线热点'}
              </p>
            </div>
          </div>

          {supported && (
            <button
              type="button"
              role="switch"
              aria-checked={running}
              aria-label="分享 WiFi 开关"
              className={`switch${running ? ' on' : ''}`}
              disabled={busy || status === null}
              onClick={toggle}
            >
              <span className="switch-knob" />
            </button>
          )}
        </div>

        {shownError && (
          <div className="hotspot-inline-error" role="alert">
            {shownError}
          </div>
        )}

        {onOpenFull && (
          <div className="hotspot-mini-foot">
            <span className="hotspot-mini-hint">
              {status?.dns?.active && status.dns.adBlock
                ? `去广告已拦截 ${status.dns.blockedQueries} 次`
                : status?.proxyBridge?.running
                  ? `代理共享 ${status.proxyBridge.listenAddr}`
                  : '扫码直连 · 设备管控 · 网络增强'}
            </span>
            <button type="button" className="hotspot-link-btn" onClick={onOpenFull}>
              无线中枢 →
            </button>
          </div>
        )}
      </section>
    );
  }

  /* ==================== 独立「分享 WiFi」空间双栏 Bento 工作台 ==================== */
  const ssidBytes = utf8Bytes(trimmedSsid);
  const passChars = Array.from(password).length;
  const passStrength = useMemo(() => evaluatePasswordStrength(password), [password]);
  const traffic = status?.traffic;
  const dns = status?.dns;
  const proxy = status?.proxyBridge;
  const wired = status?.wired;
  const profiles = status?.profiles ?? [];
  const wiredAdapters = status?.wiredAdapters ?? [];
  const slotDots = Math.min(Math.max(maxClients, 1), 8);

  return (
    <div className="ws-page">
      {/* 1. 顶部广播舞台（Broadcast Stage） */}
      <section className={`ws-stage${running ? ' live' : ''}`}>
        <div className="ws-stage-left">
          <div className={`ws-beacon ${busy ? 'busy' : running ? 'live' : ''}`} aria-hidden="true">
            <span className="ws-beacon-ring ws-ring-1" />
            <span className="ws-beacon-ring ws-ring-2" />
            <span className="ws-beacon-core">
              <WifiIcon />
            </span>
          </div>

          <div className="ws-stage-meta">
            <div className="ws-stage-title-row">
              <h2 className="ws-stage-title">
                {busy
                  ? '正在切换无线状态…'
                  : running
                    ? status?.ssid || '无线热点运行中'
                    : '无线共享已待命'}
              </h2>
              <span
                role="status"
                aria-atomic="true"
                className={`tag ${running ? 'tag-ok' : supported ? 'tag-muted' : 'tag-warn'}`}
              >
                {!supported ? '不可用' : running ? (isSelfEngine ? engineLabel : BAND_FULL_LABELS[status?.band || 'auto'] || '广播中') : '未广播'}
              </span>
              {running && !isSelfEngine && natMode === 'winnat' && (
                <span className="tag tag-info">WinNAT 已接管</span>
              )}
              {running && natMode === 'none' && (
                <span className="tag tag-warn">NAT 未就绪</span>
              )}
            </div>

            <div className="ws-stage-sub">
              {!supported ? (
                <span>{status?.error || '当前电脑没有可共享的网络连接'}</span>
              ) : running ? (
                <>
                  <span>来源：{status?.sourceName || '自动'}</span>
                  {status?.gatewayIp && (
                    <>
                      <span className="ws-sep">·</span>
                      <span className="mono">网关 {status.gatewayIp}</span>
                    </>
                  )}
                  {router?.mtu ? (
                    <>
                      <span className="ws-sep">·</span>
                      <span className="mono">MTU {router.mtu}</span>
                    </>
                  ) : null}
                  {router && router.healCount > 0 ? (
                    <>
                      <span className="ws-sep">·</span>
                      <span>自愈 {router.healCount} 次</span>
                    </>
                  ) : null}
                  <span className="ws-sep">·</span>
                  <span className="ws-slot-dots" aria-label={`已连接 ${clients} / ${maxClients} 台设备`}>
                    {Array.from({ length: slotDots }, (_, i) => (
                      <i key={i} className={`ws-dot${i < clients ? ' on' : ''}`} />
                    ))}
                    <span className="ws-slot-text mono">{clients}/{maxClients}</span>
                  </span>
                </>
              ) : (
                <span>选择共享来源与频段后即可广播，支持手机免密扫码接入、单设备管控与局域网代理共享</span>
              )}
            </div>
          </div>
        </div>

        <div className="ws-stage-right">
          {running && (
            <div className="ws-speed-pill" aria-label="热点实时速率">
              <span className="ws-speed-item down mono">↓ {formatRate(traffic?.downSpeed ?? 0)}</span>
              <span className="ws-speed-divider" />
              <span className="ws-speed-item up mono">↑ {formatRate(traffic?.upSpeed ?? 0)}</span>
            </div>
          )}

          {isAdmin ? (
            <span className="ws-priv-pill admin" title="已具备系统管理员权限，全部高阶控制可用">
              <ShieldIcon />
              <span>高阶已解锁</span>
            </span>
          ) : (
            <button
              type="button"
              className="ws-priv-pill"
              disabled={busy}
              onClick={() => void handleElevate()}
              title="当前为普通权限；点击以管理员身份重启，解锁设备禁网、去广告 DNS 与有线共享"
            >
              <ShieldIcon />
              <span>解锁高阶</span>
            </button>
          )}

          <button
            type="button"
            className={running ? 'btn btn-danger btn-lg' : 'btn btn-primary btn-lg'}
            onClick={toggle}
            disabled={busy || !supported || status === null || Boolean(formError)}
          >
            {busy ? '处理中…' : running ? '停止广播' : '开启热点'}
          </button>
        </div>
      </section>

      {elevatingMsg && (
        <div className="alert alert-ok" role="status">
          <div className="alert-body">
            <strong>正在切换管理员实例</strong>
            <span>{elevatingMsg}</span>
          </div>
        </div>
      )}

      {shownError && (
        <div className="alert alert-warn" role="alert">
          <div className="alert-body">
            <strong>无线共享提示</strong>
            <span>{shownError}</span>
          </div>
          {!isAdmin && (
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={busy}
              onClick={() => void handleElevate()}
            >
              以管理员身份重启
            </button>
          )}
          {error && (
            <button type="button" className="btn btn-ghost" onClick={clearError}>
              关闭
            </button>
          )}
        </div>
      )}

      {/* 2. 主体空间双栏 Bento 工作台 */}
      <div className="ws-bento">
        {/* ==================== 左主栏：配置/实时遥测 + 在线设备 ==================== */}
        <div className="ws-col-main">
          {/* 左上：未开启时直接编辑配置；开启后切换为精简遥测与凭证条 */}
          <section className="card ws-panel">
            <div className="card-head">
              <h3 className="card-title">{running ? '当前广播概况' : '无线参数配置'}</h3>
              {running ? (
                <span className="card-note">停止广播后可修改网络名、密码或频段</span>
              ) : (
                <div className="ws-config-head-actions">
                  <button
                    type="button"
                    className="btn-inline btn-inline-accent"
                    disabled={busy || savingConfig || !supported}
                    onClick={handleRandomCredentials}
                    title="同时生成并自动保存随机热点账号与 20 位高熵防破解密码"
                  >
                    一键随机账号密码
                  </button>
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    disabled={busy || savingConfig || !supported || Boolean(formError)}
                    onClick={handleSaveConfig}
                  >
                    {savingConfig ? '保存中…' : savedTip ? '已保存 ✓' : '保存配置'}
                  </button>
                </div>
              )}
            </div>

            {running ? (
              <div className="ws-live-grid">
                <div className="ws-live-tile down">
                  <span className="ws-live-lbl">↓ 客户端下行</span>
                  <strong className="ws-live-val mono">{formatRate(traffic?.downSpeed ?? 0)}</strong>
                  <span className="ws-live-sub mono">累计 {formatBytes(traffic?.bytesRecv ?? 0)}</span>
                </div>
                <div className="ws-live-tile up">
                  <span className="ws-live-lbl">↑ 客户端上行</span>
                  <strong className="ws-live-val mono">{formatRate(traffic?.upSpeed ?? 0)}</strong>
                  <span className="ws-live-sub mono">累计 {formatBytes(traffic?.bytesSent ?? 0)}</span>
                </div>
                <div className="ws-live-tile neutral">
                  <span className="ws-live-lbl">自研路由 v2 引擎</span>
                  <strong className="ws-live-val mono">
                    {router && router.dnsAvgLatencyMs > 0
                      ? `DNS ${router.dnsAvgLatencyMs < 1 ? '<1' : router.dnsAvgLatencyMs.toFixed(1)} ms`
                      : router?.dnsDoTActive
                        ? 'DoT 加密就绪'
                        : '健康运行'}
                  </strong>
                  <span className="ws-live-sub">
                    {[
                      router?.dnsCacheHits ? `缓存命中 ${router.dnsCacheHits}` : null,
                      security.encryptedDns ? 'DoT 加密' : null,
                      security.hostShield ? '主机防护' : null,
                      security.guestIsolation ? '访客隔离' : null,
                      dns?.active && dns.adBlock ? `拦截 ${dns.blockedQueries} 广告` : null,
                    ]
                      .filter(Boolean)
                      .join(' · ') || '智能竞速 DNS · 自适应 MTU · 自愈守护'}
                  </span>
                </div>
              </div>
            ) : (
              <div className="ws-config-stack">
                <div className="ws-config-row">
                  <label className="field">
                    <span className="field-label-row">
                      <span className="field-label">共享来源网络</span>
                      <span className="field-counter">{profiles.length} 个可用</span>
                    </span>
                    <select
                      className="select"
                      value={sourceId}
                      disabled={busy || !supported}
                      onChange={(e) => setSourceId(e.target.value)}
                    >
                      <option value="">自动</option>
                      {profiles.map((p) => (
                        <option key={p.id} value={p.id} disabled={!p.sharable}>
                          {`[${PROFILE_TYPE_LABELS[p.type] || p.type}] ${p.name}${p.adapterName && p.adapterName !== p.name ? ` · ${p.adapterName}` : ''}${!p.sharable ? '（受限）' : ''}`}
                        </option>
                      ))}
                    </select>
                  </label>

                  <div className="field">
                    <span className="field-label-row">
                      <span className="field-label">发射频段</span>
                      <span className="field-counter">{BAND_FULL_LABELS[band || 'auto'] || '自动'}</span>
                    </span>
                    <div className="ws-seg" role="radiogroup" aria-label="发射频段">
                      {(['auto', '2.4', '5', '6'] as const).map((b) => {
                        const avail = supportedBands.includes(b);
                        const active = (band || 'auto') === b;
                        return (
                          <button
                            key={b}
                            type="button"
                            role="radio"
                            aria-checked={active}
                            className={`ws-seg-btn${active ? ' active' : ''}`}
                            disabled={busy || !supported || !avail}
                            onClick={() => setBand(b)}
                            title={avail ? BAND_FULL_LABELS[b] : '无线网卡不支持此频段'}
                          >
                            {BAND_LABELS[b]}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                </div>

                <div className="ws-config-row">
                  <label className="field">
                    <span className="field-label-row">
                      <span className="field-label">热点名称 (SSID)</span>
                      <span className="ws-pass-meta">
                        <button
                          type="button"
                          className="btn-inline btn-inline-accent"
                          disabled={busy || !supported}
                          onClick={handleRandomSsid}
                          title="生成随机热点账号（不暴露电脑名）"
                        >
                          随机账号
                        </button>
                        <span className={`field-counter mono${ssidBytes > SSID_MAX_BYTES ? ' bad' : ''}`}>
                          {ssidBytes}/{SSID_MAX_BYTES} B
                        </span>
                      </span>
                    </span>
                    <input
                      type="text"
                      className="input"
                      placeholder={status?.ssid ? `留空沿用：${status.ssid}` : '输入中文、英文、Emoji 或点击随机账号'}
                      value={ssid}
                      disabled={busy || !supported}
                      onChange={(e) => setSsid(e.target.value)}
                    />
                    <div className="ws-emoji-row">
                      {QUICK_EMOJIS.map((em) => (
                        <button
                          key={em}
                          type="button"
                          className="ws-emoji"
                          disabled={busy || !supported}
                          onClick={() => appendEmoji(em)}
                          title={`添加 ${em}`}
                        >
                          {em}
                        </button>
                      ))}
                    </div>
                  </label>

                  <label className="field">
                    <span className="field-label-row">
                      <span className="field-label">连接密码</span>
                      <span className="ws-pass-meta">
                        <button
                          type="button"
                          className="btn-inline btn-inline-accent"
                          disabled={busy || !supported}
                          onClick={handleRandomPassword}
                          title="生成 20 位含大小写、数字与符号的高熵防破解密码"
                        >
                          随机防破解密码
                        </button>
                        <span
                          className={`field-counter mono${
                            passChars > 0 && (passChars < PASSWORD_MIN || passChars > PASSWORD_MAX) ? ' bad' : ''
                          }`}
                        >
                          {passChars}/{PASSWORD_MAX}
                        </span>
                      </span>
                    </span>
                    <div className="input-wrap">
                      <input
                        type={reveal ? 'text' : 'password'}
                        className="input input-with-btn"
                        placeholder={status?.passphrase ? '留空沿用系统密码' : '8 至 63 位字符，推荐随机防破解密码'}
                        value={password}
                        disabled={busy || !supported}
                        onChange={(e) => setPassword(e.target.value)}
                      />
                      <button
                        type="button"
                        className="input-eye"
                        onClick={() => setReveal((v) => !v)}
                        aria-label={reveal ? '隐藏密码' : '显示密码'}
                      >
                        <EyeIcon open={reveal} />
                      </button>
                    </div>
                    <div className="ws-pass-foot">
                      {passStrength ? (
                        <span className={`ws-strength ${passStrength.level}`}>
                          {passStrength.label} · {passStrength.bits} bit
                        </span>
                      ) : (
                        <span className="field-hint">仅写入内存/系统热点配置，不额外明文落盘</span>
                      )}
                    </div>
                  </label>
                </div>
              </div>
            )}
          </section>

          {/* 左下：已接入设备实时管控列表 */}
          <section className="card ws-panel ws-clients-card">
            <div className="card-head">
              <div className="ws-head-left">
                <h3 className="card-title">已接入设备</h3>
                <span className={`tag ${clients > 0 ? 'tag-ok' : 'tag-muted'}`}>
                  {clients} / {maxClients} 台
                </span>
              </div>
              <span className="card-note">
                {isAdmin ? '支持按设备实时暂停 / 恢复上网' : '显示在线设备信息；解锁高阶后可单设备禁网'}
              </span>
            </div>

            {!running ? (
              <div className="ws-empty">
                <p className="ws-empty-title">开启热点后，接入设备会实时出现在这里</p>
                <p className="ws-empty-sub">自动识别设备名称、局域网 IP、MAC 地址与硬件厂商</p>
              </div>
            ) : clientList.length === 0 ? (
              <div className="ws-empty">
                <p className="ws-empty-title">等待设备连入…</p>
                <p className="ws-empty-sub">用手机相机扫描右侧「Wi-Fi 通行证」二维码即可一键连接</p>
              </div>
            ) : (
              <div className="ws-client-list">
                {clientList.map((c) => {
                  const kind = clientKind(c);
                  return (
                    <div key={c.mac || c.ip} className={`ws-client-item${c.blocked ? ' blocked' : ''}`}>
                      <span className={`ws-client-avatar ${c.blocked ? 'blocked' : ''}`}>
                        <DeviceKindIcon kind={kind} />
                      </span>

                      <div className="ws-client-body">
                        <div className="ws-client-top">
                          <span className="ws-client-name">{c.hostName || c.vendor || '未知设备'}</span>
                          {c.vendor && <span className="ws-vendor-chip">{c.vendor}</span>}
                          {c.blocked && <span className="tag tag-warn">已禁网</span>}
                        </div>
                        <div className="ws-client-sub mono">
                          <span>{c.ip || 'DHCP 分配中…'}</span>
                          <span className="ws-sep">·</span>
                          <span>{c.mac}</span>
                        </div>
                      </div>

                      <div className="ws-client-ctrl">
                        {isAdmin ? (
                          <button
                            type="button"
                            className={`ws-access-btn${c.blocked ? ' blocked' : ''}`}
                            disabled={busy || !c.ip}
                            onClick={() => void setClientBlocked(c.mac, c.ip, !c.blocked)}
                          >
                            {c.blocked ? '恢复上网' : '禁止上网'}
                          </button>
                        ) : (
                          <button
                            type="button"
                            className="ws-access-btn ghost"
                            disabled={busy}
                            onClick={() => void handleElevate()}
                          >
                            提权管控
                          </button>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </section>
        </div>

        {/* ==================== 右辅栏：常驻 Wi-Fi 扫码通行证 + 3 条可折叠增强抽屉 ==================== */}
        <div className="ws-col-side">
          {/* 右上：Wi-Fi 访客通行证（扫码即连，无需切 Tab） */}
          <section className={`card ws-pass-card${running ? ' live' : ''}`}>
            <div className="ws-pass-head">
              <div>
                <span className="ws-pass-eyebrow">WI-FI PASS</span>
                <h3 className="ws-pass-ssid" title={activeSsid}>
                  {activeSsid || '未设置名称'}
                </h3>
              </div>
              <button
                type="button"
                className="btn-inline btn-inline-accent"
                disabled={!activeSsid}
                onClick={copyShareBundle}
              >
                {copiedKey === 'bundle' ? '已复制分享文本' : '复制凭证'}
              </button>
            </div>

            <div className="ws-pass-qr">
              <WifiQrCode ssid={activeSsid} password={activePass} size={174} />
            </div>

            <div className="ws-pass-creds">
              <div className="ws-pass-row">
                <span className="ws-pass-lbl">密码</span>
                <div className="ws-pass-val-box">
                  <span className="ws-pass-val mono">
                    {activePass ? (passReveal ? activePass : '••••••••') : '未读取'}
                  </span>
                  {activePass && (
                    <>
                      <button
                        type="button"
                        className="icon-btn"
                        onClick={() => setPassReveal((v) => !v)}
                        aria-label={passReveal ? '隐藏密码' : '显示密码'}
                      >
                        <EyeIcon open={passReveal} />
                      </button>
                      <button
                        type="button"
                        className="icon-btn"
                        onClick={() => copyText('pass', activePass)}
                        aria-label="复制密码"
                      >
                        <CopyIcon copied={copiedKey === 'pass'} />
                      </button>
                    </>
                  )}
                </div>
              </div>
              <p className="ws-pass-tip">
                {running ? '打开手机相机对准上方二维码即可连网' : '开启热点后扫码免输密码加入'}
              </p>
            </div>
          </section>

          {/* 右下：网络增强模块（紧凑手风琴，点击展开配置） */}
          <section className="card ws-modules-card">
            <div className="card-head">
              <h3 className="card-title">网络增强</h3>
              <span className="card-note">按需展开配置</span>
            </div>

            <div className="ws-modules">
              {/* 模块 0：现代零信任安全防护与加密 DNS（v2 引擎） */}
              <div
                className={`ws-mod${openDrawer === 'security' ? ' open' : ''}${
                  security.hostShield || security.guestIsolation || security.encryptedDns ? ' active' : ''
                }`}
              >
                <button
                  type="button"
                  className="ws-mod-head"
                  aria-expanded={openDrawer === 'security'}
                  onClick={() => toggleDrawer('security')}
                >
                  <span
                    className={`ws-mod-icon${
                      security.hostShield || security.guestIsolation || security.encryptedDns ? ' on' : ''
                    }`}
                  >
                    <ShieldIcon />
                  </span>
                  <span className="ws-mod-text">
                    <span className="ws-mod-title">安全防护与加密加速</span>
                    <span className="ws-mod-desc">
                      {[
                        security.hostShield ? '主机防护' : null,
                        security.guestIsolation ? '访客隔离' : null,
                        security.encryptedDns ? 'DoT 加密' : null,
                        security.rebindingDefense ? '防重绑定' : null,
                      ]
                        .filter(Boolean)
                        .join(' · ') || '全部已关闭'}
                    </span>
                  </span>
                  <span
                    className={`ws-mod-dot${
                      security.hostShield || security.guestIsolation || security.encryptedDns ? ' on' : ''
                    }`}
                  />
                  <ChevronIcon open={openDrawer === 'security'} />
                </button>

                {openDrawer === 'security' && (
                  <div className="ws-mod-body">
                    <label className="ws-check">
                      <input
                        type="checkbox"
                        checked={security.hostShield}
                        disabled={busy}
                        onChange={(e) =>
                          void configureSecurity({ ...security, hostShield: e.target.checked })
                        }
                      />
                      <span>主机高危端口防护（阻断热点设备访问本机 SMB/RDP/WinRM）</span>
                    </label>
                    <label className="ws-check">
                      <input
                        type="checkbox"
                        checked={security.guestIsolation}
                        disabled={busy}
                        onChange={(e) =>
                          void configureSecurity({ ...security, guestIsolation: e.target.checked })
                        }
                      />
                      <span>访客隔离模式（禁止热点设备探测本机其他服务端口）</span>
                    </label>
                    <label className="ws-check">
                      <input
                        type="checkbox"
                        checked={security.encryptedDns}
                        disabled={busy}
                        onChange={(e) =>
                          void configureSecurity({ ...security, encryptedDns: e.target.checked })
                        }
                      />
                      <span>上游 DNS-over-TLS 加密 + 120ms 并发竞速与本地缓存</span>
                    </label>
                    <label className="ws-check">
                      <input
                        type="checkbox"
                        checked={security.rebindingDefense}
                        disabled={busy}
                        onChange={(e) =>
                          void configureSecurity({ ...security, rebindingDefense: e.target.checked })
                        }
                      />
                      <span>防 DNS 重绑定攻击（拦截公网域名解析出私网/回环 IP）</span>
                    </label>
                    {router && (
                      <div className="ws-mini-stat">
                        <span>缓存命中 <strong className="mono">{router.dnsCacheHits}</strong></span>
                        <span>重绑定拦截 <strong className="mono">{router.rebindingBlocked}</strong></span>
                      </div>
                    )}
                  </div>
                )}
              </div>

              {/* 模块 1：广告拦截与 DNS */}
              <div className={`ws-mod${openDrawer === 'dns' ? ' open' : ''}${dns?.active ? ' active' : ''}`}>
                <button
                  type="button"
                  className="ws-mod-head"
                  aria-expanded={openDrawer === 'dns'}
                  onClick={() => toggleDrawer('dns')}
                >
                  <span className={`ws-mod-icon${dns?.active ? ' on' : ''}`}>
                    <ShieldIcon />
                  </span>
                  <span className="ws-mod-text">
                    <span className="ws-mod-title">去广告与自定义 DNS</span>
                    <span className="ws-mod-desc">
                      {dns?.active
                        ? dns.adBlock
                          ? `已拦截 ${dns.blockedQueries} 次 · ${dns.upstream || '过滤中'}`
                          : `DNS 已切至 ${dns.upstream}`
                        : '全网过滤 App 广告域名与自定义解析'}
                    </span>
                  </span>
                  <span className={`ws-mod-dot${dns?.active ? ' on' : ''}`} />
                  <ChevronIcon open={openDrawer === 'dns'} />
                </button>

                {openDrawer === 'dns' && (
                  <div className="ws-mod-body">
                    {!isAdmin && !isSelfEngine && (
                      <div className="ws-admin-inline">
                        <span>需要管理员权限修改网卡 DNS</span>
                        <button type="button" className="btn-inline btn-inline-accent" onClick={() => void handleElevate()}>
                          立即提权
                        </button>
                      </div>
                    )}

                    <div className="ws-preset-grid">
                      {DNS_PRESETS.map((p) => (
                        <button
                          key={p.id}
                          type="button"
                          className={`ws-preset-chip${dnsPreset === p.id ? ' active' : ''}`}
                          disabled={busy}
                          onClick={() => setDnsPreset(p.id)}
                        >
                          <span>{p.name}</span>
                          <small className="mono">{p.ip}</small>
                        </button>
                      ))}
                    </div>

                    {dnsPreset === 'custom' && (
                      <input
                        type="text"
                        className="input mono"
                        placeholder="输入 IPv4，如 223.5.5.5, 119.29.29.29"
                        value={dnsCustom}
                        disabled={busy}
                        onChange={(e) => setDnsCustom(e.target.value)}
                      />
                    )}

                    <label className="ws-check">
                      <input
                        type="checkbox"
                        checked={dnsAdBlock}
                        disabled={busy}
                        onChange={(e) => setDnsAdBlock(e.target.checked)}
                      />
                      <span>同时拦截常见 App 与网页广告域名</span>
                    </label>

                    {dns?.active && dns.adBlock && (
                      <div className="ws-mini-stat">
                        <span>已拦截 <strong>{dns.blockedQueries}</strong> 次</span>
                        <span>总查询 <strong className="mono">{dns.totalQueries}</strong></span>
                      </div>
                    )}

                    {dns?.error && <div className="hotspot-inline-error">{dns.error}</div>}

                    <div className="ws-mod-actions">
                      <button
                        type="button"
                        className="btn btn-primary btn-sm"
                        disabled={busy || (!isAdmin && !(running && isSelfEngine))}
                        onClick={() =>
                          void configureDNS({
                            enabled: true,
                            preset: dnsPreset,
                            customDns: dnsCustom.trim(),
                            adBlock: dnsAdBlock,
                          })
                        }
                      >
                        {dns?.active ? '更新配置' : '立即启用'}
                      </button>
                      {dns?.active && (
                        <button
                          type="button"
                          className="btn btn-ghost btn-sm"
                          disabled={busy}
                          onClick={() => void configureDNS({ enabled: false, preset: 'system', adBlock: false })}
                        >
                          恢复自动
                        </button>
                      )}
                    </div>
                  </div>
                )}
              </div>

              {/* 模块 2：本机代理桥接 */}
              <div className={`ws-mod${openDrawer === 'proxy' ? ' open' : ''}${proxy?.running ? ' active' : ''}`}>
                <button
                  type="button"
                  className="ws-mod-head"
                  aria-expanded={openDrawer === 'proxy'}
                  onClick={() => toggleDrawer('proxy')}
                >
                  <span className={`ws-mod-icon${proxy?.running ? ' on' : ''}`}>
                    <ProxyIcon />
                  </span>
                  <span className="ws-mod-text">
                    <span className="ws-mod-title">本机代理桥接</span>
                    <span className="ws-mod-desc">
                      {proxy?.running
                        ? `${proxy.listenAddr} → ${proxy.upstream}`
                        : '将本机 Clash 等代理通过局域网与 PAC 共享'}
                    </span>
                  </span>
                  <span className={`ws-mod-dot${proxy?.running ? ' on' : ''}`} />
                  <ChevronIcon open={openDrawer === 'proxy'} />
                </button>

                {openDrawer === 'proxy' && (
                  <div className="ws-mod-body">
                    <div className="ws-inline-fields">
                      <label className="field">
                        <span className="field-label">监听端口</span>
                        <input
                          type="number"
                          className="input mono"
                          min={1024}
                          max={65535}
                          value={proxyPort}
                          disabled={busy || proxy?.running}
                          onChange={(e) => setProxyPort(e.target.value)}
                        />
                      </label>
                      <label className="field">
                        <span className="field-label">上游代理</span>
                        <input
                          type="text"
                          className="input mono"
                          placeholder="留空自动探测"
                          value={proxyUpstream}
                          disabled={busy || proxy?.running}
                          onChange={(e) => setProxyUpstream(e.target.value)}
                        />
                      </label>
                    </div>

                    {proxy?.running && (
                      <div className="ws-copy-box">
                        <div className="ws-copy-line">
                          <span>代理</span>
                          <code className="mono">{proxy.listenAddr}</code>
                          <button
                            type="button"
                            className="btn-inline btn-inline-accent"
                            onClick={() => copyText('proxy-addr', proxy.listenAddr)}
                          >
                            {copiedKey === 'proxy-addr' ? '已复制' : '复制'}
                          </button>
                        </div>
                        <div className="ws-copy-line">
                          <span>PAC</span>
                          <code className="mono">{proxy.pacUrl}</code>
                          <button
                            type="button"
                            className="btn-inline btn-inline-accent"
                            onClick={() => copyText('proxy-pac', proxy.pacUrl)}
                          >
                            {copiedKey === 'proxy-pac' ? '已复制' : '复制'}
                          </button>
                        </div>
                      </div>
                    )}

                    {proxy?.error && <div className="hotspot-inline-error">{proxy.error}</div>}

                    <div className="ws-mod-actions">
                      {proxy?.running ? (
                        <button
                          type="button"
                          className="btn btn-danger btn-sm"
                          disabled={busy}
                          onClick={() => void configureProxy({ enabled: false })}
                        >
                          关闭桥接
                        </button>
                      ) : (
                        <button
                          type="button"
                          className="btn btn-primary btn-sm"
                          disabled={busy}
                          onClick={() =>
                            void configureProxy({
                              enabled: true,
                              port: Number(proxyPort) || 7899,
                              upstream: proxyUpstream.trim(),
                            })
                          }
                        >
                          开启代理桥接
                        </button>
                      )}
                    </div>
                  </div>
                )}
              </div>

              {/* 模块 3：有线网口共享 */}
              <div className={`ws-mod${openDrawer === 'wired' ? ' open' : ''}${wired?.running ? ' active' : ''}`}>
                <button
                  type="button"
                  className="ws-mod-head"
                  aria-expanded={openDrawer === 'wired'}
                  onClick={() => toggleDrawer('wired')}
                >
                  <span className={`ws-mod-icon${wired?.running ? ' on' : ''}`}>
                    <EthernetIcon />
                  </span>
                  <span className="ws-mod-text">
                    <span className="ws-mod-title">有线网口共享</span>
                    <span className="ws-mod-desc">
                      {wired?.running
                        ? `${wired.publicName || '来源'} → ${wired.privateName || '有线口'}`
                        : '将 Wi-Fi 等网络经电脑物理网口输出'}
                    </span>
                  </span>
                  <span className={`ws-mod-dot${wired?.running ? ' on' : ''}`} />
                  <ChevronIcon open={openDrawer === 'wired'} />
                </button>

                {openDrawer === 'wired' && (
                  <div className="ws-mod-body">
                    {!isAdmin && (
                      <div className="ws-admin-inline">
                        <span>需要管理员权限配置系统 ICS 共享</span>
                        <button type="button" className="btn-inline btn-inline-accent" onClick={() => void handleElevate()}>
                          立即提权
                        </button>
                      </div>
                    )}

                    <label className="field">
                      <span className="field-label">联网来源（公网侧）</span>
                      <select
                        className="select"
                        value={wiredPublic}
                        disabled={busy || wired?.running}
                        onChange={(e) => setWiredPublic(e.target.value)}
                      >
                        <option value="">选择来源网卡…</option>
                        {wiredAdapters.map((a) => (
                          <option key={a.guid} value={a.guid}>
                            {`${a.name}${a.connected ? ' · 已连接' : ''}`}
                          </option>
                        ))}
                      </select>
                    </label>

                    <label className="field">
                      <span className="field-label">输出网口（私网侧）</span>
                      <select
                        className="select"
                        value={wiredPrivate}
                        disabled={busy || wired?.running}
                        onChange={(e) => setWiredPrivate(e.target.value)}
                      >
                        <option value="">选择输出有线网口…</option>
                        {wiredAdapters
                          .filter((a) => a.guid !== wiredPublic)
                          .map((a) => (
                            <option key={a.guid} value={a.guid}>
                              {a.name}
                            </option>
                          ))}
                      </select>
                    </label>

                    {wired?.error && <div className="hotspot-inline-error">{wired.error}</div>}

                    <div className="ws-mod-actions">
                      {wired?.running ? (
                        <button
                          type="button"
                          className="btn btn-danger btn-sm"
                          disabled={busy || !isAdmin}
                          onClick={() => void stopWired()}
                        >
                          停止共享
                        </button>
                      ) : (
                        <button
                          type="button"
                          className="btn btn-primary btn-sm"
                          disabled={busy || !isAdmin || !wiredPublic || !wiredPrivate}
                          onClick={() => void startWired(wiredPublic, wiredPrivate)}
                        >
                          开启有线共享
                        </button>
                      )}
                    </div>
                  </div>
                )}
              </div>
            </div>
          </section>
        </div>
      </div>
    </div>
  );
});
