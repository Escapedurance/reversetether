import { memo } from 'react';
import { formatRate } from '../../format';
import type { HotspotStatus } from '../../types';
import { BAND_LABELS } from './helpers';
import { WifiIcon } from './icons';

interface HotspotMiniCardProps {
  status: HotspotStatus | null;
  running: boolean;
  supported: boolean;
  busy: boolean;
  clients: number;
  maxClients: number;
  shownError: string;
  onToggle: () => void;
  onOpenFull?: () => void;
}

export const HotspotMiniCard = memo(function HotspotMiniCard({
  status,
  running,
  supported,
  busy,
  clients,
  maxClients,
  shownError,
  onToggle,
  onOpenFull,
}: HotspotMiniCardProps) {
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
            onClick={onToggle}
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
});
