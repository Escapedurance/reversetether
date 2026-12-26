import { memo } from 'react';
import type {
  DNSProtectionStatus,
  HotspotDNSOptions,
  HotspotProxyOptions,
  ProxyBridgeStatus,
  RouterSecurityConfig,
  RouterTelemetry,
  WiredAdapter,
  WiredRouterStatus,
} from '../../types';
import { WifiQrCode } from '../WifiQrCode';
import { DNS_PRESETS, type DrawerKey } from './helpers';
import { ChevronIcon, CopyIcon, EthernetIcon, EyeIcon, ProxyIcon, ShieldIcon } from './icons';

export interface HotspotSidePanelProps {
  running: boolean;
  busy: boolean;
  isAdmin: boolean;
  isSelfEngine: boolean;
  activeSsid: string;
  activePass: string;
  passReveal: boolean;
  setPassReveal: (updater: (v: boolean) => boolean) => void;
  copiedKey: string | null;
  copyText: (key: string, value: string) => void;
  copyShareBundle: () => void;
  openDrawer: DrawerKey;
  toggleDrawer: (key: Exclude<DrawerKey, null>) => void;
  security: RouterSecurityConfig;
  router?: RouterTelemetry;
  dns?: DNSProtectionStatus;
  dnsPreset: string;
  setDnsPreset: (val: string) => void;
  dnsCustom: string;
  setDnsCustom: (val: string) => void;
  dnsAdBlock: boolean;
  setDnsAdBlock: (val: boolean) => void;
  proxy?: ProxyBridgeStatus;
  proxyPort: string;
  setProxyPort: (val: string) => void;
  proxyUpstream: string;
  setProxyUpstream: (val: string) => void;
  wired?: WiredRouterStatus;
  wiredAdapters: WiredAdapter[];
  wiredPublic: string;
  setWiredPublic: (val: string) => void;
  wiredPrivate: string;
  setWiredPrivate: (val: string) => void;
  configureSecurity: (cfg: RouterSecurityConfig) => Promise<void>;
  configureDNS: (req: HotspotDNSOptions) => Promise<void>;
  configureProxy: (req: HotspotProxyOptions) => Promise<void>;
  startWired: (publicGuid: string, privateGuid: string) => Promise<void>;
  stopWired: () => Promise<void>;
  handleElevate: () => Promise<void>;
}

