import { useCallback, useEffect, useRef, useState } from 'react';
import type { Stats } from '../types';

export interface RateSample {
  t: number;
  up: number;
  down: number;
}

export const RATE_WINDOW = 60;
/** 相邻采样点的最小间隔（毫秒），保证 60 个点大致覆盖 1 分钟。 */
const MIN_INTERVAL_MS = 1_000;

/**
 * 页面内维护速率环形缓冲（近 60 个采样点）。
 *
 * 采样来源有二：
 * 1) SSE 推送的新 stats（实时性最好）；
 * 2) 1s 定时器兜底（后端长时间不推送时曲线也不会停住）。
 * 两者共用同一个时间戳节流，避免重复采样。
 */
export function useRateHistory(stats: Stats | undefined, running = true): RateSample[] {
  const [samples, setSamples] = useState<RateSample[]>([]);
  const statsRef = useRef<Stats | undefined>(stats);
  const lastSampleAt = useRef(0);

  statsRef.current = stats;

  const push = useCallback((up: number, down: number) => {
    const now = Date.now();
    if (now - lastSampleAt.current < MIN_INTERVAL_MS) return;
    lastSampleAt.current = now;
    setSamples((prev) => {
      const next = [...prev, { t: now, up, down }];
      return next.length > RATE_WINDOW ? next.slice(next.length - RATE_WINDOW) : next;
    });
  }, []);

  // SSE 推送到达时立即采样（仅运行态采样，避免待机空转）。
  useEffect(() => {
    if (!running || !stats) return;
    push(stats.upSpeed, stats.downSpeed);
  }, [running, stats, push]);

  // 定时器兜底采样：待机时停止定时器以节省主线程与电量。
  useEffect(() => {
    if (!running) return;
    const timer = window.setInterval(() => {
      const cur = statsRef.current;
      if (!cur) return;
      push(cur.upSpeed, cur.downSpeed);
    }, MIN_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [running, push]);

  return samples;
}
