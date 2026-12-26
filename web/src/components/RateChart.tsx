import { useEffect, useId, useMemo, useRef, useState } from 'react';
import type { RateSample } from '../hooks/useRateHistory';
import { formatRate } from '../format';

interface Props {
  samples: RateSample[];
  width?: number;
  height?: number;
}

const PADDING = { top: 14, right: 16, bottom: 22, left: 78 };

interface Pt {
  x: number;
  y: number;
}

/** 生成平滑三次贝塞尔路径（Catmull-Rom 风格，限制控制点不越界底线）。 */
function smoothCurve(pts: Pt[], baseY: number): string {
  if (pts.length === 0) return '';
  if (pts.length === 1) return `M${pts[0].x.toFixed(2)},${pts[0].y.toFixed(2)}`;
  let d = `M${pts[0].x.toFixed(2)},${pts[0].y.toFixed(2)}`;
  for (let i = 0; i < pts.length - 1; i++) {
    const p0 = pts[Math.max(0, i - 1)];
    const p1 = pts[i];
    const p2 = pts[i + 1];
    const p3 = pts[Math.min(pts.length - 1, i + 2)];
    const cp1x = p1.x + (p2.x - p0.x) / 6;
    const cp1y = Math.min(baseY, Math.max(PADDING.top, p1.y + (p2.y - p0.y) / 6));
    const cp2x = p2.x - (p3.x - p1.x) / 6;
    const cp2y = Math.min(baseY, Math.max(PADDING.top, p2.y - (p3.y - p1.y) / 6));
    d += ` C${cp1x.toFixed(2)},${cp1y.toFixed(2)} ${cp2x.toFixed(2)},${cp2y.toFixed(2)} ${p2.x.toFixed(2)},${p2.y.toFixed(2)}`;
  }
  return d;
}

