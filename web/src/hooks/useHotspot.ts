import { useCallback, useEffect, useRef, useState } from 'react';
import { fetchHotspot, startHotspot, stopHotspot } from '../api';
import type { HotspotStatus } from '../types';

const POLL_INTERVAL_MS = 5000;

export interface HotspotBackend {
  status: HotspotStatus | null;
  busy: boolean;
  error: string;
  start: (ssid: string, password: string) => Promise<void>;
  stop: () => Promise<void>;
}

function messageOf(err: unknown): string {
  return err instanceof Error ? err.message : '未知错误';
}

export function useHotspot(): HotspotBackend {
  const [status, setStatus] = useState<HotspotStatus | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const busyRef = useRef(false);

  useEffect(() => {
    let alive = true;
    const poll = async () => {
      if (busyRef.current) return;
      try {
        const next = await fetchHotspot();
        if (alive) setStatus(next);
      } catch (err) {
        if (alive) setError(messageOf(err));
      }
    };
    void poll();
    const timer = window.setInterval(() => void poll(), POLL_INTERVAL_MS);
    return () => {
      alive = false;
      window.clearInterval(timer);
    };
  }, []);

  const run = useCallback(async (action: () => Promise<HotspotStatus>) => {
    busyRef.current = true;
    setBusy(true);
    setError('');
    try {
      setStatus(await action());
    } catch (err) {
      setError(messageOf(err));
    } finally {
      busyRef.current = false;
      setBusy(false);
    }
  }, []);

  const start = useCallback((ssid: string, password: string) => run(() => startHotspot(ssid, password)), [run]);
  const stop = useCallback(() => run(() => stopHotspot()), [run]);

  return { status, busy, error, start, stop };
}
