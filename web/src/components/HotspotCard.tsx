import { memo, useEffect, useMemo, useState } from 'react';
import { formatBytes, formatRate } from '../format';
import type { HotspotBackend } from '../hooks/useHotspot';
import {
  BAND_FULL_LABELS,
  BAND_LABELS,
  clientKind,
  evaluatePasswordStrength,
  generateRandomSSID,
  generateStrongPassword,
  PASSWORD_MAX,
  PASSWORD_MIN,
  PROFILE_TYPE_LABELS,
  QUICK_EMOJIS,
  SSID_MAX_BYTES,
  utf8Bytes,
  validate,
  type DrawerKey,
} from './hotspot/helpers';
import { DeviceKindIcon, EyeIcon, ShieldIcon, WifiIcon } from './hotspot/icons';
import { HotspotSidePanel } from './hotspot/HotspotSidePanel';

interface Props {
  hotspot: HotspotBackend;
  compact?: boolean;
  onOpenFull?: () => void;
}

export const HotspotCard = memo(function HotspotCard({ hotspot, compact = false, onOpenFull }: Props) {
  const {
    status,
    busy,
    error,
    clearError,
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
  } = hotspot;

  const [openDrawer, setOpenDrawer] = useState<DrawerKey>(null);
  const [ssid, setSsid] = useState('');
  const [password, setPassword] = useState('');
  const [band, setBand] = useState('auto');
  const [sourceId, setSourceId] = useState('');
  const [reveal, setReveal] = useState(false);
  const [passReveal, setPassReveal] = useState(false);
  const [copiedKey, setCopiedKey] = useState('');
  const [savedTip, setSavedTip] = useState(false);
  const [savingConfig, setSavingConfig] = useState(false);
  const [elevatingMsg, setElevatingMsg] = useState('');

  // 网络增强参数
  const [proxyPort, setProxyPort] = useState('7899');
  const [proxyUpstream, setProxyUpstream] = useState('');
  const [dnsPreset, setDnsPreset] = useState('system');
  const [dnsCustom, setDnsCustom] = useState('');
  const [dnsAdBlock, setDnsAdBlock] = useState(true);
  const [wiredPublic, setWiredPublic] = useState('');
  const [wiredPrivate, setWiredPrivate] = useState('');

  useEffect(() => {
    if (!copiedKey) return;
    const t = window.setTimeout(() => setCopiedKey(''), 1800);
    return () => window.clearTimeout(t);
  }, [copiedKey]);

  useEffect(() => {
    if (!savedTip) return;
    const t = window.setTimeout(() => setSavedTip(false), 2200);
    return () => window.clearTimeout(t);
  }, [savedTip]);

  useEffect(() => {
    if (!status) return;
    if (status.dns?.enabled) {
      if (status.dns.preset) setDnsPreset(status.dns.preset);
      if (status.dns.customDns) setDnsCustom(status.dns.customDns);
      setDnsAdBlock(status.dns.adBlock);
    }
    if (status.wiredAdapters?.length) {
      if (!wiredPublic) {
        const defPub =
          status.wiredAdapters.find((a) => a.guid === status.wired.publicGuid) ||
          status.wiredAdapters.find((a) => a.connected && a.mediaType === 'wifi') ||
          status.wiredAdapters.find((a) => a.connected);
        if (defPub) setWiredPublic(defPub.guid);
      }
      if (!wiredPrivate) {
        const defPriv =
          status.wiredAdapters.find((a) => a.guid === status.wired.privateGuid) ||
          status.wiredAdapters.find((a) => a.mediaType === 'ethernet' && a.guid !== wiredPublic);
        if (defPriv) setWiredPrivate(defPriv.guid);
      }
    }
  }, [status, wiredPublic, wiredPrivate]);

  const running = status?.running ?? false;
  const supported = status?.supported ?? true;
  const isAdmin = status?.isAdmin ?? false;
  const isSelfEngine = status?.engine === 'self';
  const natMode = status?.natMode ?? '';
  const engineLabel =
    isSelfEngine
      ? natMode === 'winnat'
        ? '自研路由 v2 · WinNAT'
        : '自研路由 v2'
      : natMode === 'winnat'
        ? '系统热点 · WinNAT 接管'
        : '系统热点';
  const router = status?.router;
  const security = router?.security ?? {
    hostShield: true,
    guestIsolation: false,
    encryptedDns: true,
    rebindingDefense: true,
  };
  const trimmedSsid = ssid.trim();
  const effectiveSsid = trimmedSsid || status?.ssid || '';
  const effectivePass = password || status?.passphrase || '';
  const formError =
    running || compact
      ? ''
      : trimmedSsid || password
        ? validate(effectiveSsid, effectivePass)
        : '';
  const shownError = formError || error || status?.error || '';
  const clients = status?.clients ?? 0;
  const maxClients = status?.maxClients ?? 8;
  const clientList = status?.clientList ?? [];
  const activeSsid = trimmedSsid || status?.ssid || '';
  const activePass = password || status?.passphrase || '';
  const supportedBands = useMemo(
    () => (status?.supportedBands?.length ? status.supportedBands : ['auto', '2.4', '5']),
    [status?.supportedBands],
  );

  const copyText = (key: string, text: string) => {
    if (!text) return;
    void navigator.clipboard?.writeText(text).then(() => setCopiedKey(key));
  };

  const toggle = () => {
    if (busy || !supported) return;
    if (running) {
      void stop();
      return;
    }
    if (formError) return;
    void start(
      compact
        ? {}
        : {
            ssid: trimmedSsid || password ? effectiveSsid : '',
            password: trimmedSsid || password ? effectivePass : '',
            band: band || 'auto',
            sourceId,
          },
    );
  };

  const persistCredentials = async (nextSsid: string, nextPass: string) => {
    const cleanSsid = nextSsid.trim();
    if (validate(cleanSsid, nextPass)) return;
    setSavingConfig(true);
    const ok = await saveConfig({
      ssid: cleanSsid,
      password: nextPass,
      band: band || 'auto',
      sourceId,
    });
    setSavingConfig(false);
    if (ok) {
      setSavedTip(true);
    }
  };

  const handleSaveConfig = () => {
    if (busy || savingConfig || running || formError) return;
    const targetSsid = trimmedSsid || status?.ssid || '';
    const targetPass = password || status?.passphrase || '';
    void persistCredentials(targetSsid, targetPass);
  };

  const handleElevate = async () => {
    const ok = await elevate();
    if (ok) {
      setElevatingMsg('已通过系统授权启动管理员实例，当前窗口即将自动交接…');
    }
  };

  const appendEmoji = (emoji: string) => {
    const base = ssid || status?.ssid || 'MyWiFi';
    const next = `${base}${emoji}`;
    if (utf8Bytes(next) <= SSID_MAX_BYTES) {
      setSsid(next);
      if (!password && status?.passphrase) {
        setPassword(status.passphrase);
      }
    }
  };

  const handleRandomSsid = () => {
    const nextSsid = generateRandomSSID();
    const nextPass = password || status?.passphrase || generateStrongPassword(20);
    setSsid(nextSsid);
    setPassword(nextPass);
    void persistCredentials(nextSsid, nextPass);
  };

  const handleRandomPassword = () => {
    const nextSsid = trimmedSsid || status?.ssid || generateRandomSSID();
    const nextPass = generateStrongPassword(20);
    setSsid(nextSsid);
    setPassword(nextPass);
    setReveal(true);
    void persistCredentials(nextSsid, nextPass);
  };

  const handleRandomCredentials = () => {
    const nextSsid = generateRandomSSID();
    const nextPass = generateStrongPassword(20);
    setSsid(nextSsid);
    setPassword(nextPass);
    setReveal(true);
    void persistCredentials(nextSsid, nextPass);
  };

  const toggleDrawer = (key: Exclude<DrawerKey, null>) => {
    setOpenDrawer((prev) => (prev === key ? null : key));
  };

  const copyShareBundle = () => {
    if (!activeSsid) return;
    const lines = [`Wi-Fi 名称：${activeSsid}`];
    if (activePass) lines.push(`密码：${activePass}`);
    if (status?.proxyBridge?.running) {
      lines.push(`代理地址：${status.proxyBridge.listenAddr}`);
      lines.push(`PAC：${status.proxyBridge.pacUrl}`);
    }
    copyText('bundle', lines.join('\n'));
  };

  /* ==================== 首页紧凑卡片（总览控制台） ==================== */
  if (compact) {
    const bandTag = BAND_LABELS[status?.band || 'auto'] || '自动';
    const traffic = status?.traffic;
    return (
      <section className={`card hotspot-mini${running ? ' on' : ''}`}>
        <div className="hotspot-mini-top">
          <div className="hotspot-mini-id">
            <span className={`hotspot-badge ${busy ? 'busy' : running ? 'on' : ''}`}>
              <WifiIcon />
            </span>
            <div className="hotspot-mini-text">
              <div className="hotspot-mini-title-row">
                <h2 className="card-title">分享 WiFi</h2>
                <span
                  role="status"
                  aria-atomic="true"
                  className={`tag ${running ? 'tag-ok' : 'tag-muted'}`}
                >
                  {busy ? '切换中…' : running ? `${clients}/${maxClients} 台` : '未开启'}
                </span>
                {running && status?.band && status.band !== 'auto' && (
                  <span className="tag tag-info">{bandTag}</span>
                )}
              </div>
              <p className="hotspot-mini-sub">
                {!supported
                  ? status?.error || '当前电脑不支持分享 WiFi'
                  : running
                    ? `${status?.ssid || '系统热点'} · ↓ ${formatRate(traffic?.downSpeed ?? 0)} · ↑ ${formatRate(traffic?.upSpeed ?? 0)}`
                    : status?.ssid
                      ? `预设热点：${status.ssid}`
                      : '将电脑网络广播为无线热点'}
              </p>
            </div>
          </div>

          {supported && (
            <button
              type="button"
              role="switch"
              aria-checked={running}
              aria-label="分享 WiFi 开关"
              className={`switch${running ? ' on' : ''}`}
              disabled={busy || status === null}
              onClick={toggle}
            >
              <span className="switch-knob" />
            </button>
          )}
        </div>

        {shownError && (
          <div className="hotspot-inline-error" role="alert">
            {shownError}
          </div>
        )}

        {onOpenFull && (
          <div className="hotspot-mini-foot">
            <span className="hotspot-mini-hint">
              {status?.dns?.active && status.dns.adBlock
                ? `去广告已拦截 ${status.dns.blockedQueries} 次`
                : status?.proxyBridge?.running
                  ? `代理共享 ${status.proxyBridge.listenAddr}`
                  : '扫码直连 · 设备管控 · 网络增强'}
            </span>
            <button type="button" className="hotspot-link-btn" onClick={onOpenFull}>
              无线中枢 →
            </button>
          </div>
        )}
      </section>
    );
  }

  /* ==================== 独立「分享 WiFi」空间双栏 Bento 工作台 ==================== */
  const ssidBytes = utf8Bytes(trimmedSsid);
  const passChars = Array.from(password).length;
  const passStrength = useMemo(() => evaluatePasswordStrength(password), [password]);
  const traffic = status?.traffic;
  const dns = status?.dns;
  const proxy = status?.proxyBridge;
  const wired = status?.wired;
  const profiles = status?.profiles ?? [];
  const wiredAdapters = status?.wiredAdapters ?? [];
  const slotDots = Math.min(Math.max(maxClients, 1), 8);

  return (
    <div className="ws-page">
      {/* 1. 顶部广播舞台（Broadcast Stage） */}
      <section className={`ws-stage${running ? ' live' : ''}`}>
        <div className="ws-stage-left">
          <div className={`ws-beacon ${busy ? 'busy' : running ? 'live' : ''}`} aria-hidden="true">
            <span className="ws-beacon-ring ws-ring-1" />
            <span className="ws-beacon-ring ws-ring-2" />
            <span className="ws-beacon-core">
              <WifiIcon />
            </span>
          </div>

          <div className="ws-stage-meta">
            <div className="ws-stage-title-row">
              <h2 className="ws-stage-title">
                {busy
                  ? '正在切换无线状态…'
                  : running
                    ? status?.ssid || '无线热点运行中'
                    : '无线共享已待命'}
              </h2>
              <span
                role="status"
                aria-atomic="true"
                className={`tag ${running ? 'tag-ok' : supported ? 'tag-muted' : 'tag-warn'}`}
              >
                {!supported ? '不可用' : running ? (isSelfEngine ? engineLabel : BAND_FULL_LABELS[status?.band || 'auto'] || '广播中') : '未广播'}
              </span>
              {running && !isSelfEngine && natMode === 'winnat' && (
                <span className="tag tag-info">WinNAT 已接管</span>
              )}
              {running && natMode === 'none' && (
                <span className="tag tag-warn">NAT 未就绪</span>
              )}
            </div>

            <div className="ws-stage-sub">
              {!supported ? (
                <span>{status?.error || '当前电脑没有可共享的网络连接'}</span>
              ) : running ? (
                <>
                  <span>来源：{status?.sourceName || '自动'}</span>
                  {status?.gatewayIp && (
                    <>
                      <span className="ws-sep">·</span>
                      <span className="mono">网关 {status.gatewayIp}</span>
                    </>
                  )}
                  {router?.mtu ? (
                    <>
                      <span className="ws-sep">·</span>
                      <span className="mono">MTU {router.mtu}</span>
                    </>
                  ) : null}
                  {router && router.healCount > 0 ? (
                    <>
                      <span className="ws-sep">·</span>
                      <span>自愈 {router.healCount} 次</span>
                    </>
                  ) : null}
                  <span className="ws-sep">·</span>
                  <span className="ws-slot-dots" aria-label={`已连接 ${clients} / ${maxClients} 台设备`}>
                    {Array.from({ length: slotDots }, (_, i) => (
                      <i key={i} className={`ws-dot${i < clients ? ' on' : ''}`} />
                    ))}
                    <span className="ws-slot-text mono">{clients}/{maxClients}</span>
                  </span>
                </>
              ) : (
                <span>选择共享来源与频段后即可广播，支持手机免密扫码接入、单设备管控与局域网代理共享</span>
              )}
            </div>
          </div>
        </div>

        <div className="ws-stage-right">
          {running && (
            <div className="ws-speed-pill" aria-label="热点实时速率">
              <span className="ws-speed-item down mono">↓ {formatRate(traffic?.downSpeed ?? 0)}</span>
              <span className="ws-speed-divider" />
              <span className="ws-speed-item up mono">↑ {formatRate(traffic?.upSpeed ?? 0)}</span>
            </div>
          )}

          {isAdmin ? (
            <span className="ws-priv-pill admin" title="已具备系统管理员权限，全部高阶控制可用">
              <ShieldIcon />
              <span>高阶已解锁</span>
            </span>
          ) : (
            <button
              type="button"
              className="ws-priv-pill"
              disabled={busy}
              onClick={() => void handleElevate()}
              title="当前为普通权限；点击以管理员身份重启，解锁设备禁网、去广告 DNS 与有线共享"
            >
              <ShieldIcon />
              <span>解锁高阶</span>
            </button>
          )}

          <button
            type="button"
            className={running ? 'btn btn-danger btn-lg' : 'btn btn-primary btn-lg'}
            onClick={toggle}
            disabled={busy || !supported || status === null || Boolean(formError)}
          >
            {busy ? '处理中…' : running ? '停止广播' : '开启热点'}
          </button>
        </div>
      </section>

      {elevatingMsg && (
        <div className="alert alert-ok" role="status">
          <div className="alert-body">
            <strong>正在切换管理员实例</strong>
            <span>{elevatingMsg}</span>
          </div>
        </div>
      )}

      {shownError && (
        <div className="alert alert-warn" role="alert">
          <div className="alert-body">
            <strong>无线共享提示</strong>
            <span>{shownError}</span>
          </div>
          {!isAdmin && (
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={busy}
              onClick={() => void handleElevate()}
            >
              以管理员身份重启
            </button>
          )}
          {error && (
            <button type="button" className="btn btn-ghost" onClick={clearError}>
              关闭
            </button>
          )}
        </div>
      )}

      {/* 2. 主体空间双栏 Bento 工作台 */}
      <div className="ws-bento">
        {/* ==================== 左主栏：配置/实时遥测 + 在线设备 ==================== */}
        <div className="ws-col-main">
          {/* 左上：未开启时直接编辑配置；开启后切换为精简遥测与凭证条 */}
          <section className="card ws-panel">
            <div className="card-head">
              <h3 className="card-title">{running ? '当前广播概况' : '无线参数配置'}</h3>
              {running ? (
                <span className="card-note">停止广播后可修改网络名、密码或频段</span>
              ) : (
                <div className="ws-config-head-actions">
                  <button
                    type="button"
                    className="btn-inline btn-inline-accent"
                    disabled={busy || savingConfig || !supported}
                    onClick={handleRandomCredentials}
                    title="同时生成并自动保存随机热点账号与 20 位高熵防破解密码"
                  >
                    一键随机账号密码
                  </button>
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    disabled={busy || savingConfig || !supported || Boolean(formError)}
                    onClick={handleSaveConfig}
                  >
                    {savingConfig ? '保存中…' : savedTip ? '已保存 ✓' : '保存配置'}
                  </button>
                </div>
              )}
            </div>

            {running ? (
              <div className="ws-live-grid">
                <div className="ws-live-tile down">
                  <span className="ws-live-lbl">↓ 客户端下行</span>
                  <strong className="ws-live-val mono">{formatRate(traffic?.downSpeed ?? 0)}</strong>
                  <span className="ws-live-sub mono">累计 {formatBytes(traffic?.bytesRecv ?? 0)}</span>
                </div>
                <div className="ws-live-tile up">
                  <span className="ws-live-lbl">↑ 客户端上行</span>
                  <strong className="ws-live-val mono">{formatRate(traffic?.upSpeed ?? 0)}</strong>
                  <span className="ws-live-sub mono">累计 {formatBytes(traffic?.bytesSent ?? 0)}</span>
                </div>
                <div className="ws-live-tile neutral">
                  <span className="ws-live-lbl">自研路由 v2 引擎</span>
                  <strong className="ws-live-val mono">
                    {router && router.dnsAvgLatencyMs > 0
                      ? `DNS ${router.dnsAvgLatencyMs < 1 ? '<1' : router.dnsAvgLatencyMs.toFixed(1)} ms`
                      : router?.dnsDoTActive
                        ? 'DoT 加密就绪'
                        : '健康运行'}
                  </strong>
                  <span className="ws-live-sub">
                    {[
                      router?.dnsCacheHits ? `缓存命中 ${router.dnsCacheHits}` : null,
                      security.encryptedDns ? 'DoT 加密' : null,
                      security.hostShield ? '主机防护' : null,
                      security.guestIsolation ? '访客隔离' : null,
                      dns?.active && dns.adBlock ? `拦截 ${dns.blockedQueries} 广告` : null,
                    ]
                      .filter(Boolean)
                      .join(' · ') || '智能竞速 DNS · 自适应 MTU · 自愈守护'}
                  </span>
                </div>
              </div>
            ) : (
              <div className="ws-config-stack">
                <div className="ws-config-row">
                  <label className="field">
                    <span className="field-label-row">
                      <span className="field-label">共享来源网络</span>
                      <span className="field-counter">{profiles.length} 个可用</span>
                    </span>
                    <select
                      className="select"
                      value={sourceId}
                      disabled={busy || !supported}
                      onChange={(e) => setSourceId(e.target.value)}
                    >
                      <option value="">自动</option>
                      {profiles.map((p) => (
                        <option key={p.id} value={p.id} disabled={!p.sharable}>
                          {`[${PROFILE_TYPE_LABELS[p.type] || p.type}] ${p.name}${p.adapterName && p.adapterName !== p.name ? ` · ${p.adapterName}` : ''}${!p.sharable ? '（受限）' : ''}`}
                        </option>
                      ))}
                    </select>
                  </label>

                  <div className="field">
                    <span className="field-label-row">
                      <span className="field-label">发射频段</span>
                      <span className="field-counter">{BAND_FULL_LABELS[band || 'auto'] || '自动'}</span>
                    </span>
                    <div className="ws-seg" role="radiogroup" aria-label="发射频段">
                      {(['auto', '2.4', '5', '6'] as const).map((b) => {
                        const avail = supportedBands.includes(b);
                        const active = (band || 'auto') === b;
                        return (
                          <button
                            key={b}
                            type="button"
                            role="radio"
                            aria-checked={active}
                            className={`ws-seg-btn${active ? ' active' : ''}`}
                            disabled={busy || !supported || !avail}
                            onClick={() => setBand(b)}
                            title={avail ? BAND_FULL_LABELS[b] : '无线网卡不支持此频段'}
                          >
                            {BAND_LABELS[b]}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                </div>

                <div className="ws-config-row">
                  <label className="field">
                    <span className="field-label-row">
                      <span className="field-label">热点名称 (SSID)</span>
                      <span className="ws-pass-meta">
                        <button
                          type="button"
                          className="btn-inline btn-inline-accent"
                          disabled={busy || !supported}
                          onClick={handleRandomSsid}
                          title="生成随机热点账号（不暴露电脑名）"
                        >
                          随机账号
                        </button>
                        <span className={`field-counter mono${ssidBytes > SSID_MAX_BYTES ? ' bad' : ''}`}>
                          {ssidBytes}/{SSID_MAX_BYTES} B
                        </span>
                      </span>
                    </span>
                    <input
                      type="text"
                      className="input"
                      placeholder={status?.ssid ? `留空沿用：${status.ssid}` : '输入中文、英文、Emoji 或点击随机账号'}
                      value={ssid}
                      disabled={busy || !supported}
                      onChange={(e) => setSsid(e.target.value)}
                    />
                    <div className="ws-emoji-row">
                      {QUICK_EMOJIS.map((em) => (
                        <button
                          key={em}
                          type="button"
                          className="ws-emoji"
                          disabled={busy || !supported}
                          onClick={() => appendEmoji(em)}
                          title={`添加 ${em}`}
                        >
                          {em}
                        </button>
                      ))}
                    </div>
                  </label>

                  <label className="field">
                    <span className="field-label-row">
                      <span className="field-label">连接密码</span>
                      <span className="ws-pass-meta">
                        <button
                          type="button"
                          className="btn-inline btn-inline-accent"
                          disabled={busy || !supported}
                          onClick={handleRandomPassword}
                          title="生成 20 位含大小写、数字与符号的高熵防破解密码"
                        >
                          随机防破解密码
                        </button>
                        <span
                          className={`field-counter mono${
                            passChars > 0 && (passChars < PASSWORD_MIN || passChars > PASSWORD_MAX) ? ' bad' : ''
                          }`}
                        >
                          {passChars}/{PASSWORD_MAX}
                        </span>
                      </span>
                    </span>
                    <div className="input-wrap">
                      <input
                        type={reveal ? 'text' : 'password'}
                        className="input input-with-btn"
                        placeholder={status?.passphrase ? '留空沿用系统密码' : '8 至 63 位字符，推荐随机防破解密码'}
                        value={password}
                        disabled={busy || !supported}
                        onChange={(e) => setPassword(e.target.value)}
                      />
                      <button
                        type="button"
                        className="input-eye"
                        onClick={() => setReveal((v) => !v)}
                        aria-label={reveal ? '隐藏密码' : '显示密码'}
                      >
                        <EyeIcon open={reveal} />
                      </button>
                    </div>
                    <div className="ws-pass-foot">
                      {passStrength ? (
                        <span className={`ws-strength ${passStrength.level}`}>
                          {passStrength.label} · {passStrength.bits} bit
                        </span>
                      ) : (
                        <span className="field-hint">仅写入内存/系统热点配置，不额外明文落盘</span>
                      )}
                    </div>
                  </label>
                </div>
              </div>
            )}
          </section>

          {/* 左下：已接入设备实时管控列表 */}
          <section className="card ws-panel ws-clients-card">
            <div className="card-head">
              <div className="ws-head-left">
                <h3 className="card-title">已接入设备</h3>
                <span className={`tag ${clients > 0 ? 'tag-ok' : 'tag-muted'}`}>
                  {clients} / {maxClients} 台
                </span>
              </div>
              <span className="card-note">
                {isAdmin ? '支持按设备实时暂停 / 恢复上网' : '显示在线设备信息；解锁高阶后可单设备禁网'}
              </span>
            </div>

            {!running ? (
              <div className="ws-empty">
                <p className="ws-empty-title">开启热点后，接入设备会实时出现在这里</p>
                <p className="ws-empty-sub">自动识别设备名称、局域网 IP、MAC 地址与硬件厂商</p>
              </div>
            ) : clientList.length === 0 ? (
              <div className="ws-empty">
                <p className="ws-empty-title">等待设备连入…</p>
                <p className="ws-empty-sub">用手机相机扫描右侧「Wi-Fi 通行证」二维码即可一键连接</p>
              </div>
            ) : (
              <div className="ws-client-list">
                {clientList.map((c) => {
                  const kind = clientKind(c);
                  return (
                    <div key={c.mac || c.ip} className={`ws-client-item${c.blocked ? ' blocked' : ''}`}>
                      <span className={`ws-client-avatar ${c.blocked ? 'blocked' : ''}`}>
                        <DeviceKindIcon kind={kind} />
                      </span>

                      <div className="ws-client-body">
                        <div className="ws-client-top">
                          <span className="ws-client-name">{c.hostName || c.vendor || '未知设备'}</span>
                          {c.vendor && <span className="ws-vendor-chip">{c.vendor}</span>}
                          {c.blocked && <span className="tag tag-warn">已禁网</span>}
                        </div>
                        <div className="ws-client-sub mono">
                          <span>{c.ip || 'DHCP 分配中…'}</span>
                          <span className="ws-sep">·</span>
                          <span>{c.mac}</span>
                        </div>
                      </div>

                      <div className="ws-client-ctrl">
                        {isAdmin ? (
                          <button
                            type="button"
                            className={`ws-access-btn${c.blocked ? ' blocked' : ''}`}
                            disabled={busy || !c.ip}
                            onClick={() => void setClientBlocked(c.mac, c.ip, !c.blocked)}
                          >
                            {c.blocked ? '恢复上网' : '禁止上网'}
                          </button>
                        ) : (
                          <button
                            type="button"
                            className="ws-access-btn ghost"
                            disabled={busy}
                            onClick={() => void handleElevate()}
                          >
                            提权管控
                          </button>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </section>
        </div>

        {/* ==================== 右辅栏：常驻 Wi-Fi 扫码通行证 + 4 条可折叠增强抽屉 ==================== */}
        <HotspotSidePanel
          running={running}
          busy={busy}
          isAdmin={isAdmin}
          isSelfEngine={isSelfEngine}
          activeSsid={activeSsid}
          activePass={activePass}
          passReveal={passReveal}
          setPassReveal={setPassReveal}
          copiedKey={copiedKey}
          copyText={copyText}
          copyShareBundle={copyShareBundle}
          openDrawer={openDrawer}
          toggleDrawer={toggleDrawer}
          security={security}
          router={router}
          dns={dns}
          dnsPreset={dnsPreset}
          setDnsPreset={setDnsPreset}
          dnsCustom={dnsCustom}
          setDnsCustom={setDnsCustom}
          dnsAdBlock={dnsAdBlock}
          setDnsAdBlock={setDnsAdBlock}
          proxy={proxy}
          proxyPort={proxyPort}
          setProxyPort={setProxyPort}
          proxyUpstream={proxyUpstream}
          setProxyUpstream={setProxyUpstream}
          wired={wired}
          wiredAdapters={wiredAdapters}
          wiredPublic={wiredPublic}
          setWiredPublic={setWiredPublic}
          wiredPrivate={wiredPrivate}
          setWiredPrivate={setWiredPrivate}
          configureSecurity={configureSecurity}
          configureDNS={configureDNS}
          configureProxy={configureProxy}
          startWired={startWired}
          stopWired={stopWired}
          handleElevate={handleElevate}
        />
      </div>
    </div>
  );
});
