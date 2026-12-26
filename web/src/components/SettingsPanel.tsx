import { memo, useEffect, useMemo, useRef, useState } from 'react';
import type { Config, DeviceInfo, RouteMode } from '../types';

interface Props {
  config: Config;
  devices: DeviceInfo[];
  busy: boolean;
  autoStart: boolean;
  autoStartStale: boolean;
  onSave: (config: Config) => Promise<boolean> | boolean | void;
  onToggleAutoStart: (enabled: boolean) => void;
}

type Draft = Required<Omit<Config, 'mode'>>;

function toDraft(config: Config): Draft {
  return {
    port: config.port,
    dns: config.dns ?? '',
    waitSec: config.waitSec,
    serial: config.serial ?? '',
    routeMode: config.routeMode ?? 'smart',
    proxyAddr: config.proxyAddr ?? '',
    udpDirect: Boolean(config.udpDirect),
    allowQUIC: Boolean(config.allowQUIC),
    directDomains: config.directDomains ?? '',
    proxyDomains: config.proxyDomains ?? '',
    autoConnect: Boolean(config.autoConnect),
    trace: Boolean(config.trace),
  };
}

const ROUTE_MODES: { id: RouteMode; label: string; hint: string }[] = [
  { id: 'smart', label: '智能分流', hint: '国内软件/游戏/银行直连，境外走代理（推荐）' },
  { id: 'proxy', label: '全局代理', hint: '全部流量统一走上游代理（绕过公司/校园网封锁）' },
  { id: 'direct', label: '纯直连', hint: '不接入本机代理，全部流量经电脑网卡直连' },
];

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
  const [syncRev, setSyncRev] = useState(0);
  const syncedKey = useRef(JSON.stringify(toDraft(config)));
  const savedTimerRef = useRef<number | undefined>(undefined);

  useEffect(() => {
    return () => {
      if (savedTimerRef.current !== undefined) window.clearTimeout(savedTimerRef.current);
    };
  }, []);

  useEffect(() => {
    const next = toDraft(config);
    const key = JSON.stringify(next);
    if (key === syncedKey.current) return;
    syncedKey.current = key;
    setSyncRev((r) => r + 1);
    setDraft(next);
  }, [config]);

  const dirty = useMemo(
    () => JSON.stringify(draft) !== syncedKey.current,
    [draft, syncRev],
  );

  const portErr =
    !Number.isInteger(draft.port) || draft.port < 1 || draft.port > 65535
      ? '端口需为 1 至 65535 之间的整数'
      : '';
  const waitErr =
    !Number.isInteger(draft.waitSec) || draft.waitSec < 0 || draft.waitSec > 300
      ? '超时时间需在 0 至 300 秒之间'
      : '';
  const proxyTrim = draft.proxyAddr.trim();
  const proxyErr =
    proxyTrim && !/^[^:\s]+:\d{1,5}$/.test(proxyTrim)
      ? '代理地址格式应为 host:port，如 127.0.0.1:7890'
      : '';
  const hasErrors = Boolean(portErr || waitErr || proxyErr);

  const set = <K extends keyof Draft>(key: K, value: Draft[K]) => {
    setSavedNotice(false);
    setDraft((d) => ({ ...d, [key]: value }));
  };

  const reset = () => {
    setSavedNotice(false);
    setDraft(toDraft(config));
  };

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (hasErrors || busy) return;
    const payload: Config = {
      ...config,
      mode: config.mode,
      port: Number(draft.port) || 0,
      waitSec: Number(draft.waitSec) || 0,
      dns: draft.dns.trim(),
      serial: draft.serial.trim(),
      routeMode: draft.routeMode,
      proxyAddr: draft.proxyAddr.trim(),
      udpDirect: draft.udpDirect,
      allowQUIC: draft.allowQUIC,
      directDomains: draft.directDomains.trim(),
      proxyDomains: draft.proxyDomains.trim(),
      autoConnect: draft.autoConnect,
      trace: draft.trace,
    };
    const ok = await onSave(payload);
    if (ok === false) return;
    syncedKey.current = JSON.stringify(toDraft(payload));
    setSyncRev((r) => r + 1);
    setSavedNotice(true);
    if (savedTimerRef.current !== undefined) window.clearTimeout(savedTimerRef.current);
    savedTimerRef.current = window.setTimeout(() => setSavedNotice(false), 2000);
  };

  return (
    <div className="settings-page">
      <section className="card">
        <div className="card-head">
          <h2 className="card-title">偏好设置</h2>
          <span className="card-note">修改参数后点击「保存设置」生效</span>
        </div>

        <form className="settings-form" onSubmit={(e) => void submit(e)}>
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

          <div className="settings-switch-row">
            <div className="field">
              <span className="field-label">插线自动连接</span>
              <span className="field-hint">检测到手机就绪时自动开启网络共享（手动断开后需重新插拔触发）</span>
            </div>
            <button
              type="button"
              role="switch"
              aria-checked={draft.autoConnect}
              aria-label="插线自动连接"
              className={`switch${draft.autoConnect ? ' on' : ''}`}
              disabled={busy}
              onClick={() => set('autoConnect', !draft.autoConnect)}
            >
              <span className="switch-knob" />
            </button>
          </div>

          <div className="settings-full-row">
            <div className="field">
              <span className="field-label">分流策略（重新连接后生效）</span>
              <div className="segmented" role="radiogroup" aria-label="分流策略">
                {ROUTE_MODES.map((m) => (
                  <button
                    key={m.id}
                    type="button"
                    role="radio"
                    aria-checked={draft.routeMode === m.id}
                    className={draft.routeMode === m.id ? 'seg-btn seg-btn-active' : 'seg-btn'}
                    onClick={() => set('routeMode', m.id)}
                  >
                    {m.label}
                  </button>
                ))}
              </div>
              <span className="field-hint">
                {ROUTE_MODES.find((m) => m.id === draft.routeMode)?.hint}
              </span>
            </div>
          </div>

          <label className="field">
            <span className="field-label">自定义上游代理</span>
            <input
              type="text"
              className={`input${proxyErr ? ' input-invalid' : ''}`}
              placeholder="留空自动探测（7890 / 7897 / 10809…）"
              value={draft.proxyAddr}
              disabled={draft.routeMode === 'direct'}
              onChange={(e) => set('proxyAddr', e.target.value)}
            />
            {proxyErr ? (
              <span className="field-error" role="alert">
                {proxyErr}
              </span>
            ) : (
              <span className="field-hint">手动指定本机 HTTP/SOCKS 混合代理地址</span>
            )}
          </label>

          <div className="field settings-toggle-group">
            <label className="inline-check">
              <input
                type="checkbox"
                checked={draft.udpDirect}
                onChange={(e) => set('udpDirect', e.target.checked)}
              />
              <span>UDP 强制直连（游戏 KCP / 语音低延迟）</span>
            </label>
            <label className="inline-check">
              <input
                type="checkbox"
                checked={draft.allowQUIC}
                onChange={(e) => set('allowQUIC', e.target.checked)}
              />
              <span>允许 QUIC（UDP 443，默认关闭以稳定分流）</span>
            </label>
          </div>

          <label className="field">
            <span className="field-label">自定义直连域名</span>
            <textarea
              className="input input-textarea mono"
              rows={2}
              placeholder="逗号或换行分隔，如 company.local, mygame.com"
              value={draft.directDomains}
              onChange={(e) => set('directDomains', e.target.value)}
            />
            <span className="field-hint">命中的域名后缀始终经电脑直连</span>
          </label>

          <label className="field">
            <span className="field-label">自定义代理域名</span>
            <textarea
              className="input input-textarea mono"
              rows={2}
              placeholder="逗号或换行分隔，如 bh3.com, mihoyo.com"
              value={draft.proxyDomains}
              disabled={draft.routeMode === 'direct'}
              onChange={(e) => set('proxyDomains', e.target.value)}
            />
            <span className="field-hint">优先级高于国内白名单，可绕过局域网封锁</span>
          </label>

          <label className="field">
            <span className="field-label">隧道监听端口</span>
            <input
              type="number"
              className={`input${portErr ? ' input-invalid' : ''}`}
              min={1}
              max={65535}
              value={draft.port}
              aria-invalid={Boolean(portErr)}
              aria-describedby={portErr ? 'err-port' : undefined}
              onChange={(e) => set('port', Number(e.target.value))}
            />
            {portErr ? (
              <span id="err-port" className="field-error" role="alert">
                {portErr}
              </span>
            ) : (
              <span className="field-hint">电脑中继与 adb reverse 转发端口（默认 31416）</span>
            )}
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
              className={`input${waitErr ? ' input-invalid' : ''}`}
              min={0}
              max={300}
              value={draft.waitSec}
              aria-invalid={Boolean(waitErr)}
              aria-describedby={waitErr ? 'err-wait' : undefined}
              onChange={(e) => set('waitSec', Number(e.target.value))}
            />
            {waitErr ? (
              <span id="err-wait" className="field-error" role="alert">
                {waitErr}
              </span>
            ) : (
              <span className="field-hint">启动连接时等待手机就绪的最长时间</span>
            )}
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
            {savedNotice && !dirty && (
              <span className="saved-pill" role="status" aria-live="polite">
                ✓ 设置已保存
              </span>
            )}
            {dirty && (
              <button type="button" className="btn btn-ghost" onClick={reset} disabled={busy}>
                还原更改
              </button>
            )}
            <button type="submit" className="btn btn-primary" disabled={busy || !dirty || hasErrors}>
              {dirty ? '保存设置' : '已保存'}
            </button>
          </div>
        </form>
      </section>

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
