import { useCallback, useEffect, useMemo, useState } from 'react';
import { useBackend } from './hooks/useBackend';
import { useRateHistory } from './hooks/useRateHistory';
import { StatusBar } from './components/StatusBar';
import { DeviceCard } from './components/DeviceCard';
import { ModeSelector } from './components/ModeSelector';
import { StatsPanel } from './components/StatsPanel';
import { LogPanel } from './components/LogPanel';
import { SettingsPanel } from './components/SettingsPanel';
import type { Config, Mode } from './types';

const DEFAULT_CONFIG: Config = {
  mode: 'apk',
  port: 31416,
  dns: '',
  waitSec: 30,
  serial: '',
};

/** 顶部分段控件用的短名称；长名称留给模式卡，避免顶栏被撑开。 */
const MODE_LABEL: Record<Mode, string> = {
  apk: 'App 模式',
  root: 'Root 模式',
};

export default function App() {
  const backend = useBackend();
  const { state } = backend;

  const [mode, setMode] = useState<Mode>('apk');
  const [modeTouched, setModeTouched] = useState(false);
  const [serial, setSerial] = useState('');

  // 后端配置到达后同步默认值；用户手动改过模式后不再覆盖。
  // 序列号在「尚未选中」或「之前选中的设备已离线」时跟随后端当前选中的设备，
  // 避免拔掉旧手机换新手机后前端仍带着旧序列号发 /api/start 导致 409。
  useEffect(() => {
    if (!state) return;
    if (!modeTouched) setMode(state.config.mode === 'root' ? 'root' : 'apk');
    const list = state.devices ?? [];
    setSerial((prev) => {
      if (prev === '' || !list.some((d) => d.serial === prev)) {
        return state.config.serial ?? '';
      }
      return prev;
    });
  }, [state, modeTouched]);

  const config = useMemo<Config>(() => {
    const base = state?.config ?? DEFAULT_CONFIG;
    return { ...base, mode, serial };
  }, [state, mode, serial]);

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

  const handleModeChange = useCallback((next: Mode) => {
    setModeTouched(true);
    setMode(next);
  }, []);

  const handleToggle = useCallback(() => {
    if (backend.busy) return;
    if (state?.running) {
      void backend.doStop({ mode });
      return;
    }
    void backend.doStart({
      mode,
      port: config.port,
      dns: config.dns,
      waitSec: config.waitSec,
      serial: config.serial,
    });
  }, [backend, config, mode, state?.running]);

  // Ctrl+Enter 快速连接/断开；输入框里不劫持按键。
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
        mode: next.mode,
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
  const rootInfo = modeInfos.find((m) => m.id === 'root');
  const apkDisabled = !apkInfo || !apkInfo.available;
  const rootDisabled = !rootInfo || !rootInfo.available;

  // 当前所选模式不可用而另一种模式可用时，自动切换到可用模式。
  useEffect(() => {
    if (mode === 'root' && rootDisabled && !apkDisabled) {
      setModeTouched(false);
      setMode('apk');
    } else if (mode === 'apk' && apkDisabled && !rootDisabled) {
      setModeTouched(false);
      setMode('root');
    }
  }, [mode, apkDisabled, rootDisabled]);

  const modeOptions = [
    {
      id: 'apk' as Mode,
      label: MODE_LABEL.apk,
      disabled: apkDisabled,
      title: apkDisabled ? (apkInfo?.unavailable ?? 'App 模式不可用') : undefined,
    },
    {
      id: 'root' as Mode,
      label: MODE_LABEL.root,
      disabled: rootDisabled,
      title: rootDisabled ? (rootInfo?.unavailable ?? 'Root 模式不可用') : undefined,
    },
  ];

  const link = state?.running ? state.linkStatus : undefined;

  return (
    <div className="app">
      <StatusBar
        running={state?.running ?? false}
        busy={backend.busy}
        mode={mode}
        modeOptions={modeOptions}
        onModeChange={handleModeChange}
        onToggle={handleToggle}
        stream={backend.stream}
        version={state?.version ?? ''}
      />

      <main className="layout">
        {backend.apiError && (
          <div className="alert alert-error" role="alert">
            <span className="alert-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                <circle cx="12" cy="12" r="10" />
                <path d="m15 9-6 6M9 9l6 6" />
              </svg>
            </span>
            <div className="alert-body">
              <strong>操作失败</strong>
              <span>{backend.apiError}</span>
            </div>
            <button type="button" className="btn btn-ghost" onClick={backend.clearApiError}>
              知道了
            </button>
          </div>
        )}

        {backend.adbError && (
          <div className="alert alert-error" role="alert">
            <span className="alert-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                <circle cx="12" cy="12" r="10" />
                <path d="m15 9-6 6M9 9l6 6" />
              </svg>
            </span>
            <div className="alert-body">
              <strong>adb 无法通信{backend.adbRestarting ? '（正在自动重启）' : ''}</strong>
              <span>
                {backend.adbError}
                {backend.adbRestarting
                  ? '：程序正在重启 adb 服务端，请稍候几秒。'
                  : '：问题在电脑上而不是手机上，请关闭占用 adb 的其他工具（Android Studio、模拟器等）后重试。'}
              </span>
            </div>
          </div>
        )}

        {backend.lastError && backend.lastError !== backend.apiError && (
          <div className="alert alert-warn" role="alert">
            <span className="alert-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                <path d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0Z" />
                <path d="M12 9v4M12 17h.01" />
              </svg>
            </span>
            <div className="alert-body">
              <strong>后端错误</strong>
              <span>{backend.lastError}</span>
            </div>
          </div>
        )}

        {link && !link.ok && (
          <div className="alert alert-warn" role="alert">
            <span className="alert-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
                <path d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0Z" />
                <path d="M12 9v4M12 17h.01" />
              </svg>
            </span>
            <div className="alert-body">
              <strong>手机网络已中断</strong>
              <span>{link.message}</span>
            </div>
          </div>
        )}

        {link && link.ok && (
          <div className="alert alert-success" role="status">
            <span className="alert-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round">
                <path d="M20 6 9 17l-5-5" />
              </svg>
            </span>
            <div className="alert-body">
              <strong>共享正常</strong>
              <span>{link.message}</span>
            </div>
          </div>
        )}

        <div className="grid-2">
          <DeviceCard
            device={device}
            devices={state?.devices ?? []}
            selectedSerial={serial}
            onSelectSerial={setSerial}
            onRefresh={() => void backend.refreshDevices()}
            adbError={backend.adbError}
            adbRestarting={backend.adbRestarting}
          />
          <StatsPanel
            stats={state?.stats}
            samples={samples}
            uptimeSecs={state?.uptimeSecs ?? 0}
            running={state?.running ?? false}
          />
        </div>

        <ModeSelector
          mode={mode}
          infos={modeInfos}
          onSelect={handleModeChange}
          disabled={backend.busy || (state?.running ?? false)}
        />

        <SettingsPanel
          config={config}
          devices={state?.devices ?? []}
          busy={backend.busy}
          autoStart={state?.autoStart ?? false}
          autoStartStale={state?.autoStartStale ?? false}
          onSave={handleSave}
          onToggleAutoStart={(enabled) => void backend.doSetAutoStart(enabled)}
        />

        <LogPanel logs={backend.logs} />

        <footer className="footer">
          <span>反向网络共享 {state?.version ? `v${state.version}` : ''}</span>
          <span>
            {apkInfo?.available === false ? `App 模式不可用：${apkInfo.unavailable}` : null}
            {apkInfo?.available === false && rootInfo?.available === false ? ' · ' : null}
            {rootInfo?.available === false ? `Root 模式不可用：${rootInfo.unavailable}` : null}
          </span>
        </footer>
      </main>
    </div>
  );
}
