import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useBackend } from './hooks/useBackend';
import { useHotspot } from './hooks/useHotspot';
import { useRateHistory } from './hooks/useRateHistory';
import { DeviceCard } from './components/DeviceCard';
import { HotspotMiniCard } from './components/hotspot/HotspotMiniCard';
import { StatsPanel } from './components/StatsPanel';
import { ToastStack, type ToastItem, type ToastTone } from './components/Toast';
import { formatDuration } from './format';
import { diagnoseErrorTip } from './utils/errorTips';
import type { Config, DeviceInfo } from './types';

const HotspotCard = lazy(() =>
  import('./components/HotspotCard').then((m) => ({ default: m.HotspotCard })),
);
const LogPanel = lazy(() =>
  import('./components/LogPanel').then((m) => ({ default: m.LogPanel })),
);
const SettingsPanel = lazy(() =>
  import('./components/SettingsPanel').then((m) => ({ default: m.SettingsPanel })),
);

const EMPTY_DEVICES: DeviceInfo[] = [];

type Tab = 'overview' | 'hotspot' | 'logs' | 'settings';
type ThemeMode = 'dark' | 'light';

const THEME_STORAGE_KEY = 'rvt-theme-v2';

function loadInitialTheme(): ThemeMode {
  try {
    const saved = window.localStorage.getItem(THEME_STORAGE_KEY);
    if (saved === 'light' || saved === 'dark') return saved;
  } catch {
    // ignore storage errors
  }
  return 'light';
}

const DEFAULT_CONFIG: Config = {
  mode: 'apk',
  port: 31416,
  dns: '',
  waitSec: 30,
  serial: '',
  routeMode: 'smart',
  proxyAddr: '',
  udpDirect: false,
  allowQUIC: false,
  enableIPv6: false,
  bypassApps: '',
  directDomains: '',
  proxyDomains: '',
  autoConnect: false,
  trace: false,
};

