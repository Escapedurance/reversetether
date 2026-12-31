import test from 'node:test';
import assert from 'node:assert/strict';
import { formatBytes, formatClock, formatDateTime, formatDuration, formatRate } from '../src/format';
import {
  clientKind,
  evaluatePasswordStrength,
  generateRandomSSID,
  generateStrongPassword,
  PASSWORD_MAX,
  PASSWORD_MIN,
  SSID_MAX_BYTES,
  utf8Bytes,
  validate,
} from '../src/components/hotspot/helpers';
import { buildWifiQrPayload, encodeQR } from '../src/utils/qrcode';
import { buildAgentMcpPrompt } from '../src/utils/agentPrompt';
import { diagnoseErrorTip } from '../src/utils/errorTips';
import {
  applyAddDomainRules,
  normalizeDomainRule,
  parseDomainRules,
  removeDomainRule,
  toggleRuleDirection,
} from '../src/utils/routingRules';

test('formatBytes handles zero, invalid, and unit boundaries', () => {
  assert.equal(formatBytes(0), '0 B');
  assert.equal(formatBytes(-5), '0 B');
  assert.equal(formatBytes(Number.NaN), '0 B');
  assert.equal(formatBytes(512), '512 B');
  assert.equal(formatBytes(1024), '1.00 KiB');
  assert.equal(formatBytes(15 * 1024), '15.0 KiB');
  assert.equal(formatBytes(120 * 1024), '120 KiB');
  assert.equal(formatBytes(1024 * 1024 * 2.5), '2.50 MiB');
  assert.equal(formatBytes(1024 ** 3), '1.00 GiB');
});

test('formatRate formats speeds and clamps invalid values', () => {
  assert.equal(formatRate(0), '0 B/s');
  assert.equal(formatRate(-1), '0 B/s');
  assert.equal(formatRate(2048), '2.00 KiB/s');
});

test('formatDuration formats seconds, minutes, and hours', () => {
  assert.equal(formatDuration(0), '00s');
  assert.equal(formatDuration(-10), '00s');
  assert.equal(formatDuration(9), '09s');
  assert.equal(formatDuration(125), '2m05s');
  assert.equal(formatDuration(3661), '1h01m01s');
});

test('formatClock and formatDateTime handle empty and invalid inputs', () => {
  assert.equal(formatClock(''), '--:--:--');
  assert.equal(formatClock('invalid-date'), 'invalid-date');
  assert.equal(formatDateTime(''), '--');
  assert.equal(formatDateTime('not-a-date'), 'not-a-date');
  assert.match(formatClock('2026-12-25T10:20:30Z'), /^\d{2}:\d{2}:\d{2}$/);
  assert.match(formatDateTime('2026-12-25T10:20:30Z'), /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/);
});

test('hotspot helpers validate SSID UTF-8 bytes and password length', () => {
  assert.equal(utf8Bytes('abc'), 3);
  assert.equal(utf8Bytes('热点'), 6);
  assert.equal(validate('', ''), '');
  assert.equal(validate('MyWiFi', '12345678'), '');
  assert.notEqual(validate('', '12345678'), '');
  assert.notEqual(validate('a'.repeat(SSID_MAX_BYTES + 1), '12345678'), '');
  assert.notEqual(validate('MyWiFi', '1234567'), '');
  assert.notEqual(validate('MyWiFi', 'a'.repeat(PASSWORD_MAX + 1)), '');
});

test('generateRandomSSID and generateStrongPassword satisfy constraints', () => {
  const ssid = generateRandomSSID();
  assert.ok(utf8Bytes(ssid) >= 1 && utf8Bytes(ssid) <= SSID_MAX_BYTES);
  assert.match(ssid, /^[A-Za-z]+-[A-Z2-9]{6}$/);

  const pass = generateStrongPassword(20);
  assert.equal(Array.from(pass).length, 20);
  assert.ok(Array.from(pass).length >= PASSWORD_MIN && Array.from(pass).length <= PASSWORD_MAX);
  assert.match(pass, /[A-Z]/);
  assert.match(pass, /[a-z]/);
  assert.match(pass, /[0-9]/);
  assert.match(pass, /[^A-Za-z0-9]/);

  const strength = evaluatePasswordStrength(pass);
  assert.ok(strength !== null);
  assert.equal(strength.level, 'fortress');
  assert.equal(evaluatePasswordStrength(''), null);
  assert.equal(evaluatePasswordStrength('12345')?.level, 'weak');
});

