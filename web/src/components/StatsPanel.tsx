import type { Stats } from '../types';
import { formatBytes, formatDuration, formatRate } from '../format';
import { RateChart } from './RateChart';
import type { RateSample } from '../hooks/useRateHistory';

interface Props {
  stats: Stats | undefined;
  samples: RateSample[];
  uptimeSecs: number;
  running: boolean;
}

export function StatsPanel({ stats, samples, uptimeSecs, running }: Props) {
  const s = stats;

  return (
    <section className="card stats-card">
      <div className="card-head">
        <h2 className="card-title">实时流量监控</h2>
        <span className="card-note">
          {running ? `已运行 ${formatDuration(uptimeSecs)}` : '待机中'}
        </span>
      </div>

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
}
