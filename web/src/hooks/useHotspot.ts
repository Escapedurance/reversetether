import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  configureHotspotDNS,
  configureHotspotProxy,
  configureHotspotSecurity,
  elevateHotspot,
  fetchHotspot,
  saveHotspotConfig,
  setHotspotClientBlocked,
  startHotspot,
  startHotspotWired,
  stopHotspot,
  stopHotspotWired,
} from '../api';
import type {
  HotspotDNSOptions,
  HotspotProxyOptions,
  HotspotStartOptions,
  HotspotStatus,
  RouterSecurityConfig,
} from '../types';

const POLL_INTERVAL_MS = 3500;

export interface HotspotBackend {
  status: HotspotStatus | null;
  busy: boolean;
  error: string;
  clearError: () => void;
  refresh: () => Promise<void>;
  saveConfig: (opts: HotspotStartOptions) => Promise<boolean>;
  start: (opts: HotspotStartOptions) => Promise<void>;
  stop: () => Promise<void>;
  setClientBlocked: (mac: string, ip: string, blocked: boolean) => Promise<void>;
  startWired: (publicGuid: string, privateGuid: string) => Promise<void>;
  stopWired: () => Promise<void>;
  configureProxy: (opts: HotspotProxyOptions) => Promise<void>;
  configureDNS: (opts: HotspotDNSOptions) => Promise<void>;
  configureSecurity: (opts: RouterSecurityConfig) => Promise<void>;
  elevate: () => Promise<boolean>;
}

function messageOf(err: unknown): string {
  return err instanceof Error ? err.message : '未知错误';
}

export function useHotspot(active = true): HotspotBackend {
  const [status, setStatus] = useState<HotspotStatus | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const busyRef = useRef(false);
  const aliveRef = useRef(true);
  const reqIdRef = useRef(0);
  const lastJsonRef = useRef('');

  const applyStatus = useCallback((next: HotspotStatus) => {
    const serialized = JSON.stringify(next);
    if (serialized === lastJsonRef.current) return;
    lastJsonRef.current = serialized;
    setStatus(next);
  }, []);

  const poll = useCallback(async () => {
    if (busyRef.current || document.visibilityState === 'hidden') return;
    const id = ++reqIdRef.current;
    try {
      const next = await fetchHotspot();
      if (!aliveRef.current || id !== reqIdRef.current || busyRef.current) return;
      applyStatus(next);
    } catch (err) {
      if (!aliveRef.current || id !== reqIdRef.current) return;
      setError(messageOf(err));
    }
  }, [applyStatus]);

  useEffect(() => {
    aliveRef.current = true;
    return () => {
      aliveRef.current = false;
    };
  }, []);

  useEffect(() => {
    if (!active) return;
    void poll();
    const timer = window.setInterval(() => void poll(), POLL_INTERVAL_MS);
    const onVis = () => {
      if (document.visibilityState === 'visible') {
        void poll();
      }
    };
    document.addEventListener('visibilitychange', onVis);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', onVis);
    };
  }, [active, poll]);

  const run = useCallback(
    async (action: () => Promise<HotspotStatus>) => {
      busyRef.current = true;
      reqIdRef.current += 1;
      setBusy(true);
      setError('');
      try {
        applyStatus(await action());
      } catch (err) {
        setError(messageOf(err));
      } finally {
        busyRef.current = false;
        setBusy(false);
      }
    },
    [applyStatus],
  );

  const saveConfig = useCallback(
    async (opts: HotspotStartOptions) => {
      busyRef.current = true;
      reqIdRef.current += 1;
      setError('');
      try {
        applyStatus(await saveHotspotConfig(opts));
        return true;
      } catch (err) {
        setError(messageOf(err));
        return false;
      } finally {
        busyRef.current = false;
      }
    },
    [applyStatus],
  );

  const start = useCallback((opts: HotspotStartOptions) => run(() => startHotspot(opts)), [run]);
  const stop = useCallback(() => run(() => stopHotspot()), [run]);
  const setClientBlocked = useCallback(
    (mac: string, ip: string, blocked: boolean) =>
      run(() => setHotspotClientBlocked(mac, ip, blocked)),
    [run],
  );
  const startWired = useCallback(
    (publicGuid: string, privateGuid: string) =>
      run(() => startHotspotWired(publicGuid, privateGuid)),
    [run],
  );
  const stopWired = useCallback(() => run(() => stopHotspotWired()), [run]);
  const configureProxy = useCallback(
    (opts: HotspotProxyOptions) => run(() => configureHotspotProxy(opts)),
    [run],
  );
  const configureDNS = useCallback(
    (opts: HotspotDNSOptions) => run(() => configureHotspotDNS(opts)),
    [run],
  );
  const configureSecurity = useCallback(
    (opts: RouterSecurityConfig) => run(() => configureHotspotSecurity(opts)),
    [run],
  );

  const elevate = useCallback(async () => {
    busyRef.current = true;
    setBusy(true);
    setError('');
    try {
      await elevateHotspot();
      return true;
    } catch (err) {
      setError(messageOf(err));
      return false;
    } finally {
      busyRef.current = false;
      setBusy(false);
    }
  }, []);

  const clearError = useCallback(() => setError(''), []);

  return useMemo(
    () => ({
      status,
      busy,
      error,
      clearError,
      refresh: poll,
      saveConfig,
      start,
      stop,
      setClientBlocked,
      startWired,
      stopWired,
      configureProxy,
      configureDNS,
      configureSecurity,
      elevate,
    }),
    [
      status,
      busy,
      error,
      clearError,
      poll,
      saveConfig,
      start,
      stop,
      setClientBlocked,
      startWired,
      stopWired,
      configureProxy,
      configureDNS,
      configureSecurity,
      elevate,
    ],
  );
}
