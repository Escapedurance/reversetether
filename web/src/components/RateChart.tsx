import { useId } from 'react';
import type { RateSample } from '../hooks/useRateHistory';
import { formatRate } from '../format';

interface Props {
  samples: RateSample[];
  width?: number;
  height?: number;
}

const PADDING = { top: 12, right: 14, bottom: 20, left: 78 };

/** 手写 SVG 折线图（不依赖图表库）：上下行速率随时间变化。 */
export function RateChart({ samples, width = 560, height = 190 }: Props) {
  const gradUp = useId();
  const gradDown = useId();

  const innerW = width - PADDING.left - PADDING.right;
  const innerH = height - PADDING.top - PADDING.bottom;

  const max = samples.reduce((m, s) => Math.max(m, s.up, s.down), 0);
  const ceiling = max > 0 ? max * 1.15 : 1024;
  // 全是 0 的时候画 1.00 KiB/s 的刻度会让人以为刚有流量，
  // 直接只留一句"暂无速率数据"，不画轴。
  const hasTraffic = max > 0;

  const xOf = (i: number) => {
    if (samples.length <= 1) return PADDING.left + innerW / 2;
    return PADDING.left + (i / (samples.length - 1)) * innerW;
  };
  const yOf = (v: number) => PADDING.top + innerH - (v / ceiling) * innerH;

  const linePath = (key: 'up' | 'down') => {
    if (samples.length === 0) return '';
    return samples
      .map((s, i) => `${i === 0 ? 'M' : 'L'}${xOf(i).toFixed(2)},${yOf(s[key]).toFixed(2)}`)
      .join(' ');
  };

  const areaPath = (key: 'up' | 'down') => {
    if (samples.length === 0) return '';
    const top = samples
      .map((s, i) => `${i === 0 ? 'M' : 'L'}${xOf(i).toFixed(2)},${yOf(s[key]).toFixed(2)}`)
      .join(' ');
    const baseY = PADDING.top + innerH;
    const firstX = xOf(0);
    const lastX = xOf(samples.length - 1);
    return `${top} L${lastX.toFixed(2)},${baseY} L${firstX.toFixed(2)},${baseY} Z`;
  };

  const gridLines = [0, 0.25, 0.5, 0.75, 1];

  return (
    <svg
      className="rate-chart"
      viewBox={`0 0 ${width} ${height}`}
      role="img"
      aria-label="上下行速率随时间变化"
      preserveAspectRatio="xMidYMid meet"
    >
      <defs>
        <linearGradient id={gradUp} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor="rgba(2,132,199,0.28)" />
          <stop offset="100%" stopColor="rgba(2,132,199,0.01)" />
        </linearGradient>
        <linearGradient id={gradDown} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor="rgba(5,150,105,0.28)" />
          <stop offset="100%" stopColor="rgba(5,150,105,0.01)" />
        </linearGradient>
      </defs>

      {hasTraffic &&
        gridLines.map((f) => {
          const y = PADDING.top + innerH - f * innerH;
          return (
            <g key={f}>
              <line
                x1={PADDING.left}
                y1={y}
                x2={PADDING.left + innerW}
                y2={y}
                className={f === 0 ? 'chart-axis' : 'chart-grid'}
              />
              <text x={PADDING.left - 6} y={y + 3} className="chart-label" textAnchor="end">
                {formatRate(ceiling * f)}
              </text>
            </g>
          );
        })}

      {hasTraffic && samples.length > 1 && (
        <>
          <path d={areaPath('up')} fill={`url(#${gradUp})`} />
          <path d={areaPath('down')} fill={`url(#${gradDown})`} />
          <path d={linePath('up')} className="chart-line chart-line-up" fill="none" vectorEffect="non-scaling-stroke" />
          <path d={linePath('down')} className="chart-line chart-line-down" fill="none" vectorEffect="non-scaling-stroke" />
          <circle
            cx={xOf(samples.length - 1)}
            cy={yOf(samples[samples.length - 1].up)}
            r={3.2}
            className="chart-dot chart-dot-up"
          />
          <circle
            cx={xOf(samples.length - 1)}
            cy={yOf(samples[samples.length - 1].down)}
            r={3.2}
            className="chart-dot chart-dot-down"
          />
        </>
      )}

      {(!hasTraffic || samples.length < 2) && (
        <text
          x={PADDING.left + innerW / 2}
          y={PADDING.top + innerH / 2}
          className="chart-empty"
          textAnchor="middle"
        >
          暂无速率数据
        </text>
      )}

      <text x={PADDING.left} y={height - 5} className="chart-label">
        最近 {samples.length} 秒
      </text>
      {hasTraffic && (
        <text x={PADDING.left + innerW} y={height - 5} className="chart-label" textAnchor="end">
          峰值 {formatRate(max)}
        </text>
      )}
    </svg>
  );
}
