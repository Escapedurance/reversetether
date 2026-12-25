import { formatBytes, formatRate } from '../../format';
import type {
  DNSProtectionStatus,
  HotspotStatus,
  HotspotTraffic,
  RouterSecurityConfig,
  RouterTelemetry,
  ShareProfile,
} from '../../types';
import {
  BAND_FULL_LABELS,
  BAND_LABELS,
  evaluatePasswordStrength,
  PASSWORD_MAX,
  PASSWORD_MIN,
  PROFILE_TYPE_LABELS,
  QUICK_EMOJIS,
  SSID_MAX_BYTES,
} from './helpers';
import { EyeIcon } from './icons';

interface HotspotConfigPanelProps {
  status: HotspotStatus | null;
  running: boolean;
  supported: boolean;
  busy: boolean;
  savingConfig: boolean;
  savedTip: boolean;
  formError: string;
  traffic: HotspotTraffic | undefined;
  router: RouterTelemetry | undefined;
  security: RouterSecurityConfig;
  dns: DNSProtectionStatus | undefined;
  profiles: ShareProfile[];
  supportedBands: string[];
  sourceId: string;
  setSourceId: (v: string) => void;
  band: string;
  setBand: (v: string) => void;
  ssid: string;
  setSsid: (v: string) => void;
  ssidBytes: number;
  password: string;
  setPassword: (v: string) => void;
  passChars: number;
  passStrength: ReturnType<typeof evaluatePasswordStrength>;
  reveal: boolean;
  setReveal: (fn: (v: boolean) => boolean) => void;
  onSaveConfig: () => void;
  onRandomCredentials: () => void;
  onRandomSsid: () => void;
  onRandomPassword: () => void;
  onAppendEmoji: (emoji: string) => void;
}

export function HotspotConfigPanel({
  status,
  running,
  supported,
  busy,
  savingConfig,
  savedTip,
  formError,
  traffic,
  router,
  security,
  dns,
  profiles,
  supportedBands,
  sourceId,
  setSourceId,
  band,
  setBand,
  ssid,
  setSsid,
  ssidBytes,
  password,
  setPassword,
  passChars,
  passStrength,
  reveal,
  setReveal,
  onSaveConfig,
  onRandomCredentials,
  onRandomSsid,
  onRandomPassword,
  onAppendEmoji,
}: HotspotConfigPanelProps) {
  return (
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
              onClick={onRandomCredentials}
              title="同时生成并自动保存随机热点账号与 20 位高熵防破解密码"
            >
              一键随机账号密码
            </button>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={busy || savingConfig || !supported || Boolean(formError)}
              onClick={onSaveConfig}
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
                    onClick={onRandomSsid}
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
                    onClick={() => onAppendEmoji(em)}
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
                    onClick={onRandomPassword}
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
  );
}
