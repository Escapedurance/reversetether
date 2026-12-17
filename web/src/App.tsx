import { useCallback, useEffect, useMemo, useState } from 'react';
import { useBackend } from './hooks/useBackend';
import { useHotspot } from './hooks/useHotspot';
import { useRateHistory } from './hooks/useRateHistory';
import { DeviceCard } from './components/DeviceCard';
import { HotspotCard } from './components/HotspotCard';
import { StatsPanel } from './components/StatsPanel';
import { LogPanel } from './components/LogPanel';
import { SettingsPanel } from './components/SettingsPanel';
import { formatDuration } from './format';
import type { Config } from './types';

type Tab = 'overview' | 'hotspot' | 'logs' | 'settings';

const DEFAULT_CONFIG: Config = {
  mode: 'apk',
  port: 31416,
  dns: '',
  waitSec: 30,
  serial: '',
};

export default function App() {
  const backend = useBackend();
  const hotspot = useHotspot();
  const { state } = backend;

  const [tab, setTab] = useState<Tab>('overview');
  const [serial, setSerial] = useState('');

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

  const device = useMemo(() => {
    if (!state) return null;
    const list = state.devices ?? [];
    if (serial) {
      const found = list.find((d) => d.serial === serial);
      if (found) return found;
    }
    return state.device ?? list[0] ?? null;
  }, [state, serial]);

  const samples = useRateHistory(state?.stats);

  const handleToggle = useCallback(() => {
    if (backend.busy) return;
    if (state?.running) {
      void backend.doStop({ mode: 'apk' });
      return;
    }
    void backend.doStart({
      mode: 'apk',
      port: config.port,
      dns: config.dns,
      waitSec: config.waitSec,
      serial: config.serial,
    });
  }, [backend, config, state?.running]);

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
    (next: Config) => {
      setSerial(next.serial);
      void backend.doSaveConfig({
        mode: 'apk',
        port: next.port,
        dns: next.dns,
        waitSec: next.waitSec,
        serial: next.serial,
      });
    },
    [backend],
  );

  const modeInfos = state?.available ?? [];
  const apkInfo = modeInfos.find((m) => m.id === 'apk');
  const apkDisabled = !apkInfo || !apkInfo.available;

  const running = state?.running ?? false;
  const link = running ? state?.linkStatus : undefined;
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

  const heroDesc = running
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
                <path d="M5 12.55a11 11 0 0 1 14.08 0" />
                <path d="M1.42 9a16 16 0 0 1 21.16 0" />
                <path d="M8.53 16.11a6 6 0 0 1 6.95 0" />
                <circle cx="12" cy="20" r="1.2" fill="currentColor" />
              </svg>
            </span>
            <div>
              <h1 className="brand-title">反向网络共享</h1>
              <div className="brand-sub">
                <span className={`dot-live ${backend.stream}`} />
                <span>{streamText}</span>
              </div>
            </div>
          </div>

          <nav className="nav" aria-label="主导航">
            <button
              type="button"
              className={`nav-item${tab === 'overview' ? ' active' : ''}`}
              onClick={() => setTab('overview')}
            >
              <span className="nav-left">
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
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
              onClick={() => setTab('hotspot')}
            >
              <span className="nav-left">
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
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
              onClick={() => setTab('logs')}
            >
              <span className="nav-left">
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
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
              onClick={() => setTab('settings')}
            >
              <span className="nav-left">
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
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
          <div className="sidebar-ver">
            <span>App 全隧道</span>
            <span>{state?.version ? `v${state.version}` : ''}</span>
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

        {tab === 'overview' && (
          <>
            <section className={`hero${running ? ' hero-connected' : ''}`}>
              <div className="hero-left">
                <div className={`hero-orb ${backend.busy ? 'busy' : running ? 'on' : ''}`}>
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
                    <span className={`tag ${running ? 'tag-ok' : 'tag-muted'}`}>
                      App 模式 · 免 Root
                    </span>
                  </div>
                  <p className="hero-desc">{heroDesc}</p>
                </div>
              </div>

              <div className="hero-right">
                <button
                  type="button"
                  className={running ? 'btn btn-danger btn-lg' : 'btn btn-primary btn-lg'}
                  onClick={handleToggle}
                  disabled={backend.busy || (!running && apkDisabled)}
                  title={!running && apkDisabled ? apkInfo?.unavailable : '快捷键：Ctrl + Enter'}
                >
                  {backend.busy ? '处理中…' : running ? '断开共享' : '连接共享'}
                </button>
              </div>
            </section>

            <div className="bento">
              <div className="bento-col">
                <DeviceCard
                  device={device}
                  devices={state?.devices ?? []}
                  selectedSerial={serial}
                  onSelectSerial={setSerial}
                  onRefresh={backend.refreshDevices}
                  attachments={state?.attachments}
                  running={running}
                  busy={backend.busy}
                  onCheckAttachments={backend.doCheckAttachments}
                  onUpdateAttachments={backend.doUpdateAttachments}
                  adbError={backend.adbError}
                  adbRestarting={backend.adbRestarting}
                />
                <HotspotCard hotspot={hotspot} compact onOpenFull={() => setTab('hotspot')} />
              </div>

              <StatsPanel
                stats={state?.stats}
                samples={samples}
                uptimeSecs={state?.uptimeSecs ?? 0}
                running={running}
              />
            </div>
          </>
        )}

        {tab === 'hotspot' && (
          <div className="settings-page">
            <HotspotCard hotspot={hotspot} />
          </div>
        )}

        {tab === 'logs' && <LogPanel logs={backend.logs} />}

        {tab === 'settings' && (
          <SettingsPanel
            config={config}
            devices={state?.devices ?? []}
            busy={backend.busy}
            autoStart={state?.autoStart ?? false}
            autoStartStale={state?.autoStartStale ?? false}
            onSave={handleSave}
            onToggleAutoStart={(enabled) => void backend.doSetAutoStart(enabled)}
          />
        )}
      </main>
    </div>
  );
}