export default function App() {
  const [tab, setTab] = useState<Tab>('overview');
  const [serial, setSerial] = useState('');
  const [theme, setTheme] = useState<ThemeMode>(loadInitialTheme);
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const toastIdRef = useRef(0);
  const toastTimersRef = useRef<Map<number, number>>(new Map());

  const dismissToast = useCallback((id: number) => {
    const timer = toastTimersRef.current.get(id);
    if (timer !== undefined) {
      window.clearTimeout(timer);
      toastTimersRef.current.delete(id);
    }
    setToasts((prev) => prev.filter((item) => item.id !== id));
  }, []);

  const pushToast = useCallback(
    (text: string, tone: ToastTone = 'info') => {
      const id = ++toastIdRef.current;
      setToasts((prev) => [...prev.slice(-2), { id, tone, text }]);
      const timer = window.setTimeout(() => {
        toastTimersRef.current.delete(id);
        setToasts((prev) => prev.filter((item) => item.id !== id));
      }, 2600);
      toastTimersRef.current.set(id, timer);
    },
    [],
  );

  useEffect(() => {
    const timers = toastTimersRef.current;
    return () => {
      timers.forEach((timer) => window.clearTimeout(timer));
      timers.clear();
    };
  }, []);

  const backend = useBackend();
  const hotspot = useHotspot(tab === 'overview' || tab === 'hotspot');
  const { state } = backend;

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    try {
      window.localStorage.setItem(THEME_STORAGE_KEY, theme);
    } catch {
      // ignore
    }
    const syncTitleBar = (window as Window & { rvtSetTitleBarTheme?: (mode: string) => void })
      .rvtSetTitleBarTheme;
    if (typeof syncTitleBar === 'function') {
      try {
        syncTitleBar(theme);
      } catch {
        // ignore
      }
    }
  }, [theme]);

  useEffect(() => {
    if (!state) return;
    const list = state.devices ?? [];
    setSerial((prev) => {
      if (prev === '' || !list.some((d) => d.serial === prev)) {
        return state.config.serial ?? '';
      }
      return prev;
    });
  }, [state]);

  const config = useMemo<Config>(() => {
    const base = state?.config ?? DEFAULT_CONFIG;
    return { ...base, mode: 'apk', serial };
  }, [state, serial]);

  const devices = state?.devices ?? EMPTY_DEVICES;

  const device = useMemo(() => {
    if (!state) return null;
    if (serial) {
      const found = devices.find((d) => d.serial === serial);
      if (found) return found;
    }
    return state.device ?? devices[0] ?? null;
  }, [state, devices, serial]);

  const running = state?.running ?? false;
  const selectedRunning = Boolean(device?.running || (devices.length <= 1 && running));
  const samples = useRateHistory(state?.stats, running);

  const handleToggle = useCallback(() => {
    if (backend.busy) return;
    if (selectedRunning) {
      void backend.doStop({ mode: 'apk', serial: device?.serial || '' });
      return;
    }
    void backend.doStart({
      mode: 'apk',
      port: config.port,
      dns: config.dns,
      waitSec: config.waitSec,
      serial: device?.serial || config.serial,
      routeMode: config.routeMode ?? 'smart',
      proxyAddr: config.proxyAddr ?? '',
      udpDirect: Boolean(config.udpDirect),
      allowQUIC: Boolean(config.allowQUIC),
      enableIPv6: Boolean(config.enableIPv6),
      bypassApps: config.bypassApps ?? '',
      directDomains: config.directDomains ?? '',
      proxyDomains: config.proxyDomains ?? '',
      autoConnect: Boolean(config.autoConnect),
      trace: Boolean(config.trace),
    });
  }, [backend, config, device?.serial, selectedRunning]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!e.ctrlKey || e.key !== 'Enter') return;
      const t = e.target as HTMLElement | null;
      const tag = t?.tagName?.toLowerCase();
      if (tag === 'input' || tag === 'select' || tag === 'textarea') return;
      e.preventDefault();
      handleToggle();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [handleToggle]);

  const handleSave = useCallback(
    async (next: Config): Promise<boolean> => {
      setSerial(next.serial);
      return backend.doSaveConfig({
        mode: 'apk',
        port: next.port,
        dns: next.dns,
        waitSec: next.waitSec,
        serial: next.serial,
        routeMode: next.routeMode ?? 'smart',
        proxyAddr: next.proxyAddr ?? '',
        udpDirect: Boolean(next.udpDirect),
        allowQUIC: Boolean(next.allowQUIC),
        enableIPv6: Boolean(next.enableIPv6),
        bypassApps: next.bypassApps ?? '',
        directDomains: next.directDomains ?? '',
        proxyDomains: next.proxyDomains ?? '',
        autoConnect: Boolean(next.autoConnect),
        trace: Boolean(next.trace),
      });
    },
    [backend],
  );

  const handleToggleTrace = useCallback(
    (enabled: boolean) => {
      void handleSave({ ...config, trace: enabled });
    },
    [config, handleSave],
  );

  const handleOpenHotspot = useCallback(() => setTab('hotspot'), []);
  const handleOpenSettings = useCallback(() => setTab('settings'), []);
  const handleClearLogs = useCallback(() => {
    void backend.doClearLogs();
  }, [backend]);
  const handleToggleAutoStart = useCallback(
    (enabled: boolean) => {
      void backend.doSetAutoStart(enabled);
    },
    [backend],
  );
  const handleHotspotQuickToggle = useCallback(() => {
    const supported = hotspot.status?.supported ?? true;
    if (hotspot.busy || !supported) return;
    if (hotspot.status?.running) {
      void hotspot.stop();
      return;
    }
    void hotspot.start({});
  }, [hotspot]);

  const modeInfos = state?.available ?? [];
  const apkInfo = modeInfos.find((m) => m.id === 'apk');
  const apkDisabled = !apkInfo || !apkInfo.available;

  const link = running ? state?.linkStatus : undefined;
  const activeErrorText =
    backend.apiError ||
    backend.lastError ||
    (link && !link.ok ? link.message : '');
  const errorTip = useMemo(() => diagnoseErrorTip(activeErrorText), [activeErrorText]);
  const errorLogCount = useMemo(
    () => backend.logs.reduce((n, e) => (e.level === 'error' ? n + 1 : n), 0),
    [backend.logs],
  );
  const streamText =
    backend.stream === 'open'
      ? '服务已连接'
      : backend.stream === 'retrying'
        ? '重连中…'
        : '连接中…';

  const loadingState = state === null;
  const heroDesc = loadingState
    ? '正在连接本地服务并同步设备状态…'
    : running
      ? link?.message || `正在通过 App 全隧道转发手机流量 · 已运行 ${formatDuration(state?.uptimeSecs ?? 0)}`
      : device?.ready
        ? `已检测到 ${device.model || device.serial}，免 Root 全量接管，随时可一键开启共享`
        : apkInfo?.unavailable || '请用 USB 数据线连接手机并开启「USB 调试」';

  return (
    <div className="shell">
      <aside className="sidebar">
        <div className="sidebar-top">
          <div className="brand">
            <span className="brand-mark" aria-hidden="true">
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.1" strokeLinecap="round" strokeLinejoin="round">
                <path d="M8 5v11" stroke="var(--down)" />
                <path d="M4.8 13.2 8 17l3.2-3.8" stroke="var(--down)" />
                <path d="M16 19V8" stroke="var(--up)" />
                <path d="M12.8 10.8 16 7l3.2 3.8" stroke="var(--up)" />
                <path d="M12 10.2 13.5 12 12 13.8 10.5 12Z" fill="var(--color-champagne)" stroke="none" />
              </svg>
            </span>
            <div>
              <h1 className="brand-title">反向网络共享</h1>
              <div className="brand-sub" aria-live="polite">
                <span className={`dot-live ${backend.stream}`} aria-hidden="true" />
                <span>{streamText}</span>
              </div>
            </div>
          </div>

          <nav className="nav" aria-label="主导航">
            <button
              type="button"
              className={`nav-item${tab === 'overview' ? ' active' : ''}`}
              aria-current={tab === 'overview' ? 'page' : undefined}
              onClick={() => setTab('overview')}
            >
              <span className="nav-left">
                <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                  <rect x="3" y="3" width="7" height="7" rx="1.5" />
                  <rect x="14" y="3" width="7" height="7" rx="1.5" />
                  <rect x="3" y="14" width="7" height="7" rx="1.5" />
                  <rect x="14" y="14" width="7" height="7" rx="1.5" />
                </svg>
                <span>总览控制台</span>
              </span>
              {running && <span className="tag tag-ok">运行中</span>}
            </button>

            <button
              type="button"
              className={`nav-item${tab === 'hotspot' ? ' active' : ''}`}
              aria-current={tab === 'hotspot' ? 'page' : undefined}
              onClick={() => setTab('hotspot')}
            >
              <span className="nav-left">
                <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                  <path d="M5 12.55a11 11 0 0 1 14.08 0" />
                  <path d="M8.53 16.11a6 6 0 0 1 6.95 0" />
                  <circle cx="12" cy="19.5" r="1" fill="currentColor" />
                </svg>
                <span>分享 WiFi</span>
              </span>
              {hotspot.status?.running && <span className="tag tag-ok">运行中</span>}
            </button>

            <button
              type="button"
              className={`nav-item${tab === 'logs' ? ' active' : ''}`}
              aria-current={tab === 'logs' ? 'page' : undefined}
              onClick={() => setTab('logs')}
            >
              <span className="nav-left">
                <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                  <path d="M4 6h16M4 12h16M4 18h10" />
                </svg>
                <span>实时日志</span>
              </span>
              <span className={`nav-count${errorLogCount > 0 ? ' nav-count-err' : ''}`}>
                {backend.logs.length}
              </span>
            </button>

            <button
              type="button"
              className={`nav-item${tab === 'settings' ? ' active' : ''}`}
              aria-current={tab === 'settings' ? 'page' : undefined}
              onClick={() => setTab('settings')}
            >
              <span className="nav-left">
                <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                  <circle cx="12" cy="12" r="3" />
                  <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.6.85 1 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1Z" />
                </svg>
                <span>偏好设置</span>
              </span>
            </button>
          </nav>
        </div>

        <div className="sidebar-foot">
          <div className="mini-device">
            <div className="mini-device-head">
              <span>当前设备</span>
              <span className={`tag ${device?.ready ? 'tag-ok' : 'tag-muted'}`}>
                {device?.ready ? '已就绪' : '未连接'}
              </span>
            </div>
            <div className="mini-device-name">
              {device ? device.model || device.serial : '等待 USB 接入'}
            </div>
            {device && (
              <div className="mini-device-meta">
                <span>Android {device.android || '—'}</span>
                <span>·</span>
                <span className="mono">{device.abi || '—'}</span>
              </div>
            )}
          </div>
          <div className="sidebar-tools">
            <button
              type="button"
              className="theme-toggle"
              onClick={() => setTheme((prev) => (prev === 'dark' ? 'light' : 'dark'))}
              title={theme === 'dark' ? '切换为浅色主题' : '切换为深色主题'}
            >
              {theme === 'dark' ? (
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                  <circle cx="12" cy="12" r="4" />
                  <path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41" />
                </svg>
              ) : (
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                  <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79Z" />
                </svg>
              )}
              <span>{theme === 'dark' ? '浅色模式' : '深色模式'}</span>
            </button>
            <div className="sidebar-ver">
              <span>{state?.version ? `v${state.version}` : ''}</span>
            </div>
          </div>
        </div>
      </aside>

      <main className="main">
        {backend.apiError && (
          <div className="alert alert-error" role="alert">
            <div className="alert-body">
              <strong>操作失败</strong>
              <span>{backend.apiError}</span>
            </div>
            <button type="button" className="btn btn-ghost" onClick={backend.clearApiError}>
              关闭
            </button>
          </div>
        )}

        {backend.adbError && (
          <div className="alert alert-error" role="alert">
            <div className="alert-body">
              <strong>adb 异常{backend.adbRestarting ? '（自动重启中）' : ''}</strong>
              <span>{backend.adbError}</span>
            </div>
          </div>
        )}

        {backend.lastError && backend.lastError !== backend.apiError && (
          <div className="alert alert-warn" role="alert">
            <div className="alert-body">
              <strong>提示</strong>
              <span>{backend.lastError}</span>
            </div>
          </div>
        )}

        {link && !link.ok && link.message && (
          <div className="alert alert-warn" role="alert">
            <div className="alert-body">
              <strong>链路异常</strong>
              <span>{link.message}</span>
            </div>
          </div>
        )}

        {errorTip && (
          <div className="alert alert-tip" role="note">
            <div className="alert-body alert-tip-body">
              <strong>排障建议 · {errorTip.title}</strong>
              <ol className="error-tip-list">
                {errorTip.steps.map((step) => (
                  <li key={step}>{step}</li>
                ))}
              </ol>
            </div>
          </div>
        )}

        {tab === 'overview' && (
          <>
            <section className={`hero${running ? ' hero-connected' : ''}`}>
              <div className="hero-left">
                <div className={`hero-orb ${backend.busy ? 'busy' : running ? 'on' : ''}`} aria-hidden="true">
                  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                    <path d="M12 2v10" />
                    <path d="M18.4 6.6a9 9 0 1 1-12.77.04" />
                  </svg>
                </div>
                <div className="hero-info">
                  <div className="hero-status-row">
                    <h2 className="hero-heading">
                      {backend.busy ? '正在切换状态…' : running ? '网络共享已开启' : '网络共享未开启'}
                    </h2>
                    <div className="hero-badges">
                      <span className={`tag ${running ? 'tag-ok' : 'tag-muted'}`}>
                        App 模式 · 免 Root
                      </span>
                      {(state?.activeCount ?? 0) > 1 && (
                        <span className="tag tag-lake">
                          {state?.activeCount} 台设备并发中
                        </span>
                      )}
                    </div>
                  </div>
                  <p className="hero-desc">{heroDesc}</p>
                </div>
              </div>

              <div className="hero-right">
                <button
                  type="button"
                  className={selectedRunning ? 'btn btn-danger btn-lg' : 'btn btn-primary btn-lg'}
                  onClick={handleToggle}
                  disabled={backend.busy || (!selectedRunning && apkDisabled)}
                  title={!selectedRunning && apkDisabled ? apkInfo?.unavailable : '快捷键：Ctrl + Enter'}
                >
                  {backend.busy ? '处理中…' : selectedRunning ? '断开共享' : '连接共享'}
                </button>
                {(state?.activeCount ?? 0) > 1 && (
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    disabled={backend.busy}
                    onClick={() => void backend.doStop({ mode: 'apk' })}
                  >
                    断开全部
                  </button>
                )}
                <span className="hero-shortcut" aria-hidden="true">
                  <kbd>Ctrl</kbd>+<kbd>Enter</kbd>
                </span>
              </div>
            </section>

            <div className="bento">
              <div className="bento-col">
                <DeviceCard
                  device={device}
                  devices={devices}
                  selectedSerial={serial}
                  onSelectSerial={setSerial}
                  onRefresh={backend.refreshDevices}
                  attachments={state?.attachments}
                  loading={loadingState}
                  running={running}
                  busy={backend.busy}
                  onCheckAttachments={backend.doCheckAttachments}
                  onUpdateAttachments={backend.doUpdateAttachments}
                  adbError={backend.adbError}
                  adbRestarting={backend.adbRestarting}
                  onToast={pushToast}
                />
                <HotspotMiniCard
                  status={hotspot.status}
                  running={hotspot.status?.running ?? false}
                  supported={hotspot.status?.supported ?? true}
                  busy={hotspot.busy}
                  clients={hotspot.status?.clients ?? 0}
                  maxClients={hotspot.status?.maxClients ?? 8}
                  shownError={hotspot.error || hotspot.status?.error || ''}
                  onToggle={handleHotspotQuickToggle}
                  onOpenFull={handleOpenHotspot}
                />
              </div>

              <StatsPanel
                stats={state?.stats}
                samples={samples}
                uptimeSecs={state?.uptimeSecs ?? 0}
                running={running}
                relayStatus={state?.relayStatus}
                onDiagnose={backend.doDiagnose}
                onOpenRoutingRules={handleOpenSettings}
              />
            </div>
          </>
        )}

        {tab === 'hotspot' && (
          <Suspense fallback={<div className="card tab-loading" role="status">正在加载无线中枢…</div>}>
            <HotspotCard hotspot={hotspot} />
          </Suspense>
        )}

        {tab === 'logs' && (
          <Suspense fallback={<div className="card tab-loading" role="status">正在加载实时日志…</div>}>
            <LogPanel
              logs={backend.logs}
              onClear={handleClearLogs}
              trace={Boolean(config.trace)}
              onToggleTrace={handleToggleTrace}
            />
          </Suspense>
        )}

        {tab === 'settings' && (
          <Suspense fallback={<div className="card tab-loading" role="status">正在加载偏好设置…</div>}>
            <SettingsPanel
              config={config}
              devices={devices}
              busy={backend.busy}
              autoStart={state?.autoStart ?? false}
              autoStartStale={state?.autoStartStale ?? false}
              onSave={handleSave}
              onToggleAutoStart={handleToggleAutoStart}
              onToast={pushToast}
            />
          </Suspense>
        )}
      </main>
      <ToastStack items={toasts} onDismiss={dismissToast} />
    </div>
  );
}
