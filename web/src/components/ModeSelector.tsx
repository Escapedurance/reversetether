import type { Mode, ModeInfo } from '../types';

interface Props {
  mode: Mode;
  infos: ModeInfo[];
  onSelect: (mode: Mode) => void;
  disabled: boolean;
}

const EXTRA: Record<Mode, { limits: string[]; pros: string[] }> = {
  apk: {
    pros: [
      '无需 Root，普通手机即可全量接管所有 App 与 UDP / QUIC 流量',
      '通过 VpnService 独立下发 DNS，飞行模式或无 SIM 卡时也能正常解析域名',
      '首次连接若未安装手机端 App，程序会自动安装本地安装包',
    ],
    limits: [
      '首次启动时手机会弹出 VPN 授权提示，需手动点击「允许」',
      '与手机上其他 VPN 类应用不能同时开启',
    ],
  },
  root: {
    pros: [
      '手机端零安装，无需占用系统 VPN 槽位，不弹 VPN 授权窗',
      'IP 层全量转发，支持全部应用及 UDP / QUIC 流量',
      '每次会话自动生成一次性 256-bit 密钥，启用 AES-256-GCM 双向加密认证',
    ],
    limits: [
      '需要设备已获取 Root 权限（su）且内核支持 /dev/net/tun',
      '依赖手机侧物理网络（移动数据或 WiFi）提供 DNS；飞行模式下请改用 App 模式',
    ],
  },
};

function findInfo(infos: ModeInfo[], id: Mode): ModeInfo | undefined {
  return infos.find((i) => i.id === id);
}

function ModeCard({
  id,
  info,
  selected,
  onSelect,
  disabled,
}: {
  id: Mode;
  info: ModeInfo | undefined;
  selected: boolean;
  onSelect: (mode: Mode) => void;
  disabled: boolean;
}) {
  const available = info ? info.available : false;
  const unavailable = info?.unavailable ?? '后端尚未返回该模式信息';
  const extra = EXTRA[id];
  const title = info?.name ?? (id === 'apk' ? 'App 模式（免 Root）' : 'Root 模式（免安装）');
  const summary = info?.summary ?? '';

  return (
    <div
      className={[
        'mode-card',
        selected ? 'mode-card-selected' : '',
        available ? 'mode-card-ok' : 'mode-card-off',
      ].join(' ')}
    >
      <div className="mode-head">
        <label className="mode-radio">
          <input
            type="radio"
            name="mode"
            checked={selected}
            onChange={() => onSelect(id)}
            disabled={disabled || !available}
          />
          <span className="mode-radio-dot" aria-hidden="true" />
          <span className="mode-title">{title}</span>
        </label>
        {info?.needsRoot && <span className="tag tag-root">需要 Root</span>}
        {available ? (
          <span className="tag tag-ok">可用</span>
        ) : (
          <span className="tag tag-warn">不可用</span>
        )}
      </div>

      {summary && <p className="mode-summary">{summary}</p>}

      {!available && unavailable && (
        <div className="notice notice-warn mode-unavailable">
          <span className="notice-icon" aria-hidden="true">
            !
          </span>
          <span>{unavailable}</span>
        </div>
      )}

      <details className="mode-details">
        <summary>优势与限制</summary>
        <div className="mode-columns">
          <div>
            <h4 className="mode-sub">优势</h4>
            <ul className="mode-list">
              {extra.pros.map((p) => (
                <li key={p}>{p}</li>
              ))}
            </ul>
          </div>
          <div>
            <h4 className="mode-sub">限制（务必了解）</h4>
            <ul className="mode-list mode-list-warn">
              {extra.limits.map((p) => (
                <li key={p}>{p}</li>
              ))}
            </ul>
          </div>
        </div>
      </details>
    </div>
  );
}

export function ModeSelector({ mode, infos, onSelect, disabled }: Props) {
  return (
    <section className="card">
      <div className="card-head">
        <h2 className="card-title">模式选择</h2>
        <span className="card-note">仅保留全隧道模式：请按设备条件选择 App 模式或 Root 模式</span>
      </div>
      <div className="mode-grid">
        <ModeCard
          id="apk"
          info={findInfo(infos, 'apk')}
          selected={mode === 'apk'}
          onSelect={onSelect}
          disabled={disabled}
        />
        <ModeCard
          id="root"
          info={findInfo(infos, 'root')}
          selected={mode === 'root'}
          onSelect={onSelect}
          disabled={disabled}
        />
      </div>
    </section>
  );
}
