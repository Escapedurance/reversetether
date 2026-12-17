import { memo, useEffect, useState } from 'react';
import type { HotspotBackend } from '../hooks/useHotspot';

const SSID_MAX_BYTES = 32;
const PASSWORD_MIN = 8;
const PASSWORD_MAX = 63;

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

interface Props {
  hotspot: HotspotBackend;
  compact?: boolean;
  onOpenFull?: () => void;
}

export const HotspotCard = memo(function HotspotCard({ hotspot, compact = false, onOpenFull }: Props) {
  const { status, busy, error, start, stop } = hotspot;
  const [ssid, setSsid] = useState('');
  const [password, setPassword] = useState('');
  const [reveal, setReveal] = useState(false);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (!copied) return;
    const t = window.setTimeout(() => setCopied(false), 1800);
    return () => window.clearTimeout(t);
  }, [copied]);

  const running = status?.running ?? false;
  const supported = status?.supported ?? true;
  const trimmedSsid = ssid.trim();
  const formError = running || compact ? '' : validate(trimmedSsid, password);
  const shownError = formError || error || status?.error || '';
  const clients = status?.clients ?? 0;
  const maxClients = status?.maxClients ?? 8;
  const ratio = maxClients > 0 ? Math.min(100, Math.round((clients / maxClients) * 100)) : 0;

  const toggle = () => {
    if (busy || !supported) return;
    if (running) {
      void stop();
      return;
    }
    if (formError) return;
    void start(compact ? '' : trimmedSsid, compact ? '' : password);
  };

  const copySsid = () => {
    const text = status?.ssid;
    if (!text) return;
    void navigator.clipboard?.writeText(text).then(() => setCopied(true));
  };

  if (compact) {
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
              </div>
              <p className="hotspot-mini-sub">
                {!supported
                  ? status?.error || '当前电脑不支持分享 WiFi'
                  : running
                    ? `热点「${status?.ssid || '系统热点'}」正在广播`
                    : status?.ssid
                      ? `默认热点：${status.ssid}`
                      : '把电脑网络共享成无线热点'}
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
            <span className="hotspot-mini-hint">Windows 原生移动热点</span>
            <button type="button" className="hotspot-link-btn" onClick={onOpenFull}>
              名称与密码 →
            </button>
          </div>
        )}
      </section>
    );
  }

  const ssidBytes = utf8Bytes(trimmedSsid);
  const passChars = Array.from(password).length;

  return (
    <div className="hotspot-page">
      <section className={`hero${running ? ' hero-connected' : ''}`}>
        <div className="hero-left">
          <div className={`hero-orb ${busy ? 'busy' : running ? 'on' : ''}`}>
            <WifiIcon />
          </div>
          <div className="hero-info">
            <div className="hero-status-row">
              <h2 className="hero-heading">
                {busy ? '正在切换热点状态…' : running ? 'WiFi 热点已开启' : 'WiFi 热点未开启'}
              </h2>
              <span
                role="status"
                aria-atomic="true"
                className={`tag ${running ? 'tag-ok' : supported ? 'tag-muted' : 'tag-warn'}`}
              >
                {!supported ? '不可用' : running ? `已连接 ${clients} / ${maxClients} 台` : 'Windows 原生热点'}
              </span>
            </div>
            <p className="hero-desc">
              {!supported
                ? status?.error || '当前电脑没有可共享的网络连接或系统策略禁用'
                : running
                  ? `其他手机、平板或电脑连接「${status?.ssid || '系统热点'}」即可共享本机网络`
                  : '通过电脑自带无线网卡将当前网络共享为 WiFi 热点，无需额外驱动'}
            </p>
          </div>
        </div>

        <div className="hero-right">
          <button
            type="button"
            className={running ? 'btn btn-danger btn-lg' : 'btn btn-primary btn-lg'}
            onClick={toggle}
            disabled={busy || !supported || status === null || Boolean(formError)}
          >
            {busy ? '处理中…' : running ? '关闭热点' : '开启热点'}
          </button>
        </div>
      </section>

      {shownError && (
        <div className="alert alert-warn" role="alert">
          <div className="alert-body">
            <strong>热点提示</strong>
            <span>{shownError}</span>
          </div>
        </div>
      )}

      <div className="hotspot-metrics">
        <div className="card hotspot-metric">
          <span className="hotspot-metric-label">当前网络名称 (SSID)</span>
          <div className="hotspot-metric-val-row">
            <span className="hotspot-metric-val">{status?.ssid || '—'}</span>
            {status?.ssid && (
              <button
                type="button"
                className="icon-btn"
                onClick={copySsid}
                aria-label="复制网络名称"
                title={copied ? '已复制' : '复制网络名称'}
              >
                <CopyIcon copied={copied} />
              </button>
            )}
          </div>
          <span className="hotspot-metric-sub">{copied ? '已复制到剪贴板' : '留空将沿用 Windows 已保存名称'}</span>
        </div>

        <div className="card hotspot-metric">
          <span className="hotspot-metric-label">已连接设备</span>
          <div className="hotspot-metric-val-row">
            <span className="hotspot-metric-val mono">
              {clients} <span className="hotspot-metric-unit">/ {maxClients} 台</span>
            </span>
          </div>
          <div className="hotspot-bar" aria-hidden="true">
            <div className="hotspot-bar-fill" style={{ width: `${ratio}%` }} />
          </div>
        </div>

        <div className="card hotspot-metric">
          <span className="hotspot-metric-label">生命周期保护</span>
          <div className="hotspot-metric-val-row">
            <span className="hotspot-metric-val">原生 WinRT</span>
          </div>
          <span className="hotspot-metric-sub">由本程序开启的热点将在退出时自动关闭</span>
        </div>
      </div>

      <section className="card">
        <div className="card-head">
          <h2 className="card-title">热点名称与密码</h2>
          <span className="card-note">
            {running ? '热点运行中，关闭后可修改' : '两项均留空则直接使用 Windows 已保存设置'}
          </span>
        </div>

        <div className="hotspot-form">
          <label className="field">
            <span className="field-label-row">
              <span className="field-label">网络名称 (SSID)</span>
              <span className={`field-counter mono${ssidBytes > SSID_MAX_BYTES ? ' bad' : ''}`}>
                {ssidBytes}/{SSID_MAX_BYTES} B
              </span>
            </span>
            <input
              type="text"
              className="input"
              placeholder={status?.ssid ? `留空沿用：${status.ssid}` : '留空沿用系统已保存设置'}
              value={ssid}
              disabled={busy || running || !supported}
              onChange={(e) => setSsid(e.target.value)}
            />
            <span className="field-hint">支持中文与英文，UTF-8 编码不超过 32 字节</span>
          </label>

          <label className="field">
            <span className="field-label-row">
              <span className="field-label">热点密码</span>
              <span
                className={`field-counter mono${
                  passChars > 0 && (passChars < PASSWORD_MIN || passChars > PASSWORD_MAX) ? ' bad' : ''
                }`}
              >
                {passChars}/{PASSWORD_MAX}
              </span>
            </span>
            <div className="input-wrap">
              <input
                type={reveal ? 'text' : 'password'}
                className="input input-with-btn"
                placeholder="8 至 63 位字符；留空沿用系统设置"
                value={password}
                disabled={busy || running || !supported}
                onChange={(e) => setPassword(e.target.value)}
              />
              <button
                type="button"
                className="input-eye"
                onClick={() => setReveal((v) => !v)}
                aria-label={reveal ? '隐藏密码' : '显示密码'}
                title={reveal ? '隐藏密码' : '显示密码'}
              >
                <EyeIcon open={reveal} />
              </button>
            </div>
            <span className="field-hint">本程序不落盘保存密码，仅直接写入系统热点配置</span>
          </label>
        </div>
      </section>
    </div>
  );
});
