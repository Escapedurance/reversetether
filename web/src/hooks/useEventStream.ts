import { useEffect, useRef, useState } from 'react';
import { API_BASE, getAuthToken } from '../api';
import type { LogEntry, State } from '../types';

export type StreamStatus = 'connecting' | 'open' | 'retrying' | 'closed';

export type StreamEvent =
  | { type: 'state'; data: State }
  | { type: 'log'; data: LogEntry };

const MAX_BACKOFF_MS = import.meta.env.DEV ? 3_000 : 30_000;
const BASE_BACKOFF_MS = import.meta.env.DEV ? 500 : 1_000;

/**
 * 订阅后端 SSE (/api/events)，断线后按指数退避重连，最长退避 30s。
 */
export function useEventStream(
  onEvent: (event: StreamEvent) => void,
  enabled = true,
): StreamStatus {
  const [status, setStatus] = useState<StreamStatus>('connecting');
  const handlerRef = useRef(onEvent);
  handlerRef.current = onEvent;

  useEffect(() => {
    if (!enabled) {
      setStatus('closed');
      return;
    }

    let source: EventSource | null = null;
    let timer: number | undefined;
    let attempt = 0;
    let disposed = false;
    let lastBootId = '';

    const connect = () => {
      if (disposed) return;
      setStatus(attempt === 0 ? 'connecting' : 'retrying');
      const token = getAuthToken();
      const eventsUrl = token
        ? `${API_BASE}/events?token=${encodeURIComponent(token)}`
        : `${API_BASE}/events`;
      source = new EventSource(eventsUrl);

      source.onopen = () => {
        attempt = 0;
        setStatus('open');
      };

      // 后端用命名事件发送（"event: state" / "event: log"）。
      // 按 SSE 规范，带 event 字段的消息只会投递给对应的 addEventListener，
      // 不会触发 onmessage —— 只用 onmessage 会导致界面永远收不到推送，
      // 表现为「手机明明插着，界面一直显示未检测到设备」。
      //
      // 注意：事件的类型只由 SSE 的 event 字段决定，data 里没有 type 字段，
      // 不能再用 data.type 做二次过滤，否则消息会被整体丢掉。
      const deliver = (type: 'state' | 'log', raw: string) => {
        let data: unknown;
        try {
          data = JSON.parse(raw);
        } catch {
          return;
        }
        handlerRef.current({ type, data } as StreamEvent);
      };

      source.addEventListener('boot', (ev: MessageEvent<string>) => {
        try {
          const payload = JSON.parse(ev.data) as { id?: string };
          const id = payload?.id ?? '';
          if (!id) return;
          if (lastBootId && lastBootId !== id && import.meta.env.DEV) {
            window.location.reload();
            return;
          }
          lastBootId = id;
        } catch {
          /* ignore malformed boot event */
        }
      });

      source.addEventListener('state', (ev: MessageEvent<string>) => {
        deliver('state', ev.data);
      });

      source.addEventListener('log', (ev: MessageEvent<string>) => {
        deliver('log', ev.data);
      });

      // 兼容不带 event 字段的默认消息（后端若改回默认事件仍然可用）。
      // 此时按数据形状区分：State 带 devices/running，LogEntry 带 message。
      source.onmessage = (raw: MessageEvent<string>) => {
        let data: Record<string, unknown>;
        try {
          data = JSON.parse(raw.data) as Record<string, unknown>;
        } catch {
          return;
        }
        if (!data) return;
        const type = 'message' in data ? 'log' : 'state';
        handlerRef.current({ type, data } as unknown as StreamEvent);
      };

      source.onerror = () => {
        source?.close();
        source = null;
        if (disposed) return;
        // 指数退避：1s, 2s, 4s ... 上限 30s
        const delay = Math.min(BASE_BACKOFF_MS * 2 ** attempt, MAX_BACKOFF_MS);
        attempt += 1;
        setStatus('retrying');
        timer = window.setTimeout(connect, delay);
      };
    };

    connect();

    return () => {
      disposed = true;
      if (timer !== undefined) window.clearTimeout(timer);
      source?.close();
    };
  }, [enabled]);

  return status;
}