test('clientKind classifies phone, console, and pc clients', () => {
  assert.equal(clientKind({ mac: '', ip: '', hostName: 'Switch', vendor: 'Nintendo', blocked: false }), 'console');
  assert.equal(clientKind({ mac: '', ip: '', hostName: 'Redmi-K80', vendor: 'Xiaomi', blocked: false }), 'phone');
  assert.equal(clientKind({ mac: '', ip: '', hostName: 'ThinkPad', vendor: 'Intel', blocked: false }), 'pc');
});

test('buildWifiQrPayload escapes special characters and handles open networks', () => {
  assert.equal(buildWifiQrPayload('HomeWiFi', ''), 'WIFI:T:nopass;S:HomeWiFi;;');
  assert.equal(
    buildWifiQrPayload('My;Wi:Fi\\1', 'p"a,s;s'),
    'WIFI:T:WPA;S:My\\;Wi\\:Fi\\\\1;P:p\\"a\\,s\\;s;;',
  );
});

test('encodeQR produces valid square matrix with finder patterns', () => {
  const payload = buildWifiQrPayload('TestAP-1234', 'StrongPass!2026');
  const qr = encodeQR(payload);
  assert.ok(qr.size >= 21 && (qr.size - 17) % 4 === 0);
  assert.equal(qr.modules.length, qr.size);
  for (const row of qr.modules) {
    assert.equal(row.length, qr.size);
  }
  // Top-left 7x7 finder pattern outer border should be dark
  for (let i = 0; i < 7; i++) {
    assert.equal(qr.modules[0][i], true);
    assert.equal(qr.modules[6][i], true);
    assert.equal(qr.modules[i][0], true);
    assert.equal(qr.modules[i][6], true);
  }
});

test('buildAgentMcpPrompt includes normalized origin and key endpoints', () => {
  const prompt = buildAgentMcpPrompt('http://127.0.0.1:8787///');
  assert.match(prompt, /http:\/\/127\.0\.0\.1:8787\/api\/state/);
  assert.doesNotMatch(prompt, /8787\/\/api/);
  assert.match(prompt, /X-RVT-Token/);
  assert.match(prompt, /MCP/);
});

test('diagnoseErrorTip matches common ROM and ADB connection errors', () => {
  assert.equal(diagnoseErrorTip(''), null);
  assert.equal(diagnoseErrorTip('everything ok'), null);

  const restricted = diagnoseErrorTip('Failure [INSTALL_FAILED_USER_RESTRICTED: Install canceled by user]');
  assert.ok(restricted !== null);
  assert.match(restricted.title, /USB 自动安装/);
  assert.ok(restricted.steps.length >= 2);

  const unauth = diagnoseErrorTip('error: device unauthorized');
  assert.ok(unauth !== null);
  assert.match(unauth.title, /USB 调试/);

  const offline = diagnoseErrorTip('adb: device offline');
  assert.ok(offline !== null);
  assert.match(offline.title, /离线/);

  const vpn = diagnoseErrorTip('VPN permission denied by user');
  assert.ok(vpn !== null);
  assert.match(vpn.title, /VPN/);
});

test('routingRules normalizes, deduplicates, adds, switches, and removes domain rules', () => {
  assert.equal(normalizeDomainRule('https://OpenAI.com/v1/chat?a=1'), 'openai.com');
  assert.equal(normalizeDomainRule('*.GitHub.com:443'), 'github.com');
  assert.equal(normalizeDomainRule('invalid_no_dot'), '');

  assert.deepEqual(
    parseDomainRules('openai.com, https://github.com/org\nOPENAI.COM；bad'),
    ['openai.com', 'github.com'],
  );

  const added = applyAddDomainRules('openai.com, qq.com', '', 'https://openai.com, claude.ai', 'proxy');
  assert.equal(added.directDomains, 'qq.com');
  assert.equal(added.proxyDomains, 'openai.com, claude.ai');
  assert.equal(added.added, 2);

  const switched = toggleRuleDirection(added.directDomains, added.proxyDomains, 'claude.ai', 'proxy');
  assert.equal(switched.directDomains, 'qq.com, claude.ai');
  assert.equal(switched.proxyDomains, 'openai.com');

  assert.equal(removeDomainRule(switched.directDomains, 'qq.com'), 'claude.ai');
});
