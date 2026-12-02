import type { Stats } from '../types';
import { formatBytes, formatDuration, formatRate } from '../format';
import { RateChart } from './RateChart';
import type { RateSample } from '../hooks/useRateHistory';

interface Props {
  stats: Stats | undefined;
  samples: RateSample[];
  uptimeSecs: number;
  running: boolean;
  proxyAddr: string;
  socksAddr: string;
  phoneProxy: string;
}

function AddrItem({ label, value }: { label: string; value: string }) {
  return (
    <div className="addr-item">
      <span className="addr-item-label">{label}</span>
      <span className="addr-item-value">{value || '—'}</span>
    </div>
  );
}

export function StatsPanel({
  stats,
  samples,
  uptimeSecs,
  running,
  proxyAddr,
  socksAddr,
  phoneProxy,
}: Props) {
  const s = stats;

  // 未连接时铺九个 0 只会让人以为程序坏了，改成一句可执行的引导。
  if (!running) {
    return (
      <section className="card stats-card">
        <div className="card-head">
          <h2 className="card-title">流量统计</h2>
          <span className="card-note">运行时长 00s</span>
        </div>
        <div className="empty-state">
          <span className="empty-title">尚未开始转发</span>
          <span className="empty-text">
            点击右上角「连接共享」后，手机的流量会在这里显示为上行 / 下行速率与累计字节数。
          </span>
        </div>
        <div className="addr-row">
          <AddrItem label="电脑 HTTP 代理" value={proxyAddr} />
          <AddrItem label="电脑 SOCKS5 代理" value={socksAddr} />
          <AddrItem label="手机侧代理地址" value={phoneProxy} />
        </div>
      </section>
    );
  }

  return (
    <section className="card stats-card">
      <div className="card-head">
        <h2 className="card-title">流量统计</h2>
        <span className="card-note">运行时长 {formatDuration(uptimeSecs)}</span>
      </div>

      <div className="stat-grid">
        <div className="stat">
          <span className="stat-label">上行累计</span>
          <span className="stat-value">{formatBytes(s?.bytesUp ?? 0)}</span>
        </div>
        <div className="stat">
          <span className="stat-label">下行累计</span>
          <span className="stat-value">{formatBytes(s?.bytesDown ?? 0)}</span>
        </div>
        <div className="stat">
          <span className="stat-label">上行速率</span>
          <span className="stat-value stat-up">{formatRate(s?.upSpeed ?? 0)}</span>
        </div>
        <div className="stat">
          <span className="stat-label">下行速率</span>
          <span className="stat-value stat-down">{formatRate(s?.downSpeed ?? 0)}</span>
        </div>
        <div className="stat">
          <span className="stat-label">活动连接</span>
          <span className="stat-value">{s?.active ?? 0}</span>
        </div>
        <div className="stat">
          <span className="stat-label">累计连接</span>
          <span className="stat-value">{s?.total ?? 0}</span>
        </div>
        <div className="stat">
          <span className="stat-label">失败次数</span>
          <span className={s && s.failures > 0 ? 'stat-value stat-bad' : 'stat-value'}>
            {s?.failures ?? 0}
          </span>
        </div>
        <div className="stat">
          <span className="stat-label">TCP / SOCKS</span>
          <span className="stat-value">
            {s?.tcpConns ?? 0} / {s?.socksConns ?? 0}
          </span>
        </div>
        <div className="stat">
          <span className="stat-label">TCP / UDP 活动</span>
          <span className="stat-value">
            {s?.tcpActive ?? 0} / {s?.udpActive ?? 0}
          </span>
        </div>
      </div>

      <div className="chart-wrap">
        <div className="chart-legend">
          <span className="legend-item">
            <i className="legend-swatch legend-up" /> 上行
          </span>
          <span className="legend-item">
            <i className="legend-swatch legend-down" /> 下行
          </span>
        </div>
        <RateChart samples={samples} />
      </div>

      <div className="addr-row">
        <AddrItem label="电脑 HTTP 代理" value={proxyAddr} />
        <AddrItem label="电脑 SOCKS5 代理" value={socksAddr} />
        <AddrItem label="手机侧代理地址" value={phoneProxy} />
      </div>
    </section>
  );
}
