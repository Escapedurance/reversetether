import { memo, useEffect, useRef, useState } from 'react';
import type { AttachmentInfo, AttachmentsState, DeviceInfo, UpdateAttachmentRequest } from '../types';
import type { ToastTone } from './Toast';
import { copyToClipboard } from '../utils/clipboard';

interface Props {
  device: DeviceInfo | null;
  devices: DeviceInfo[];
  selectedSerial: string;
  onSelectSerial: (serial: string) => void;
  onRefresh: () => Promise<void> | void;
  attachments: AttachmentsState | undefined;
  loading?: boolean;
  running: boolean;
  busy: boolean;
  onCheckAttachments: (serial: string) => Promise<void> | void;
  onUpdateAttachments: (req: UpdateAttachmentRequest) => Promise<void> | void;
  adbError: string;
  adbRestarting: boolean;
  onToast?: (text: string, tone?: ToastTone) => void;
}

const STATE_LABEL: Record<string, string> = {
  device: '已授权',
  unauthorized: '未授权',
  offline: '离线',
  noserial: '序列号未就绪',
  bootloader: 'Bootloader 模式',
  recovery: 'Recovery 模式',
  sideload: 'Sideload 模式',
  host: '已连接',
  connecting: '连接中',
  unknown: '未知',
};

/**
 * 针对设备当前 adb 状态给出可操作的提示。
 *
 * adbError 优先于设备状态判断：枚举失败时设备列表可能是空的，
 * 但那是「没问到」而不是「没有」。这时候提示用户去插拔数据线是白费力气——
 * 问题在电脑上（adb 服务端卡死、adb 找不到）。
 */
function deviceHint(
  device: DeviceInfo | null,
  adbError: string,
  adbRestarting: boolean,
): { tone: string; text: string } | null {
  if (adbError) {
    const tail = adbRestarting
      ? '程序正在自动重启 adb 服务端，请稍候；若持续不恢复，请关闭占用 adb 的其他工具（Android Studio、模拟器、其它共享软件）后重试。'
      : '程序会在连续多轮失败后自动重启 adb 服务端；请先关闭占用 adb 的其他工具（Android Studio、模拟器、其它共享软件）后点「刷新」重试。';
    return {
      tone: 'error',
      text: `无法读取设备列表：${adbError}。${tail}`,
    };
  }
  if (!device) {
    return {
      tone: 'warn',
      text: '未检测到设备。请用数据线连接手机，并开启「开发者选项 → USB 调试」，然后点右上角刷新。',
    };
  }
  const state = (device.state || '').toLowerCase();
  if (state === 'unauthorized') {
    return {
      tone: 'warn',
      text: '设备未授权：请在手机上弹出的「允许 USB 调试」对话框中点击「允许」（可勾选「一律允许」）。',
    };
  }
  if (state === 'offline') {
    return {
      tone: 'warn',
      text: '设备处于 offline：请重新插拔数据线，或在手机上重新确认调试授权；必要时执行 adb kill-server 后重试。',
    };
  }
  if (state === 'noserial') {
    return {
      tone: 'warn',
      text: '手机已连接但读不到序列号（adbd 异常，此时任何 adb 命令都无法执行）：请在手机上把「开发者选项 → USB 调试」关掉，等 3 秒再打开。',
    };
  }
  if (!device.ready) {
    return {
      tone: 'warn',
      text: '设备尚未就绪：请确认已开启 USB 调试并信任本机调试密钥，然后点击刷新重新检测。',
    };
  }
  return null;
}

const ATTACHMENT_TAG: Record<AttachmentInfo['status'], { label: string; cls: string }> = {
  latest: { label: '最新', cls: 'tag-ok' },
  outdated: { label: '需更新', cls: 'tag-warn' },
  not_installed: { label: '未安装', cls: 'tag-warn' },
  local_missing: { label: '缺本地文件', cls: 'tag-muted' },
  no_device: { label: '无设备', cls: 'tag-muted' },
  unknown: { label: '未知', cls: 'tag-muted' },
};