/** 手写 SVG 平滑波形图（支持实线/虚线双编码与悬停十字准星读数）。 */
export function RateChart({ samples, width = 560, height = 196 }: Props) {
  const gradUp = useId();
  const gradDown = useId();
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const rectRef = useRef<DOMRect | null>(null);
  const rafRef = useRef<number | undefined>(undefined);
  const pendingXRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (rafRef.current !== undefined) window.cancelAnimationFrame(rafRef.current);
    };
  }, []);

  const innerW = width - PADDING.left - PADDING.right;
  const innerH = height - PADDING.top - PADDING.bottom;
  const baseY = PADDING.top + innerH;

  const geometry = useMemo(() => {
    const max = samples.reduce((m, s) => Math.max(m, s.up, s.down), 0);
    const ceiling = max > 0 ? max * 1.18 : 1024;
    const hasTraffic = max > 0;

    const xOf = (i: number) => {
      if (samples.length <= 1) return PADDING.left + innerW / 2;
      return PADDING.left + (i / (samples.length - 1)) * innerW;
    };
    const yOf = (v: number) => PADDING.top + innerH - (v / ceiling) * innerH;

    const upPts = samples.map((s, i) => ({ x: xOf(i), y: yOf(s.up) }));
    const downPts = samples.map((s, i) => ({ x: xOf(i), y: yOf(s.down) }));
    const upLine = smoothCurve(upPts, baseY);
    const downLine = smoothCurve(downPts, baseY);

    const areaFrom = (line: string, pts: Pt[]) => {
      if (!line || pts.length === 0) return '';
      return `${line} L${pts[pts.length - 1].x.toFixed(2)},${baseY} L${pts[0].x.toFixed(2)},${baseY} Z`;
    };

    return {
      max,
      ceiling,
      hasTraffic,
      upPts,
      downPts,
      upLine,
      downLine,
      upArea: areaFrom(upLine, upPts),
      downArea: areaFrom(downLine, downPts),
    };
  }, [samples, innerW, innerH, baseY]);

  const { max, ceiling, hasTraffic, upPts, downPts, upLine, downLine, upArea, downArea } =
    geometry;
  const gridLines = [0, 0.25, 0.5, 0.75, 1];
  const lastUp = upPts[upPts.length - 1];
  const lastDown = downPts[downPts.length - 1];

  const activeIdx =
    hoverIdx !== null && hoverIdx >= 0 && hoverIdx < samples.length ? hoverIdx : null;
  const activeSample = activeIdx !== null ? samples[activeIdx] : null;
  const activeUp = activeIdx !== null ? upPts[activeIdx] : null;
  const activeDown = activeIdx !== null ? downPts[activeIdx] : null;

  const flushPointerX = () => {
    rafRef.current = undefined;
    const clientX = pendingXRef.current;
    const rect = rectRef.current;
    if (clientX === null || !rect || rect.width <= 0 || !hasTraffic || samples.length < 2) return;
    const svgX = ((clientX - rect.left) / rect.width) * width;
    const ratio = Math.min(1, Math.max(0, (svgX - PADDING.left) / innerW));
    setHoverIdx(Math.round(ratio * (samples.length - 1)));
  };

  const schedulePointerUpdate = (svg: SVGSVGElement, clientX: number, refreshRect = false) => {
    if (!hasTraffic || samples.length < 2) return;
    if (refreshRect || !rectRef.current) {
      rectRef.current = svg.getBoundingClientRect();
    }
    pendingXRef.current = clientX;
    if (rafRef.current === undefined) {
      rafRef.current = window.requestAnimationFrame(flushPointerX);
    }
  };

  const clearPointer = () => {
    if (rafRef.current !== undefined) {
      window.cancelAnimationFrame(rafRef.current);
      rafRef.current = undefined;
    }
    pendingXRef.current = null;
    rectRef.current = null;
    setHoverIdx(null);
  };

  const handlePointerEnter = (e: React.PointerEvent<SVGSVGElement>) => {
    rectRef.current = e.currentTarget.getBoundingClientRect();
  };

  const handlePointerMove = (e: React.PointerEvent<SVGSVGElement>) => {
    schedulePointerUpdate(e.currentTarget, e.clientX);
  };

  const handlePointerDown = (e: React.PointerEvent<SVGSVGElement>) => {
    if (e.pointerType === 'touch') {
      schedulePointerUpdate(e.currentTarget, e.clientX, true);
    }
  };

  const handleKeyDown = (e: React.KeyboardEvent<SVGSVGElement>) => {
    if (!hasTraffic || samples.length < 2) return;
    if (e.key === 'ArrowLeft') {
      e.preventDefault();
      setHoverIdx((prev) => Math.max(0, (prev ?? samples.length - 1) - 1));
    } else if (e.key === 'ArrowRight') {
      e.preventDefault();
      setHoverIdx((prev) => Math.min(samples.length - 1, (prev ?? 0) + 1));
    } else if (e.key === 'Escape') {
      setHoverIdx(null);
    }
  };

  // 计算悬停提示框位置，避免贴边裁切。
  const tooltipW = 148;
  const tooltipH = 48;
  const tooltipX = activeUp
    ? activeUp.x + 12 + tooltipW > width - PADDING.right
      ? Math.max(PADDING.left + 4, activeUp.x - tooltipW - 12)
      : activeUp.x + 12
    : 0;
  const tooltipY = PADDING.top + 4;
  const secAgo = activeIdx !== null ? samples.length - 1 - activeIdx : 0;

  return (
    <svg
      className="rate-chart"
      viewBox={`0 0 ${width} ${height}`}
      role="img"
      tabIndex={hasTraffic && samples.length > 1 ? 0 : undefined}
      aria-label={
        activeSample
          ? `${secAgo === 0 ? '当前' : `${secAgo}秒前`} 下行 ${formatRate(activeSample.down)}，上行 ${formatRate(activeSample.up)}`
          : `上下行速率随时间变化，峰值 ${formatRate(max)}`
      }
      preserveAspectRatio="xMidYMid meet"
      onPointerEnter={handlePointerEnter}
      onPointerDown={handlePointerDown}
      onPointerMove={handlePointerMove}
      onPointerLeave={clearPointer}
      onPointerCancel={clearPointer}
      onBlur={clearPointer}
      onKeyDown={handleKeyDown}
    >
      <defs>
        <linearGradient id={gradUp} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" style={{ stopColor: 'var(--chart-up-start)' }} />
          <stop offset="100%" style={{ stopColor: 'var(--chart-up-end)' }} />
        </linearGradient>
        <linearGradient id={gradDown} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" style={{ stopColor: 'var(--chart-down-start)' }} />
          <stop offset="100%" style={{ stopColor: 'var(--chart-down-end)' }} />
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
              <text x={PADDING.left - 8} y={y + 3.5} className="chart-label" textAnchor="end">
                {formatRate(ceiling * f)}
              </text>
            </g>
          );
        })}

      {hasTraffic && samples.length > 1 && lastUp && lastDown && (
        <>
          <path d={upArea} fill={`url(#${gradUp})`} />
          <path d={downArea} fill={`url(#${gradDown})`} />
          <path
            d={upLine}
            className="chart-line chart-line-up"
            fill="none"
            strokeDasharray="5 3"
            vectorEffect="non-scaling-stroke"
          />
          <path
            d={downLine}
            className="chart-line chart-line-down"
            fill="none"
            vectorEffect="non-scaling-stroke"
          />
          <circle cx={lastUp.x} cy={lastUp.y} r={6.5} className="chart-dot-halo-up" />
          <circle cx={lastUp.x} cy={lastUp.y} r={3.2} className="chart-dot chart-dot-up" />
          <circle cx={lastDown.x} cy={lastDown.y} r={6.5} className="chart-dot-halo-down" />
          <circle cx={lastDown.x} cy={lastDown.y} r={3.2} className="chart-dot chart-dot-down" />
        </>
      )}

      {activeSample && activeUp && activeDown && (
        <g className="chart-crosshair" pointerEvents="none">
          <line
            x1={activeUp.x}
            y1={PADDING.top}
            x2={activeUp.x}
            y2={baseY}
            className="chart-crosshair-line"
          />
          <circle cx={activeUp.x} cy={activeUp.y} r={4.2} className="chart-dot chart-dot-up" />
          <circle cx={activeDown.x} cy={activeDown.y} r={4.2} className="chart-dot chart-dot-down" />
          <rect
            x={tooltipX}
            y={tooltipY}
            width={tooltipW}
            height={tooltipH}
            rx={10}
            className="chart-tooltip-bg"
          />
          <text x={tooltipX + 10} y={tooltipY + 16} className="chart-tooltip-head">
            {secAgo === 0 ? '当前' : `${secAgo} 秒前`}
          </text>
          <text x={tooltipX + 10} y={tooltipY + 30} className="chart-tooltip-down">
            ↓ {formatRate(activeSample.down)}
          </text>
          <text x={tooltipX + 10} y={tooltipY + 42} className="chart-tooltip-up">
            ↑ {formatRate(activeSample.up)}
          </text>
        </g>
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
