import { useEffect, useRef, useState } from 'react';
import type { Config, DeviceInfo } from '../types';

interface Props {
  config: Config;
  devices: DeviceInfo[];
  busy: boolean;
  autoStart: boolean;
  autoStartStale: boolean;
  onSave: (config: Config) => void;
  onToggleAutoStart: (enabled: boolean) => void;
}

type Draft = Omit<Config, 'mode'>;

function toDraft(config: Config): Draft {
  return {
    port: config.port,
    proxyPort: config.proxyPort,
    dns: config.dns,
    waitSec: config.waitSec,
    serial: config.serial,
  };
}

export function SettingsPanel({
  config,
  devices,
  busy,
  autoStart,
  autoStartStale,
  onSave,
  onToggleAutoStart,
}: Props) {
  const [draft, setDraft] = useState<Draft>(() => toDraft(config));
  // 只在外部配置真正变化时覆盖用户正在编辑的内容，
  // 否则每次 SSE 推送 state 都会把表单清空。
  const syncedKey = useRef(JSON.stringify(toDraft(config)));

  useEffect(() => {
    const next = toDraft(config);
    const key = JSON.stringify(next);
    if (key === syncedKey.current) return;
    syncedKey.current = key;
    setDraft(next);
  }, [config]);

  const set = <K extends keyof Draft>(key: K, value: Draft[K]) => {
    setDraft((d) => ({ ...d, [key]: value }));
  };

  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    const payload: Config = {
      ...config,
      mode: config.mode,
      port: Number(draft.port) || 0,
      proxyPort: Number(draft.proxyPort) || 0,
      waitSec: Number(draft.waitSec) || 0,
      dns: draft.dns.trim(),
      serial: draft.serial.trim(),
    };
    syncedKey.current = JSON.stringify(toDraft(payload));
    onSave(payload);
  };

  return (
    <section className="card">
      <div className="card-head">
        <h2 className="card-title">设置</h2>
        <span className="card-note">修改后需点「保存设置」才会生效</span>
      </div>

      <form className="settings-form" onSubmit={submit}>
        <div className="settings-switch-row">
          <div className="field">
            <span className="field-label">开机自启</span>
            <span className={`field-hint${autoStartStale ? ' field-hint-warn' : ''}`}>
              {!autoStart
                ? '开机后自动运行本程序（即时生效）'
                : autoStartStale
                  ? '已启用，但指向的是旧路径；关闭后重新开启即可更新'
                  : '已启用：开机后自动运行（即时生效）'}
            </span>
          </div>
          <button
            type="button"
            role="switch"
            aria-checked={autoStart}
            aria-label="开机自启"
            className={`switch${autoStart ? ' on' : ''}`}
            disabled={busy}
            onClick={() => onToggleAutoStart(!autoStart)}
          >
            <span className="switch-knob" />
          </button>
        </div>

        <label className="field">
          <span className="field-label">隧道端口</span>
          <input
            type="number"
            className="input"
            min={1}
            max={65535}
            value={draft.port}
            onChange={(e) => set('port', Number(e.target.value))}
            title="手机端隧道服务在电脑上的监听端口"
          />
          <span className="field-hint">电脑侧监听端口</span>
        </label>

        <label className="field">
          <span className="field-label">代理端口</span>
          <input
            type="number"
            className="input"
            min={1}
            max={65535}
            value={draft.proxyPort}
            onChange={(e) => set('proxyPort', Number(e.target.value))}
            title="电脑端 HTTP/SOCKS5 代理监听端口"
          />
          <span className="field-hint">HTTP/SOCKS5 端口</span>
        </label>

        <label className="field">
          <span className="field-label">上游 DNS</span>
          <input
            type="text"
            className="input"
            placeholder="留空自动探测"
            value={draft.dns}
            onChange={(e) => set('dns', e.target.value)}
            title="例如 1.1.1.1；留空由后端自动探测可用 DNS"
          />
          <span className="field-hint">留空自动探测</span>
        </label>

        <label className="field">
          <span className="field-label">等待设备秒数</span>
          <input
            type="number"
            className="input"
            min={0}
            max={600}
            value={draft.waitSec}
            onChange={(e) => set('waitSec', Number(e.target.value))}
            title="启动时等待手机就绪的最长秒数"
          />
          <span className="field-hint">启动等待上限</span>
        </label>

        <label className="field">
          <span className="field-label">设备序列号</span>
          {devices.length > 0 ? (
            <select
              className="select"
              value={draft.serial}
              onChange={(e) => set('serial', e.target.value)}
              title="多设备时指定使用哪一台"
            >
              <option value="">自动选择（第一台就绪设备）</option>
              {devices.map((d) => (
                <option key={d.serial} value={d.serial}>
                  {d.model || d.serial} · {d.serial}
                </option>
              ))}
            </select>
          ) : (
            <input
              type="text"
              className="input"
              placeholder="留空表示自动选择"
              value={draft.serial}
              onChange={(e) => set('serial', e.target.value)}
              title="多设备时指定使用哪一台"
            />
          )}
          <span className="field-hint">多设备时指定</span>
        </label>

        <div className="settings-actions">
          <button type="submit" className="btn btn-primary" disabled={busy}>
            {busy ? '保存中…' : '保存设置'}
          </button>
        </div>
      </form>
    </section>
  );
}
