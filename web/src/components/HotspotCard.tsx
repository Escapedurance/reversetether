import { memo, useState } from 'react';
import { useHotspot } from '../hooks/useHotspot';

const SSID_MAX_BYTES = 32;
const PASSWORD_MIN = 8;
const PASSWORD_MAX = 63;

function validate(ssid: string, password: string): string {
  if (!ssid && !password) return '';
  const bytes = new TextEncoder().encode(ssid).length;
  if (bytes < 1 || bytes > SSID_MAX_BYTES) return `网络名称需为 1 至 ${SSID_MAX_BYTES} 字节，当前 ${bytes} 字节`;
  const chars = Array.from(password).length;
  if (chars < PASSWORD_MIN || chars > PASSWORD_MAX) return `密码需为 ${PASSWORD_MIN} 至 ${PASSWORD_MAX} 个字符，当前 ${chars} 个`;
  return '';
}

export const HotspotCard = memo(function HotspotCard() {
  const { status, busy, error, start, stop } = useHotspot();
  const [ssid, setSsid] = useState('');
  const [password, setPassword] = useState('');
  const [reveal, setReveal] = useState(false);

  const running = status?.running ?? false;
  const supported = status?.supported ?? true;
  const formError = running ? '' : validate(ssid.trim(), password);
  const shownError = formError || error || status?.error || '';

  const toggle = () => {
    if (running) {
      void stop();
      return;
    }
    if (formError) return;
    void start(ssid.trim(), password);
  };

  return (
    <section className="card">
      <div className="card-head">
        <h2 className="card-title">分享 WiFi</h2>
        {running && status && (
          <span className="tag tag-ok">
            已连接 {status.clients} / {status.maxClients} 台
          </span>
        )}
      </div>

      <div className="settings-form">
        {!supported ? (
          <span className="field-hint field-hint-warn">{status?.error || '当前电脑不支持分享 WiFi'}</span>
        ) : (
          <>
            <div className="settings-switch-row">
              <div className="field">
                <span className="field-label">把电脑的网络共享给其他设备</span>
                <span className="field-hint">
                  {running ? `已开启：网络名称「${status?.ssid ?? ''}」` : '通过电脑的无线网卡开启系统移动热点'}
                </span>
              </div>
              <button
                type="button"
                role="switch"
                aria-checked={running}
                aria-label="分享 WiFi"
                className={`switch${running ? ' on' : ''}`}
                disabled={busy || status === null}
                onClick={toggle}
              >
                <span className="switch-knob" />
              </button>
            </div>

            {!running && (
              <>
                <label className="field">
                  <span className="field-label">网络名称</span>
                  <input
                    type="text"
                    className="input"
                    placeholder="留空使用 Windows 中已保存的热点设置"
                    value={ssid}
                    disabled={busy}
                    onChange={(e) => setSsid(e.target.value)}
                  />
                </label>
                <label className="field">
                  <span className="field-label">密码</span>
                  <input
                    type={reveal ? 'text' : 'password'}
                    className="input"
                    placeholder="8 至 63 个字符；留空使用已保存的设置"
                    value={password}
                    disabled={busy}
                    onChange={(e) => setPassword(e.target.value)}
                  />
                  <span className="field-hint">
                    <button type="button" className="btn btn-ghost" onClick={() => setReveal((v) => !v)}>
                      {reveal ? '隐藏密码' : '显示密码'}
                    </button>
                  </span>
                </label>
              </>
            )}

            {busy && <span className="field-hint">正在{running ? '关闭' : '开启'}，请稍候…</span>}
            {shownError && <span className="field-hint field-hint-warn">{shownError}</span>}
          </>
        )}
      </div>
    </section>
  );
});