const IPV4_RE = /^(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/;

function validateCustomDns(raw: string): string {
  const parts = raw
    .split(/[\s,;，；]+/)
    .map((s) => s.trim())
    .filter(Boolean);
  if (parts.length === 0) return '请输入至少一个 IPv4 地址，如 223.5.5.5';
  const bad = parts.find((p) => !IPV4_RE.test(p));
  return bad ? `无效的 IPv4 地址：${bad}` : '';
}

function validateProxyPort(raw: string): string {
  const n = Number(raw);
  if (!raw.trim() || !Number.isInteger(n) || n < 1024 || n > 65535) {
    return '监听端口需为 1024 至 65535 之间的整数';
  }
  return '';
}

export const HotspotSidePanel = memo(function HotspotSidePanel(props: HotspotSidePanelProps) {
  const {
    running,
    busy,
    isAdmin,
    isSelfEngine,
    activeSsid,
    activePass,
    passReveal,
    setPassReveal,
    copiedKey,
    copyText,
    copyShareBundle,
    openDrawer,
    toggleDrawer,
    security,
    router,
    dns,
    dnsPreset,
    setDnsPreset,
    dnsCustom,
    setDnsCustom,
    dnsAdBlock,
    setDnsAdBlock,
    proxy,
    proxyPort,
    setProxyPort,
    proxyUpstream,
    setProxyUpstream,
    wired,
    wiredAdapters,
    wiredPublic,
    setWiredPublic,
    wiredPrivate,
    setWiredPrivate,
    configureSecurity,
    configureDNS,
    configureProxy,
    startWired,
    stopWired,
    handleElevate,
  } = props;

  const dnsCustomErr = dnsPreset === 'custom' ? validateCustomDns(dnsCustom) : '';
  const proxyPortErr = !proxy?.running ? validateProxyPort(proxyPort) : '';

  return (
    <div className="ws-col-side">
      {/* 右上：Wi-Fi 访客通行证（扫码即连，无需切 Tab） */}
      <section className={`card ws-pass-card${running ? ' live' : ''}`}>
        <div className="ws-pass-head">
          <div>
            <span className="ws-pass-eyebrow">WI-FI PASS</span>
            <h3 className="ws-pass-ssid" title={activeSsid}>
              {activeSsid || '未设置名称'}
            </h3>
          </div>
          <button
            type="button"
            className="btn-inline btn-inline-accent"
            disabled={!activeSsid}
            onClick={copyShareBundle}
          >
            {copiedKey === 'bundle' ? '已复制分享文本' : '复制凭证'}
          </button>
        </div>

        <div className="ws-pass-qr">
          <WifiQrCode ssid={activeSsid} password={activePass} size={174} />
        </div>

        <div className="ws-pass-creds">
          <div className="ws-pass-row">
            <span className="ws-pass-lbl">密码</span>
            <div className="ws-pass-val-box">
              <span className="ws-pass-val mono">
                {activePass ? (passReveal ? activePass : '••••••••') : '未读取'}
              </span>
              {activePass && (
                <>
                  <button
                    type="button"
                    className="icon-btn"
                    onClick={() => setPassReveal((v) => !v)}
                    aria-label={passReveal ? '隐藏密码' : '显示密码'}
                  >
                    <EyeIcon open={passReveal} />
                  </button>
                  <button
                    type="button"
                    className="icon-btn"
                    onClick={() => copyText('pass', activePass)}
                    aria-label="复制密码"
                  >
                    <CopyIcon copied={copiedKey === 'pass'} />
                  </button>
                </>
              )}
            </div>
          </div>
          <p className="ws-pass-tip">
            {running ? '打开手机相机对准上方二维码即可连网' : '开启热点后扫码免输密码加入'}
          </p>
        </div>
      </section>

      {/* 右下：网络增强模块（紧凑手风琴，点击展开配置） */}
      <section className="card ws-modules-card">
        <div className="card-head">
          <h3 className="card-title">网络增强</h3>
          <span className="card-note">按需展开配置</span>
        </div>

        <div className="ws-modules">
          {/* 模块 0：现代零信任安全防护与加密 DNS（v2 引擎） */}
          <div
            className={`ws-mod${openDrawer === 'security' ? ' open' : ''}${
              security.hostShield || security.guestIsolation || security.encryptedDns ? ' active' : ''
            }`}
          >
            <button
              type="button"
              className="ws-mod-head"
              aria-expanded={openDrawer === 'security'}
              onClick={() => toggleDrawer('security')}
            >
              <span
                className={`ws-mod-icon${
                  security.hostShield || security.guestIsolation || security.encryptedDns ? ' on' : ''
                }`}
              >
                <ShieldIcon />
              </span>
              <span className="ws-mod-text">
                <span className="ws-mod-title">安全防护与加密加速</span>
                <span className="ws-mod-desc">
                  {[
                    security.hostShield ? '主机防护' : null,
                    security.guestIsolation ? '访客隔离' : null,
                    security.encryptedDns ? 'DoT 加密' : null,
                    security.rebindingDefense ? '防重绑定' : null,
                  ]
                    .filter(Boolean)
                    .join(' · ') || '全部已关闭'}
                </span>
              </span>
              <span
                className={`ws-mod-dot${
                  security.hostShield || security.guestIsolation || security.encryptedDns ? ' on' : ''
                }`}
              />
              <ChevronIcon open={openDrawer === 'security'} />
            </button>

            {openDrawer === 'security' && (
              <div className="ws-mod-body">
                <label className="ws-check">
                  <input
                    type="checkbox"
                    checked={security.hostShield}
                    disabled={busy}
                    onChange={(e) =>
                      void configureSecurity({ ...security, hostShield: e.target.checked })
                    }
                  />
                  <span>主机高危端口防护（阻断热点设备访问本机 SMB/RDP/WinRM）</span>
                </label>
                <label className="ws-check">
                  <input
                    type="checkbox"
                    checked={security.guestIsolation}
                    disabled={busy}
                    onChange={(e) =>
                      void configureSecurity({ ...security, guestIsolation: e.target.checked })
                    }
                  />
                  <span>访客隔离模式（禁止热点设备探测本机其他服务端口）</span>
                </label>
                <label className="ws-check">
                  <input
                    type="checkbox"
                    checked={security.encryptedDns}
                    disabled={busy}
                    onChange={(e) =>
                      void configureSecurity({ ...security, encryptedDns: e.target.checked })
                    }
                  />
                  <span>上游 DNS-over-TLS 加密 + 120ms 并发竞速与本地缓存</span>
                </label>
                <label className="ws-check">
                  <input
                    type="checkbox"
                    checked={security.rebindingDefense}
                    disabled={busy}
                    onChange={(e) =>
                      void configureSecurity({ ...security, rebindingDefense: e.target.checked })
                    }
                  />
                  <span>防 DNS 重绑定攻击（拦截公网域名解析出私网/回环 IP）</span>
                </label>
                {router && (
                  <div className="ws-mini-stat">
                    <span>缓存命中 <strong className="mono">{router.dnsCacheHits}</strong></span>
                    <span>重绑定拦截 <strong className="mono">{router.rebindingBlocked}</strong></span>
                  </div>
                )}
              </div>
            )}
          </div>

          {/* 模块 1：广告拦截与 DNS */}
          <div className={`ws-mod${openDrawer === 'dns' ? ' open' : ''}${dns?.active ? ' active' : ''}`}>
            <button
              type="button"
              className="ws-mod-head"
              aria-expanded={openDrawer === 'dns'}
              onClick={() => toggleDrawer('dns')}
            >
              <span className={`ws-mod-icon${dns?.active ? ' on' : ''}`}>
                <ShieldIcon />
              </span>
              <span className="ws-mod-text">
                <span className="ws-mod-title">去广告与自定义 DNS</span>
                <span className="ws-mod-desc">
                  {dns?.active
                    ? dns.adBlock
                      ? `已拦截 ${dns.blockedQueries} 次 · ${dns.upstream || '过滤中'}`
                      : `DNS 已切至 ${dns.upstream}`
                    : '全网过滤 App 广告域名与自定义解析'}
                </span>
              </span>
              <span className={`ws-mod-dot${dns?.active ? ' on' : ''}`} />
              <ChevronIcon open={openDrawer === 'dns'} />
            </button>

            {openDrawer === 'dns' && (
              <div className="ws-mod-body">
                {!isAdmin && !isSelfEngine && (
                  <div className="ws-admin-inline">
                    <span>需要管理员权限修改网卡 DNS</span>
                    <button type="button" className="btn-inline btn-inline-accent" onClick={() => void handleElevate()}>
                      立即提权
                    </button>
                  </div>
                )}

                <div className="ws-preset-grid">
                  {DNS_PRESETS.map((p) => (
                    <button
                      key={p.id}
                      type="button"
                      className={`ws-preset-chip${dnsPreset === p.id ? ' active' : ''}`}
                      disabled={busy}
                      onClick={() => setDnsPreset(p.id)}
                    >
                      <span>{p.name}</span>
                      <small className="mono">{p.ip}</small>
                    </button>
                  ))}
                </div>

                {dnsPreset === 'custom' && (
                  <div className="field">
                    <input
                      type="text"
                      className={`input mono${dnsCustomErr ? ' input-invalid' : ''}`}
                      placeholder="输入 IPv4，如 223.5.5.5, 119.29.29.29"
                      value={dnsCustom}
                      disabled={busy}
                      aria-invalid={Boolean(dnsCustomErr)}
                      onChange={(e) => setDnsCustom(e.target.value)}
                    />
                    {dnsCustomErr && (
                      <span className="field-error" role="alert">
                        {dnsCustomErr}
                      </span>
                    )}
                  </div>
                )}

                <label className="ws-check">
                  <input
                    type="checkbox"
                    checked={dnsAdBlock}
                    disabled={busy}
                    onChange={(e) => setDnsAdBlock(e.target.checked)}
                  />
                  <span>同时拦截常见 App 与网页广告域名</span>
                </label>

                {dns?.active && dns.adBlock && (
                  <div className="ws-mini-stat">
                    <span>已拦截 <strong>{dns.blockedQueries}</strong> 次</span>
                    <span>总查询 <strong className="mono">{dns.totalQueries}</strong></span>
                  </div>
                )}

                {dns?.error && <div className="hotspot-inline-error">{dns.error}</div>}

                <div className="ws-mod-actions">
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    disabled={
                      busy ||
                      Boolean(dnsCustomErr) ||
                      (!isAdmin && !(running && isSelfEngine))
                    }
                    onClick={() =>
                      void configureDNS({
                        enabled: true,
                        preset: dnsPreset,
                        customDns: dnsCustom.trim(),
                        adBlock: dnsAdBlock,
                      })
                    }
                  >
                    {dns?.active ? '更新配置' : '立即启用'}
                  </button>
                  {dns?.active && (
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      disabled={busy}
                      onClick={() => void configureDNS({ enabled: false, preset: 'system', adBlock: false })}
                    >
                      恢复自动
                    </button>
                  )}
                </div>
              </div>
            )}
          </div>

          {/* 模块 2：本机代理桥接 */}
          <div className={`ws-mod${openDrawer === 'proxy' ? ' open' : ''}${proxy?.running ? ' active' : ''}`}>
            <button
              type="button"
              className="ws-mod-head"
              aria-expanded={openDrawer === 'proxy'}
              onClick={() => toggleDrawer('proxy')}
            >
              <span className={`ws-mod-icon${proxy?.running ? ' on' : ''}`}>
                <ProxyIcon />
              </span>
              <span className="ws-mod-text">
                <span className="ws-mod-title">本机代理桥接</span>
                <span className="ws-mod-desc">
                  {proxy?.running
                    ? `${proxy.listenAddr} → ${proxy.upstream}`
                    : '将本机 Clash 等代理通过局域网与 PAC 共享'}
                </span>
              </span>
              <span className={`ws-mod-dot${proxy?.running ? ' on' : ''}`} />
              <ChevronIcon open={openDrawer === 'proxy'} />
            </button>

            {openDrawer === 'proxy' && (
              <div className="ws-mod-body">
                <div className="ws-inline-fields">
                  <label className="field">
                    <span className="field-label">监听端口</span>
                    <input
                      type="number"
                      className={`input mono${proxyPortErr ? ' input-invalid' : ''}`}
                      min={1024}
                      max={65535}
                      value={proxyPort}
                      disabled={busy || proxy?.running}
                      aria-invalid={Boolean(proxyPortErr)}
                      onChange={(e) => setProxyPort(e.target.value)}
                    />
                  </label>
                  <label className="field">
                    <span className="field-label">上游代理</span>
                    <input
                      type="text"
                      className="input mono"
                      placeholder="留空自动探测"
                      value={proxyUpstream}
                      disabled={busy || proxy?.running}
                      onChange={(e) => setProxyUpstream(e.target.value)}
                    />
                  </label>
                </div>

                {proxy?.running && (
                  <div className="ws-copy-box">
                    <div className="ws-copy-line">
                      <span>代理</span>
                      <code className="mono">{proxy.listenAddr}</code>
                      <button
                        type="button"
                        className="btn-inline btn-inline-accent"
                        onClick={() => copyText('proxy-addr', proxy.listenAddr)}
                      >
                        {copiedKey === 'proxy-addr' ? '已复制' : '复制'}
                      </button>
                    </div>
                    <div className="ws-copy-line">
                      <span>PAC</span>
                      <code className="mono">{proxy.pacUrl}</code>
                      <button
                        type="button"
                        className="btn-inline btn-inline-accent"
                        onClick={() => copyText('proxy-pac', proxy.pacUrl)}
                      >
                        {copiedKey === 'proxy-pac' ? '已复制' : '复制'}
                      </button>
                    </div>
                  </div>
                )}

                {proxyPortErr && (
                  <span className="field-error" role="alert">
                    {proxyPortErr}
                  </span>
                )}

                {proxy?.error && <div className="hotspot-inline-error">{proxy.error}</div>}

                <div className="ws-mod-actions">
                  {proxy?.running ? (
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      disabled={busy}
                      onClick={() => void configureProxy({ enabled: false })}
                    >
                      关闭桥接
                    </button>
                  ) : (
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={busy || Boolean(proxyPortErr)}
                      onClick={() =>
                        void configureProxy({
                          enabled: true,
                          port: Number(proxyPort) || 7899,
                          upstream: proxyUpstream.trim(),
                        })
                      }
                    >
                      开启代理桥接
                    </button>
                  )}
                </div>
              </div>
            )}
          </div>

          {/* 模块 3：有线网口共享 */}
          <div className={`ws-mod${openDrawer === 'wired' ? ' open' : ''}${wired?.running ? ' active' : ''}`}>
            <button
              type="button"
              className="ws-mod-head"
              aria-expanded={openDrawer === 'wired'}
              onClick={() => toggleDrawer('wired')}
            >
              <span className={`ws-mod-icon${wired?.running ? ' on' : ''}`}>
                <EthernetIcon />
              </span>
              <span className="ws-mod-text">
                <span className="ws-mod-title">有线网口共享</span>
                <span className="ws-mod-desc">
                  {wired?.running
                    ? `${wired.publicName || '来源'} → ${wired.privateName || '有线口'}`
                    : '将 Wi-Fi 等网络经电脑物理网口输出'}
                </span>
              </span>
              <span className={`ws-mod-dot${wired?.running ? ' on' : ''}`} />
              <ChevronIcon open={openDrawer === 'wired'} />
            </button>

            {openDrawer === 'wired' && (
              <div className="ws-mod-body">
                {!isAdmin && (
                  <div className="ws-admin-inline">
                    <span>需要管理员权限配置系统 ICS 共享</span>
                    <button type="button" className="btn-inline btn-inline-accent" onClick={() => void handleElevate()}>
                      立即提权
                    </button>
                  </div>
                )}

                <label className="field">
                  <span className="field-label">联网来源（公网侧）</span>
                  <select
                    className="select"
                    value={wiredPublic}
                    disabled={busy || wired?.running}
                    onChange={(e) => setWiredPublic(e.target.value)}
                  >
                    <option value="">选择来源网卡…</option>
                    {wiredAdapters.map((a) => (
                      <option key={a.guid} value={a.guid}>
                        {`${a.name}${a.connected ? ' · 已连接' : ''}`}
                      </option>
                    ))}
                  </select>
                </label>

                <label className="field">
                  <span className="field-label">输出网口（私网侧）</span>
                  <select
                    className="select"
                    value={wiredPrivate}
                    disabled={busy || wired?.running}
                    onChange={(e) => setWiredPrivate(e.target.value)}
                  >
                    <option value="">选择输出有线网口…</option>
                    {wiredAdapters
                      .filter((a) => a.guid !== wiredPublic)
                      .map((a) => (
                        <option key={a.guid} value={a.guid}>
                          {a.name}
                        </option>
                      ))}
                  </select>
                </label>

                {wired?.error && <div className="hotspot-inline-error">{wired.error}</div>}

                <div className="ws-mod-actions">
                  {wired?.running ? (
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      disabled={busy || !isAdmin}
                      onClick={() => void stopWired()}
                    >
                      停止共享
                    </button>
                  ) : (
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={busy || !isAdmin || !wiredPublic || !wiredPrivate}
                      onClick={() => void startWired(wiredPublic, wiredPrivate)}
                    >
                      开启有线共享
                    </button>
                  )}
                </div>
              </div>
            )}
          </div>
        </div>
      </section>
    </div>
  );
});
