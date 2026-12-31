import { memo, useState } from 'react';
import type { DiagnoseReport, RelayStatus, Stats } from '../types';
import { formatBytes, formatDuration, formatRate } from '../format';
import { RateChart } from './RateChart';
import type { RateSample } from '../hooks/useRateHistory';

interface Props {
  stats: Stats | undefined;
  samples: RateSample[];
  uptimeSecs: number;
  running: boolean;
  relayStatus?: RelayStatus;
  onDiagnose?: () => Promise<DiagnoseReport>;
  onOpenRoutingRules?: () => void;
}

function routeModeText(mode: RelayStatus['routeMode']): string {
  if (mode === 'proxy') return '全局代理';
  if (mode === 'direct') return '纯直连';
  return '智能分流';
}

function udpModeText(mode: string): string {
  if (mode === 'blackhole-direct') return 'UDP 直连(避黑洞)';
  if (mode === 'direct') return 'UDP 直连';
  return 'UDP 代理';
}

export const StatsPanel = memo(function StatsPanel({
  stats,
  samples,
  uptimeSecs,
  running,
  relayStatus,
  onDiagnose,
  onOpenRoutingRules,
}: Props) {
  const s = stats;
  const [diagBusy, setDiagBusy] = useState(false);
  const [diagReport, setDiagReport] = useState<DiagnoseReport | null>(null);
  const [diagErr, setDiagErr] = useState('');

  const handleDiagnose = async () => {
    if (!onDiagnose || diagBusy) return;
    setDiagBusy(true);
    setDiagErr('');
    try {
      const rep = await onDiagnose();
      setDiagReport(rep);
    } catch (err) {
      setDiagErr(err instanceof Error ? err.message : String(err));
    } finally {
      setDiagBusy(false);
    }
  };

  return (
    <section className="card stats-card">
      <div className="card-head">
        <h2 className="card-title">实时流量监控</h2>
        <div className="card-actions">
          <span className="card-note">
            {running ? `已运行 ${formatDuration(uptimeSecs)}` : '待机中'}
          </span>
          {onOpenRoutingRules && (
            <button
              type="button"
              className="btn btn-ghost btn-xs"
              onClick={onOpenRoutingRules}
              title="前往偏好设置修改分流策略与域名规则"
            >
              分流规则
            </button>
          )}
          {onDiagnose && (
            <button
              type="button"
              className="btn btn-ghost btn-xs"
              disabled={diagBusy}
              onClick={() => void handleDiagnose()}
              title="检测电脑直连、代理节点、UDP 黑洞、DoT 与手机网络配置"
            >
              {diagBusy ? '诊断中…' : '网络诊断'}
            </button>
          )}
        </div>
      </div>

      {running && relayStatus && (
        <div className="relay-pill-row" aria-label="当前出口状态">
          <span className="tag tag-lake">{routeModeText(relayStatus.routeMode)}</span>
          <span className={`tag ${relayStatus.upstream ? 'tag-ok' : 'tag-muted'} mono`}>
            {relayStatus.upstream ? `代理 ${relayStatus.upstream}` : '本机直连'}
          </span>
          <span className={`tag ${relayStatus.udpMode === 'blackhole-direct' ? 'tag-warn' : 'tag-muted'}`}>
            {udpModeText(relayStatus.udpMode)}
          </span>
          <span className={`tag ${relayStatus.dotEnabled ? 'tag-ok' : 'tag-muted'}`}>
            {relayStatus.dotEnabled ? 'DoT 已启' : '明文 DNS'}
          </span>
          {relayStatus.enableIPv6 && <span className="tag tag-ok">IPv6 已启</span>}
          <span className="tag tag-muted mono">RVTM · MTU 9000</span>
        </div>
      )}

      {(diagReport || diagErr) && (
        <div className="diag-panel" role="region" aria-label="网络链路诊断结果">
          <div className="diag-head">
            <span className="diag-title">链路体检结果</span>
            <button
              type="button"
              className="btn-inline"
              onClick={() => {
                setDiagReport(null);
                setDiagErr('');
              }}
            >
              收起
            </button>
          </div>
          {diagErr && <div className="diag-err">{diagErr}</div>}
          {diagReport && (
            <div className="diag-list">
              {diagReport.items.map((item) => (
                <div key={item.id} className="diag-row">
                  <div className="diag-row-top">
                    <span className="diag-name">{item.name}</span>
                    <span
                      className={`tag ${
                        item.status === 'ok'
                          ? 'tag-ok'
                          : item.status === 'warn'
                            ? 'tag-warn'
                            : 'tag-bad'
                      }`}
                    >
                      {item.status === 'ok'
                        ? item.latencyMs
                          ? `正常 ${item.latencyMs}ms`
                          : '正常'
                        : item.status === 'warn'
                          ? '注意'
                          : '异常'}
                    </span>
                  </div>
                  <div className="diag-detail">{item.detail}</div>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {!running ? (
        <div className="idle-banner">
          <div className="idle-icon" aria-hidden="true">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
              <path d="M22 12h-4l-3 9L9 3l-3 9H2" />
            </svg>
          </div>
          <div className="idle-title">准备就绪，尚未开始转发</div>
          <div className="idle-desc">
            确认左侧设备已就绪后，点击上方「连接共享」即可将电脑网络经 USB 全量共享给手机，实时速率与曲线将在此展示。
          </div>
          <div className="idle-kbd">
            快捷键 <kbd>Ctrl</kbd> + <kbd>Enter</kbd> 一键启停
          </div>
        </div>
      ) : (
        <>
          <div className="speed-duo">
            <div className="speed-box speed-box-up">
              <div className="speed-label">
                <span className="speed-dir">
                  <span className="dir-arrow dir-up" aria-hidden="true">↑</span>
                  上行速率
                </span>
              </div>
              <div className="speed-value speed-up">{formatRate(s?.upSpeed ?? 0)}</div>
              <div className="speed-total mono">累计 {formatBytes(s?.bytesUp ?? 0)}</div>
            </div>
            <div className="speed-box speed-box-down">
              <div className="speed-label">
                <span className="speed-dir">
                  <span className="dir-arrow dir-down" aria-hidden="true">↓</span>
                  下行速率
                </span>
              </div>
              <div className="speed-value speed-down">{formatRate(s?.downSpeed ?? 0)}</div>
              <div className="speed-total mono">累计 {formatBytes(s?.bytesDown ?? 0)}</div>
            </div>
          </div>

          <div className="stat-strip">
            <div className="stat-mini">
              <span className="stat-mini-label">活动连接</span>
              <span className="stat-mini-val">{s?.active ?? 0}</span>
            </div>
            <div className="stat-mini">
              <span className="stat-mini-label">累计连接</span>
              <span className="stat-mini-val">{s?.total ?? 0}</span>
            </div>
            <div className="stat-mini">
              <span className="stat-mini-label">TCP / UDP</span>
              <span className="stat-mini-val">
                {s?.tcpActive ?? 0} / {s?.udpActive ?? 0}
              </span>
            </div>
            <div className="stat-mini">
              <span className="stat-mini-label">失败次数</span>
              <span className={`stat-mini-val${s && s.failures > 0 ? ' bad' : ''}`}>
                {s?.failures ?? 0}
              </span>
            </div>
          </div>

          <div className="chart-wrap">
            <div className="chart-legend">
              <span>速率趋势</span>
              <div className="chart-legend-items">
                <span className="legend-item">
                  <i className="legend-swatch legend-up" /> 上行
                </span>
                <span className="legend-item">
                  <i className="legend-swatch legend-down" /> 下行
                </span>
              </div>
            </div>
            <RateChart samples={samples} />
          </div>
        </>
      )}
    </section>
  );
});