export const DeviceCard = memo(function DeviceCard({
  device,
  devices,
  selectedSerial,
  onSelectSerial,
  onRefresh,
  attachments,
  loading = false,
  running,
  busy,
  onCheckAttachments,
  onUpdateAttachments,
  adbError,
  adbRestarting,
  onToast,
}: Props) {
  const [refreshing, setRefreshing] = useState(false);
  const [copied, setCopied] = useState(false);
  const refreshTimerRef = useRef<number | undefined>(undefined);
  const copyTimerRef = useRef<number | undefined>(undefined);

  useEffect(() => {
    return () => {
      if (refreshTimerRef.current !== undefined) window.clearTimeout(refreshTimerRef.current);
      if (copyTimerRef.current !== undefined) window.clearTimeout(copyTimerRef.current);
    };
  }, []);

  const hint = loading ? null : deviceHint(device, adbError, adbRestarting);
  const stateText = device ? STATE_LABEL[device.state.toLowerCase()] ?? device.state : '无设备';
  const attachmentItems = attachments?.items ?? [];
  const hasUpdatable = attachmentItems.some((item) => item.canUpdate && !item.upToDate);

  const handleRefresh = async () => {
    if (refreshing) return;
    setRefreshing(true);
    try {
      await onRefresh();
    } finally {
      if (refreshTimerRef.current !== undefined) window.clearTimeout(refreshTimerRef.current);
      refreshTimerRef.current = window.setTimeout(() => setRefreshing(false), 320);
    }
  };

  const handleCopySerial = () => {
    if (!device?.serial) return;
    void copyToClipboard(device.serial).then((ok) => {
      if (!ok) return;
      setCopied(true);
      onToast?.(`已复制设备序列号 ${device.serial}`, 'ok');
      if (copyTimerRef.current !== undefined) window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = window.setTimeout(() => setCopied(false), 1400);
    });
  };

  return (
    <section className="card device-card">
      <div className="card-head">
        <h2 className="card-title">设备</h2>
        <div className="card-actions">
          {devices.length > 1 ? (
            <select
              className="select select-compact"
              value={selectedSerial}
              onChange={(e) => onSelectSerial(e.target.value)}
              aria-label="选择设备"
            >
              {devices.map((d) => (
                <option key={d.serial} value={d.serial}>
                  {d.model || d.serial} · {d.serial}
                  {d.running ? ` [共享中${d.port ? ` :${d.port}` : ''}]` : ''}
                </option>
              ))}
            </select>
          ) : null}
          <button
            type="button"
            className="btn btn-ghost"
            onClick={() => void handleRefresh()}
            disabled={refreshing}
          >
            <svg
              className={`icon-sm${refreshing ? ' spin' : ''}`}
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              strokeWidth="2.1"
              strokeLinecap="round"
              strokeLinejoin="round"
              aria-hidden="true"
            >
              <path d="M21 12a9 9 0 1 1-2.64-6.36" />
              <path d="M21 3v6h-6" />
            </svg>
            <span>{refreshing ? '刷新中' : '刷新'}</span>
          </button>
        </div>
      </div>

      {devices.length > 1 && (
        <div className="device-tabs" role="tablist" aria-label="多台已连接设备">
          {devices.map((d) => {
            const active = d.serial === (device?.serial || selectedSerial);
            return (
              <button
                key={d.serial}
                type="button"
                role="tab"
                aria-selected={active}
                className={`device-tab${active ? ' active' : ''}`}
                onClick={() => onSelectSerial(d.serial)}
                title={`${d.model || d.serial} (${d.serial})`}
              >
                <span
                  className={`device-tab-dot${d.running ? ' running' : d.ready ? ' ready' : ''}`}
                  aria-hidden="true"
                />
                <span>{d.model || d.serial}</span>
                {d.running && d.port ? <span className="device-tab-port">:{d.port}</span> : null}
              </button>
            );
          })}
        </div>
      )}

      {device ? (
        <>
          <div className="device-model">{device.model || '未知机型'}</div>
          <div className="device-grid">
            <div className="device-item device-item-full">
              <div className="device-item-head">
                <span className="device-item-label">序列号</span>
                <button
                  type="button"
                  className="btn-inline"
                  onClick={handleCopySerial}
                  title="复制序列号"
                >
                  {copied ? '已复制' : '复制'}
                </button>
              </div>
              <span className="device-item-value mono" title={device.serial}>
                {device.serial}
              </span>
            </div>
            <div className="device-item">
              <span className="device-item-label">Android 版本</span>
              <span className="device-item-value">{device.android || '—'}</span>
            </div>
            <div className="device-item">
              <span className="device-item-label">ABI</span>
              <span className="device-item-value mono">{device.abi || '—'}</span>
            </div>
            <div className="device-item">
              <span className="device-item-label">共享模式</span>
              <span className="device-item-value">
                <span className="tag tag-ok">
                  {device.running && device.port ? `App 全隧道 :${device.port}` : 'App 全隧道'}
                </span>
              </span>
            </div>
            <div className="device-item">
              <span className="device-item-label">adb 状态</span>
              <span className="device-item-value">
                <span
                  className={
                    device.state.toLowerCase() === 'device' ? 'tag tag-ok' : 'tag tag-warn'
                  }
                >
                  {stateText}
                </span>
              </span>
            </div>
          </div>

          {device.ready && (
            <div className="attach-box">
              <div className="attach-head">
                <span className="attach-title">设备端附件</span>
                <div className="attach-actions">
                  {onCheckAttachments && (
                    <button
                      type="button"
                      className="btn-inline"
                      disabled={busy}
                      onClick={() => void onCheckAttachments(device.serial)}
                    >
                      检查更新
                    </button>
                  )}
                  {onUpdateAttachments && hasUpdatable && (
                    <button
                      type="button"
                      className="btn-inline btn-inline-accent"
                      disabled={busy || running}
                      title={running ? '请先断开共享后再更新附件' : '将本地最新附件安装/推送到设备'}
                      onClick={() =>
                        void onUpdateAttachments({ serial: device.serial, target: 'all' })
                      }
                    >
                      一键更新
                    </button>
                  )}
                </div>
              </div>
              <div className="attach-list">
                {attachmentItems.map((item) => {
                  const tag = ATTACHMENT_TAG[item.status] ?? ATTACHMENT_TAG.unknown;
                  return (
                    <div key={item.id} className="attach-row">
                      <div className="attach-row-top">
                        <span className="attach-name">
                          {item.name}
                          {item.localFile ? (
                            <span className="attach-file mono">{item.localFile}</span>
                          ) : null}
                        </span>
                        <div className="attach-row-right">
                          <span className={`tag ${tag.cls}`}>{tag.label}</span>
                          {onUpdateAttachments && item.canUpdate && !item.upToDate && (
                            <button
                              type="button"
                              className="btn-inline btn-inline-accent"
                              disabled={busy || running}
                              title={running ? '请先断开共享后再更新' : `更新 ${item.name}`}
                              onClick={() =>
                                void onUpdateAttachments({ serial: device.serial, target: 'apk' })
                              }
                            >
                              更新
                            </button>
                          )}
                        </div>
                      </div>
                      <div className="attach-msg" title={item.message}>
                        {item.message}
                        {item.remoteVersion ? ` · v${item.remoteVersion}` : ''}
                      </div>
                    </div>
                  );
                })}
              </div>
            </div>
          )}
        </>
      ) : (
        <div className="device-empty">
          <div>{loading ? '正在读取已连接设备…' : '未检测到已连接的安卓设备'}</div>
          {!loading && !adbError && (
            <details className="onboard-guide">
              <summary className="onboard-summary">首次使用？查看 3 步开启 USB 调试指南</summary>
              <ol className="onboard-steps">
                <li>
                  <strong>开启开发者选项</strong>：手机「设置 → 关于手机」，连续点击「版本号 / OS 版本」7 次。
                </li>
                <li>
                  <strong>开启 USB 调试</strong>：进入「开发者选项」打开「USB 调试」；小米 / HyperOS 需同时开启「USB 安装」。
                </li>
                <li>
                  <strong>连接并授权</strong>：用数据线连电脑，选「传输文件」，手机弹窗点击「一律允许」，再点右上角刷新。
                </li>
              </ol>
            </details>
          )}
        </div>
      )}

      {hint && (
        <div className={`notice notice-${hint.tone}`}>
          <span className="notice-icon" aria-hidden="true">
            !
          </span>
          <span>{hint.text}</span>
        </div>
      )}
    </section>
  );
});
