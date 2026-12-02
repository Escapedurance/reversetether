import type { Mode, ModeInfo } from '../types';

interface Props {
  mode: Mode;
  infos: ModeInfo[];
  onSelect: (mode: Mode) => void;
  disabled: boolean;
}

/**
 * 两种模式的补充说明。
 *
 * 注意：这里不要写死「需要 Root」。后端现在有两条隧道实现路径——
 * 设备已 Root 时走设备端独立程序，没 Root 时走手机端 VpnService App，
 * 两者都由后端按设备情况判定可用性（ModeInfo.needsRoot / available）。
 * 写死会直接和实际能力对不上。
 */
const EXTRA: Record<Mode, { limits: string[]; pros: string[] }> = {
  proxy: {
    pros: ['手机端无需安装任何东西', '无需 Root，开箱即用'],
    limits: [
      '仅接管遵守系统代理的应用，忽略代理设置的 App 不会走电脑网络',
      'UDP / QUIC（HTTP3）流量不会被代理，需要应用回退到 TCP',
      '手机自身必须还有底层网络（移动数据或 WiFi），否则应用会在请求发出前就失败',
    ],
  },
  tunnel: {
    pros: [
      'IP 层全量转发，UDP / QUIC 同样生效',
      '不依赖系统代理设置，覆盖全部应用',
      '手机可以处于飞行模式，流量全部走电脑',
    ],
    limits: [
      '设备已 Root 时走设备端独立程序；未 Root 时需要在手机上安装并授权一次 App',
      '首次连接手机会弹出 VPN 授权，需要手动点「允许」',
      '切换到代理模式前必须先断开，否则两套转发会互相抢流量',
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
  const title = info?.name ?? (id === 'proxy' ? '代理模式（免 root）' : '全隧道模式（全量接管）');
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

      {/* 优势与限制默认收起：这个面板是给"想了解差异"时看的，
          常驻展开会把首屏撑到两倍高。 */}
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
        <span className="card-note">两种模式的转发范围完全不同，请按需选择</span>
      </div>
      <div className="mode-grid">
        <ModeCard
          id="proxy"
          info={findInfo(infos, 'proxy')}
          selected={mode === 'proxy'}
          onSelect={onSelect}
          disabled={disabled}
        />
        <ModeCard
          id="tunnel"
          info={findInfo(infos, 'tunnel')}
          selected={mode === 'tunnel'}
          onSelect={onSelect}
          disabled={disabled}
        />
      </div>
    </section>
  );
}
