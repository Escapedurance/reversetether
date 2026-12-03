import type { DeviceInfo } from '../types';

interface Props {
  device: DeviceInfo | null;
  devices: DeviceInfo[];
  selectedSerial: string;
  onSelectSerial: (serial: string) => void;
  onRefresh: () => void;
  /** 后端最近一次设备枚举失败的原因；空表示枚举正常 */
  adbError?: string;
  /** 正在自动重启 adb 服务端 */
  adbRestarting?: boolean;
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

export function DeviceCard({
  device,
  devices,
  selectedSerial,
  onSelectSerial,
  onRefresh,
  adbError = '',
  adbRestarting = false,
}: Props) {
  const hint = deviceHint(device, adbError, adbRestarting);
  const stateText = device ? STATE_LABEL[device.state.toLowerCase()] ?? device.state : '无设备';

  return (
    <section className="card device-card">
      <div className="card-head">
        <h2 className="card-title">设备</h2>
        <div className="card-actions">
          {devices.length > 1 ? (
            <select
              className="select"
              value={selectedSerial}
              onChange={(e) => onSelectSerial(e.target.value)}
              aria-label="选择设备"
            >
              {devices.map((d) => (
                <option key={d.serial} value={d.serial}>
                  {d.model || d.serial} · {d.serial}
                </option>
              ))}
            </select>
          ) : null}
          <button type="button" className="btn btn-ghost" onClick={onRefresh}>
            刷新
          </button>
        </div>
      </div>

      {device ? (
        <>
          <div className="device-model">{device.model || '未知机型'}</div>
          <div className="device-grid">
            <div className="device-item">
              <span className="device-item-label">序列号</span>
              <span className="device-item-value mono">{device.serial}</span>
            </div>
            <div className="device-item">
              <span className="device-item-label">Android 版本</span>
              <span className="device-item-value">{device.android || '—'}</span>
            </div>
            <div className="device-item">
              <span className="device-item-label">ABI</span>
              <span className="device-item-value mono">{device.abi || '—'}</span>
            </div>
            <div className="device-item device-item-wide">
              <span className="device-item-label">Root</span>
              <span className="device-item-value">
                <span className={device.rooted ? 'tag tag-ok' : 'tag tag-muted'}>
                  {device.rooted ? '已 Root' : '未 Root'}
                </span>
              </span>
            </div>
            <div className="device-item device-item-wide">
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
        </>
      ) : (
        <div className="device-empty">未检测到已连接的安卓设备</div>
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
}
