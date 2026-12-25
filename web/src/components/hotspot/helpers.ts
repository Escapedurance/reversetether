import type { HotspotClient } from '../../types';

export const SSID_MAX_BYTES = 32;
export const PASSWORD_MIN = 8;
export const PASSWORD_MAX = 63;

export type DrawerKey = 'security' | 'dns' | 'proxy' | 'wired' | null;

export const BAND_LABELS: Record<string, string> = {
  auto: '自动',
  '2.4': '2.4G',
  '5': '5G',
  '6': '6G',
};

export const BAND_FULL_LABELS: Record<string, string> = {
  auto: '自动频段',
  '2.4': '2.4 GHz',
  '5': '5 GHz',
  '6': '6 GHz',
};

export const PROFILE_TYPE_LABELS: Record<string, string> = {
  ethernet: '有线',
  wifi: 'Wi-Fi',
  vpn: 'VPN',
  cellular: '蜂窝',
  other: '网络',
};

export const DNS_PRESETS = [
  { id: 'system', name: '自动', ip: '跟随系统' },
  { id: 'alidns', name: '阿里 DNS', ip: '223.5.5.5' },
  { id: 'cloudflare', name: 'Cloudflare', ip: '1.1.1.1' },
  { id: 'cloudflare_family', name: '家庭安全', ip: '1.1.1.3' },
  { id: 'quad9', name: 'Quad9 安全', ip: '9.9.9.9' },
  { id: 'google', name: 'Google', ip: '8.8.8.8' },
  { id: 'custom', name: '自定义', ip: 'IPv4' },
];

export const QUICK_EMOJIS = ['🚀', '⚡', '☕', '🎮', '📶'];

export function utf8Bytes(s: string): number {
  return new TextEncoder().encode(s).length;
}

export function validate(ssid: string, password: string): string {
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

export function generateRandomSSID(): string {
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
export function generateStrongPassword(length = 20): string {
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

export function evaluatePasswordStrength(pass: string): {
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

export function clientKind(c: HotspotClient): 'phone' | 'console' | 'pc' {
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
