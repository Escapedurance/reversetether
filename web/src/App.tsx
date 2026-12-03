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
  mode: 'proxy',
  port: 8888,
  proxyPort: 7890,
  dns: '',
  waitSec: 30,
  serial: '',
};

/** 顶部分段控件用的短名称；长名称留给模式卡，避免顶栏被撑开。 */
const MODE_LABEL: Record<Mode, string> = {
  proxy: '代理模式',
  tunnel: '全隧道模式',
};

export default function App() {
  const backend = useBackend();
  const { state } = backend;

  const [mode, setMode] = useState<Mode>('proxy');
  const [modeTouched, setModeTouched] = useState(false);
  const [serial, setSerial] = useState('');

  // 后端配置到达后同步默认值；用户手动改过模式后不再覆盖。
  useEffect(() => {
    if (!state) return;
    if (!modeTouched) setMode(state.config.mode === 'tunnel' ? 'tunnel' : 'proxy');
    setSerial((prev) => (prev === '' ? state.config.serial ?? '' : prev));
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
      proxyPort: config.proxyPort,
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
        proxyPort: next.proxyPort,
        dns: next.dns,
        waitSec: next.waitSec,
        serial: next.serial,
      });
    },
    [backend],
  );

  const modeInfos = state?.available ?? [];
  const proxyInfo = modeInfos.find((m) => m.id === 'proxy');
  const tunnelInfo = modeInfos.find((m) => m.id === 'tunnel');
  const tunnelDisabled = !tunnelInfo || !tunnelInfo.available;
  const proxyDisabled = !!proxyInfo && !proxyInfo.available;

  // 后端判定隧道模式不可用时，自动回落到代理模式，避免停留在无法启动的状态。
  useEffect(() => {
    if (mode === 'tunnel' && tunnelDisabled) {
      setModeTouched(false);
      setMode('proxy');
    }
  }, [mode, tunnelDisabled]);

  const modeOptions = [
    {
      id: 'proxy' as Mode,
      label: MODE_LABEL.proxy,
      disabled: proxyDisabled,
      title: proxyDisabled ? (proxyInfo?.unavailable ?? '代理模式不可用') : undefined,
    },
    {
      id: 'tunnel' as Mode,
      label: MODE_LABEL.tunnel,
      disabled: tunnelDisabled,
      title: tunnelDisabled ? (tunnelInfo?.unavailable ?? '隧道模式不可用') : undefined,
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
              ✕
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
              ✕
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

        {backend.lastError && (
          <div className="alert alert-warn" role="alert">
            <span className="alert-icon" aria-hidden="true">
              !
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
              !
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
              ✓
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
            proxyAddr={state?.proxyAddr ?? ''}
            socksAddr={state?.socksAddr ?? ''}
            phoneProxy={state?.phoneProxy ?? ''}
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
            {proxyInfo?.available === false ? `代理模式不可用：${proxyInfo.unavailable}` : null}
            {tunnelInfo?.available === false ? `隧道模式不可用：${tunnelInfo.unavailable}` : null}
          </span>
        </footer>
      </main>
    </div>
  );
}
