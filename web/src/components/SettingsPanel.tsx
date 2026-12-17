import { memo, useEffect, useRef, useState } from 'react';
import type { Config, DeviceInfo } from '../types';
import { HotspotCard } from './HotspotCard';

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
    dns: config.dns,
    waitSec: config.waitSec,
    serial: config.serial,
  };
}

export const SettingsPanel = memo(function SettingsPanel({
  config,
  devices,
  busy,
  autoStart,
  autoStartStale,
  onSave,
  onToggleAutoStart,
}: Props) {
  const [draft, setDraft] = useState<Draft>(() => toDraft(config));
  const [savedNotice, setSavedNotice] = useState(false);
  const syncedKey = useRef(JSON.stringify(toDraft(config)));

  useEffect(() => {
    const next = toDraft(config);
    const key = JSON.stringify(next);
    if (key === syncedKey.current) return;
    syncedKey.current = key;
    setDraft(next);
  }, [config]);

  const dirty = JSON.stringify(draft) !== syncedKey.current;

  const set = <K extends keyof Draft>(key: K, value: Draft[K]) => {
    setSavedNotice(false);
    setDraft((d) => ({ ...d, [key]: value }));
  };

  const reset = () => {
    setSavedNotice(false);
    setDraft(toDraft(config));
  };

  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    const payload: Config = {
      ...config,
      mode: config.mode,
      port: Number(draft.port) || 0,
      waitSec: Number(draft.waitSec) || 0,
      dns: draft.dns.trim(),
      serial: draft.serial.trim(),
    };
    syncedKey.current = JSON.stringify(toDraft(payload));
    onSave(payload);
    setSavedNotice(true);
    window.setTimeout(() => setSavedNotice(false), 2000);
  };

  return (
    <div className="settings-page">
      <section className="card">
        <div className="card-head">
          <h2 className="card-title">偏好设置</h2>
          <span className="card-note">修改参数后点击「保存设置」生效</span>
        </div>

        <form className="settings-form" onSubmit={submit}>
          <div className="settings-switch-row">
            <div className="field">
              <span className="field-label">开机自动启动</span>
              <span className={`field-hint${autoStartStale ? ' field-hint-warn' : ''}`}>
                {!autoStart
                  ? '随系统登录自动运行（即时生效）'
                  : autoStartStale
                    ? '已启用但指向旧路径，关闭后重新打开即可刷新'
                    : '已启用：开机后自动在后台待命'}
              </span>
            </div>
            <button
              type="button"
              role="switch"
              aria-checked={autoStart}
              aria-label="开机自动启动"
              className={`switch${autoStart ? ' on' : ''}`}
              disabled={busy}
              onClick={() => onToggleAutoStart(!autoStart)}
            >
              <span className="switch-knob" />
            </button>
          </div>

          <label className="field">
            <span className="field-label">隧道监听端口</span>
            <input
              type="number"
              className="input"
              min={1}
              max={65535}
              value={draft.port}
              onChange={(e) => set('port', Number(e.target.value))}
            />
            <span className="field-hint">电脑中继与 adb reverse 转发端口（默认 31416）</span>
          </label>

          <label className="field">
            <span className="field-label">上游 DNS</span>
            <input
              type="text"
              className="input"
              placeholder="留空自动探测"
              value={draft.dns}
              onChange={(e) => set('dns', e.target.value)}
            />
            <span className="field-hint">如 223.5.5.5 或 1.1.1.1；留空由系统自动选择</span>
          </label>

          <label className="field">
            <span className="field-label">等待设备超时（秒）</span>
            <input
              type="number"
              className="input"
              min={0}
              max={300}
              value={draft.waitSec}
              onChange={(e) => set('waitSec', Number(e.target.value))}
            />
            <span className="field-hint">启动连接时等待手机就绪的最长时间</span>
          </label>

          <label className="field">
            <span className="field-label">目标设备序列号</span>
            {devices.length > 0 ? (
              <select
                className="select"
                value={draft.serial}
                onChange={(e) => set('serial', e.target.value)}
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
              />
            )}
            <span className="field-hint">同时连接多台手机时指定目标设备</span>
          </label>

          <div className="settings-actions">
            {savedNotice && !dirty && <span className="saved-pill">✓ 设置已保存</span>}
            {dirty && (
              <button type="button" className="btn btn-ghost" onClick={reset} disabled={busy}>
                还原更改
              </button>
            )}
            <button type="submit" className="btn btn-primary" disabled={busy || !dirty}>
              {dirty ? '保存设置' : '已保存'}
            </button>
          </div>
        </form>
      </section>

      <HotspotCard />

      <section className="card">
        <div className="card-head">
          <h2 className="card-title">本地安全与工作模式</h2>
          <span className="tag tag-ok">App 全隧道</span>
        </div>
        <div className="security-box">
          <div className="security-item">
            <span className="tag tag-ok">API 鉴权</span>
            <span>本地管理接口已启用 256-bit 随机会话令牌，拦截未授权进程与跨站调用。</span>
          </div>
          <div className="security-item">
            <span className="tag tag-lake">免 Root 隧道</span>
            <span>通过手机端 VpnService App 全量接管 TCP/UDP 流量，支持飞行模式使用，连接时自动检测并更新手机端安装包。</span>
          </div>
        </div>
      </section>
    </div>
  );
});
