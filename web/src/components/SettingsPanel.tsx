import { memo, useEffect, useMemo, useRef, useState } from 'react';
import {
  fetchDevicePackages,
  fetchRulesStatus,
  resetOnlineRules,
  updateOnlineRules,
} from '../api';
import { formatDateTime } from '../format';
import type { Config, DeviceInfo, RouteMode, RulesStatus } from '../types';
import type { ToastTone } from './Toast';
import { buildAgentMcpPrompt } from '../utils/agentPrompt';
import { copyToClipboard } from '../utils/clipboard';
import { RoutingRulesEditor } from './RoutingRulesEditor';

interface Props {
  config: Config;
  devices: DeviceInfo[];
  busy: boolean;
  autoStart: boolean;
  autoStartStale: boolean;
  onSave: (config: Config) => Promise<boolean> | boolean | void;
  onToggleAutoStart: (enabled: boolean) => void;
  onToast?: (text: string, tone?: ToastTone) => void;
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
    enableIPv6: Boolean(config.enableIPv6),
    bypassApps: config.bypassApps ?? '',
    directDomains: config.directDomains ?? '',
    proxyDomains: config.proxyDomains ?? '',
    autoConnect: Boolean(config.autoConnect),
    trace: Boolean(config.trace),
  };
}

function validateProxyAddrInput(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return '';
  if (trimmed.includes('://')) {
    try {
      const u = new URL(trimmed);
      const scheme = u.protocol.replace(':', '').toLowerCase();
      if (!['http', 'https', 'socks5', 'socks5h'].includes(scheme)) {
        return '仅支持 http / https / socks5 协议';
      }
      const portNum = Number(u.port);
      if (!u.hostname || !Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
        return '代理地址需包含合法主机与端口，如 socks5://user:pass@127.0.0.1:1080';
      }
      return '';
    } catch {
      return '代理地址格式非法，如 http://user:pass@127.0.0.1:7890';
    }
  }
  const m = /^([^:\s]+):(\d{1,5})$/.exec(trimmed);
  if (!m) {
    return '代理地址格式应为 host:port 或 http/socks5://[user:pass@]host:port';
  }
  const portNum = Number(m[2]);
  if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
    return '代理端口需在 1 至 65535 之间';
  }
  return '';
}

function parseBypassSet(raw: string): Set<string> {
  return new Set(
    raw
      .split(/[,;\s]+/)
      .map((s) => s.trim())
      .filter(Boolean),
  );
}

const ROUTE_MODES: { id: RouteMode; label: string; hint: string }[] = [
  { id: 'smart', label: '智能分流', hint: '常用国内应用与游戏直连，其余按本机代理环境自动分流（推荐）' },
  { id: 'proxy', label: '全局代理', hint: '全部流量统一经本机已配置的上游代理转发' },
  { id: 'direct', label: '纯直连', hint: '不接入本机代理，全部流量经电脑网卡直接出网' },
];

