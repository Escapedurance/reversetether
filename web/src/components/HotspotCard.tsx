import { memo, useEffect, useMemo, useState } from 'react';
import { formatRate } from '../format';
import type { HotspotBackend } from '../hooks/useHotspot';
import { copyToClipboard } from '../utils/clipboard';
import {
  BAND_FULL_LABELS,
  evaluatePasswordStrength,
  generateRandomSSID,
  generateStrongPassword,
  SSID_MAX_BYTES,
  utf8Bytes,
  validate,
  type DrawerKey,
} from './hotspot/helpers';
import { ShieldIcon, WifiIcon } from './hotspot/icons';
import { HotspotClientsCard } from './hotspot/HotspotClientsCard';
import { HotspotConfigPanel } from './hotspot/HotspotConfigPanel';
import { HotspotMiniCard } from './hotspot/HotspotMiniCard';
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
  const passStrength = useMemo(() => evaluatePasswordStrength(password), [password]);

  const copyText = (key: string, text: string) => {
    if (!text) return;
    void copyToClipboard(text).then((ok) => {
      if (ok) setCopiedKey(key);
    });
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

  if (compact) {
    return (
      <HotspotMiniCard
        status={status}
        running={running}
        supported={supported}
        busy={busy}
        clients={clients}
        maxClients={maxClients}
        shownError={shownError}
        onToggle={toggle}
        onOpenFull={onOpenFull}
      />
    );
  }

  const ssidBytes = utf8Bytes(trimmedSsid);
  const passChars = Array.from(password).length;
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
        <div className="ws-col-main">
          <HotspotConfigPanel
            status={status}
            running={running}
            supported={supported}
            busy={busy}
            savingConfig={savingConfig}
            savedTip={savedTip}
            formError={formError}
            traffic={traffic}
            router={router}
            security={security}
            dns={dns}
            profiles={profiles}
            supportedBands={supportedBands}
            sourceId={sourceId}
            setSourceId={setSourceId}
            band={band}
            setBand={setBand}
            ssid={ssid}
            setSsid={setSsid}
            ssidBytes={ssidBytes}
            password={password}
            setPassword={setPassword}
            passChars={passChars}
            passStrength={passStrength}
            reveal={reveal}
            setReveal={setReveal}
            onSaveConfig={handleSaveConfig}
            onRandomCredentials={handleRandomCredentials}
            onRandomSsid={handleRandomSsid}
            onRandomPassword={handleRandomPassword}
            onAppendEmoji={appendEmoji}
          />

          <HotspotClientsCard
            running={running}
            busy={busy}
            isAdmin={isAdmin}
            clients={clients}
            maxClients={maxClients}
            clientList={clientList}
            onSetClientBlocked={setClientBlocked}
            onElevate={handleElevate}
          />
        </div>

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
