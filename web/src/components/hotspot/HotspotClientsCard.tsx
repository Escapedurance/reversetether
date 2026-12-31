import { memo } from 'react';
import type { HotspotClient } from '../../types';
import { clientKind } from './helpers';
import { DeviceKindIcon } from './icons';

interface HotspotClientsCardProps {
  running: boolean;
  busy: boolean;
  isAdmin: boolean;
  clients: number;
  maxClients: number;
  clientList: HotspotClient[];
  onSetClientBlocked: (mac: string, ip: string, blocked: boolean) => Promise<void>;
  onElevate: () => Promise<void>;
}

export const HotspotClientsCard = memo(function HotspotClientsCard({
  running,
  busy,
  isAdmin,
  clients,
  maxClients,
  clientList,
  onSetClientBlocked,
  onElevate,
}: HotspotClientsCardProps) {
  return (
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
                      onClick={() => void onSetClientBlocked(c.mac, c.ip, !c.blocked)}
                    >
                      {c.blocked ? '恢复上网' : '禁止上网'}
                    </button>
                  ) : (
                    <button
                      type="button"
                      className="ws-access-btn ghost"
                      disabled={busy}
                      onClick={() => void onElevate()}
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
  );
});