export const SettingsPanel = memo(function SettingsPanel({
  config,
  devices,
  busy,
  autoStart,
  autoStartStale,
  onSave,
  onToggleAutoStart,
  onToast,
}: Props) {
  const [draft, setDraft] = useState<Draft>(() => toDraft(config));
  const [savedNotice, setSavedNotice] = useState(false);
  const [promptCopied, setPromptCopied] = useState(false);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [showPromptBody, setShowPromptBody] = useState(false);
  const [devicePackages, setDevicePackages] = useState<string[]>([]);
  const [loadingPackages, setLoadingPackages] = useState(false);
  const [packagesError, setPackagesError] = useState('');
  const [pkgFilter, setPkgFilter] = useState('');
  const [rulesStatus, setRulesStatus] = useState<RulesStatus | null>(null);
  const [rulesBusy, setRulesBusy] = useState(false);
  const [rulesMsg, setRulesMsg] = useState<{ tone: 'ok' | 'err'; text: string } | null>(null);
  const [syncRev, setSyncRev] = useState(0);
  const syncedKey = useRef(JSON.stringify(toDraft(config)));
  const savedTimerRef = useRef<number | undefined>(undefined);
  const promptCopyTimerRef = useRef<number | undefined>(undefined);

  const agentMcpPrompt = useMemo(() => {
    const origin =
      typeof window !== 'undefined' && window.location?.origin
        ? window.location.origin
        : 'http://127.0.0.1:8787';
    return buildAgentMcpPrompt(origin);
  }, []);

  useEffect(() => {
    let alive = true;
    void fetchRulesStatus()
      .then((st) => {
        if (alive) setRulesStatus(st);
      })
      .catch(() => {
        // 静默忽略首次加载失败，用户可手动点击更新
      });
    return () => {
      alive = false;
      if (savedTimerRef.current !== undefined) window.clearTimeout(savedTimerRef.current);
      if (promptCopyTimerRef.current !== undefined) {
        window.clearTimeout(promptCopyTimerRef.current);
      }
    };
  }, []);

  const handleUpdateRules = async () => {
    if (rulesBusy) return;
    setRulesBusy(true);
    setRulesMsg(null);
    try {
      const st = await updateOnlineRules();
      setRulesStatus(st);
      const text = `规则库已热更新：${st.domainCount.toLocaleString()} 条域名，${st.cidrCount.toLocaleString()} 条网段`;
      setRulesMsg({ tone: 'ok', text });
      onToast?.(text, 'ok');
    } catch (err) {
      const text = err instanceof Error ? err.message : '更新分流规则库失败';
      setRulesMsg({ tone: 'err', text });
      onToast?.(text, 'err');
    } finally {
      setRulesBusy(false);
    }
  };

  const handleResetRules = async () => {
    if (rulesBusy) return;
    setRulesBusy(true);
    setRulesMsg(null);
    try {
      const st = await resetOnlineRules();
      setRulesStatus(st);
      setRulesMsg({ tone: 'ok', text: '已恢复内置精简规则' });
      onToast?.('已恢复内置精简分流规则', 'info');
    } catch (err) {
      const text = err instanceof Error ? err.message : '恢复内置规则失败';
      setRulesMsg({ tone: 'err', text });
      onToast?.(text, 'err');
    } finally {
      setRulesBusy(false);
    }
  };

  const handleCopyPrompt = () => {
    void copyToClipboard(agentMcpPrompt).then((ok) => {
      if (!ok) return;
      setPromptCopied(true);
      onToast?.('已复制 MCP 提示词到剪贴板', 'ok');
      if (promptCopyTimerRef.current !== undefined) {
        window.clearTimeout(promptCopyTimerRef.current);
      }
      promptCopyTimerRef.current = window.setTimeout(() => setPromptCopied(false), 1800);
    });
  };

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
  const proxyErr = validateProxyAddrInput(draft.proxyAddr);
  const hasErrors = Boolean(portErr || waitErr || proxyErr);
  const advancedOpen = showAdvanced || Boolean(portErr || waitErr);
  const bypassSet = useMemo(() => parseBypassSet(draft.bypassApps), [draft.bypassApps]);
  const filteredPackages = useMemo(() => {
    const q = pkgFilter.trim().toLowerCase();
    if (!q) return devicePackages;
    return devicePackages.filter((p) => p.toLowerCase().includes(q));
  }, [devicePackages, pkgFilter]);

  const handleLoadPackages = async () => {
    if (loadingPackages) return;
    setLoadingPackages(true);
    setPackagesError('');
    try {
      const list = await fetchDevicePackages(draft.serial || undefined);
      setDevicePackages(list);
      if (list.length === 0) {
        setPackagesError('未读取到第三方应用，请确认手机已连接并授权 USB 调试');
      }
    } catch (err) {
      setPackagesError(err instanceof Error ? err.message : '读取应用列表失败');
    } finally {
      setLoadingPackages(false);
    }
  };

  const toggleBypassPkg = (pkg: string) => {
    const next = new Set(bypassSet);
    if (next.has(pkg)) {
      next.delete(pkg);
    } else {
      next.add(pkg);
    }
    set('bypassApps', Array.from(next).join(', '));
  };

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
      enableIPv6: draft.enableIPv6,
      bypassApps: draft.bypassApps.trim(),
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
    onToast?.('偏好设置已保存', 'ok');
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

          <div className="settings-full-row">
            <RoutingRulesEditor
              routeMode={draft.routeMode}
              directDomains={draft.directDomains}
              proxyDomains={draft.proxyDomains}
              onChange={({ directDomains, proxyDomains }) => {
                setSavedNotice(false);
                setDraft((d) => ({ ...d, directDomains, proxyDomains }));
              }}
            />
          </div>

          <div className="settings-full-row">
            <div className="rules-sync-box">
              <div className="rules-sync-head">
                <div className="rules-sync-title">
                  <span className="field-label">开源分流规则库</span>
                  <span className={`tag ${rulesStatus?.usingExternal ? 'tag-ok' : 'tag-muted'}`}>
                    {rulesStatus?.usingExternal ? '已启用外部规则' : '内置精简规则'}
                  </span>
                </div>
                <div className="rules-sync-actions">
                  {rulesStatus?.usingExternal && (
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      disabled={rulesBusy}
                      onClick={() => void handleResetRules()}
                    >
                      恢复内置
                    </button>
                  )}
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    disabled={rulesBusy}
                    onClick={() => void handleUpdateRules()}
                  >
                    {rulesBusy ? '更新中…' : '在线更新规则库'}
                  </button>
                </div>
              </div>
              <span className="field-hint">
                {rulesStatus
                  ? `${rulesStatus.source} · ${rulesStatus.domainCount.toLocaleString()} 条国内域名 / ${rulesStatus.cidrCount.toLocaleString()} 条国内 IPv4 网段${
                      rulesStatus.updatedAt ? ` · 更新于 ${formatDateTime(rulesStatus.updatedAt)}` : ''
                    }（热生效，无需重连）`
                  : '支持从 Loyalsoldier/v2ray-rules-dat 与 17mon/china_ip_list 一键拉取最新中国大陆规则（热生效，无需重连）'}
              </span>
              {rulesMsg && (
                <span
                  className={rulesMsg.tone === 'err' ? 'field-error' : 'saved-pill'}
                  role={rulesMsg.tone === 'err' ? 'alert' : 'status'}
                >
                  {rulesMsg.text}
                </span>
              )}
            </div>
          </div>

          <label className="field">
            <span className="field-label">自定义上游代理</span>
            <input
              type="text"
              className={`input${proxyErr ? ' input-invalid' : ''}`}
              placeholder="留空自动探测，支持 http(s)/socks5://[user:pass@]host:port"
              value={draft.proxyAddr}
              disabled={draft.routeMode === 'direct'}
              onChange={(e) => set('proxyAddr', e.target.value)}
            />
            {proxyErr ? (
              <span className="field-error" role="alert">
                {proxyErr}
              </span>
            ) : (
              <span className="field-hint">支持 HTTP/SOCKS5 及账号密码鉴权（如 socks5://user:pass@127.0.0.1:1080）</span>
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

          <div className="settings-full-row settings-advanced">
            <button
              type="button"
              className="settings-advanced-toggle"
              aria-expanded={advancedOpen}
              onClick={() => setShowAdvanced((v) => !v)}
            >
              <span>高级网络参数（端口 / DNS / UDP / QUIC）</span>
              <span className="settings-advanced-arrow">{advancedOpen ? '收起 ▲' : '展开 ▼'}</span>
            </button>

            {advancedOpen && (
              <div className="settings-advanced-grid">
                <div className="field settings-toggle-group settings-full-row">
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
                  <label className="inline-check">
                    <input
                      type="checkbox"
                      checked={draft.enableIPv6}
                      onChange={(e) => set('enableIPv6', e.target.checked)}
                    />
                    <span>启用 IPv6 隧道与 AAAA 解析（宿主机具备公网 IPv6 时开启）</span>
                  </label>
                </div>

                <div className="field settings-full-row">
                  <div className="rules-sync-head">
                    <span className="field-label">分应用排除（重新连接后生效）</span>
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      disabled={loadingPackages || devices.length === 0}
                      title={devices.length === 0 ? '请先通过 USB 连接手机' : '从当前手机读取第三方应用包名'}
                      onClick={() => void handleLoadPackages()}
                    >
                      {loadingPackages ? '读取中…' : '读取手机应用列表'}
                    </button>
                  </div>
                  <textarea
                    className="input input-textarea mono"
                    rows={2}
                    placeholder="填排除走隧道的应用包名，逗号或换行分隔（如 com.example.bank, com.miui.screenrecorder）"
                    value={draft.bypassApps}
                    onChange={(e) => set('bypassApps', e.target.value)}
                  />
                  {packagesError && (
                    <span className="field-error" role="alert">
                      {packagesError}
                    </span>
                  )}
                  {devicePackages.length > 0 && (
                    <div className="bypass-pkg-panel">
                      <input
                        type="search"
                        className="input"
                        placeholder={`筛选已读取的 ${devicePackages.length} 个第三方应用包名…`}
                        value={pkgFilter}
                        onChange={(e) => setPkgFilter(e.target.value)}
                        aria-label="筛选手机应用包名"
                      />
                      <div className="bypass-pkg-grid" role="group" aria-label="手机已安装第三方应用">
                        {filteredPackages.slice(0, 80).map((pkg) => {
                          const active = bypassSet.has(pkg);
                          return (
                            <button
                              key={pkg}
                              type="button"
                              aria-pressed={active}
                              className={`bypass-pkg-chip${active ? ' active' : ''}`}
                              onClick={() => toggleBypassPkg(pkg)}
                              title={active ? '点击取消排除' : '点击加入排除列表'}
                            >
                              {active ? '✓' : '+'} {pkg}
                            </button>
                          );
                        })}
                      </div>
                      {filteredPackages.length > 80 && (
                        <span className="bypass-pkg-more">
                          仅展示前 80 项，可输入关键词精准筛选（当前匹配 {filteredPackages.length} 项）
                        </span>
                      )}
                    </div>
                  )}
                  <span className="field-hint">
                    被排除的应用将绕过 VPN 隧道，避免影响局域网投屏、本地调试或强风控金融 App。
                  </span>
                </div>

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
              </div>
            )}
          </div>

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

      <section className="card">
        <div className="card-head">
          <div className="ws-head-left">
            <h2 className="card-title">AI Agent 自动连接 MCP 提示词</h2>
            <span className="tag tag-lake">开发者 / 高级</span>
          </div>
          <div className="card-actions">
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              aria-expanded={showPromptBody}
              onClick={() => setShowPromptBody((v) => !v)}
            >
              {showPromptBody ? '收起预览' : '查看内容'}
            </button>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={handleCopyPrompt}
              aria-live="polite"
            >
              {promptCopied ? '已复制提示词 ✓' : '复制提示词'}
            </button>
          </div>
        </div>
        <p className="agent-prompt-desc">
          将提示词发给电脑上的 AI Agent（Claude Code / Cursor / Codex / Antigravity 等），自动识别客户端并引导通过 MCP 连接当前本地服务（不含会话令牌）。
        </p>
        {showPromptBody && (
          <pre className="agent-prompt-box mono" tabIndex={0} aria-label="AI Agent 连接 MCP 提示词内容">
            {agentMcpPrompt}
          </pre>
        )}
      </section>
    </div>
  );
});
