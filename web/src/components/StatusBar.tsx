import type { Mode } from '../types';

interface ModeOption {
  id: Mode;
  label: string;
  disabled: boolean;
  title?: string;
}

interface Props {
  running: boolean;
  busy: boolean;
  mode: Mode;
  modeOptions: ModeOption[];
  onModeChange: (mode: Mode) => void;
  onToggle: () => void;
  stream: 'connecting' | 'open' | 'retrying' | 'closed';
  version: string;
}

function statusOf(running: boolean, busy: boolean): { label: string; tone: string } {
  if (busy) return { label: '连接中', tone: 'busy' };
  if (running) return { label: '已连接', tone: 'on' };
  return { label: '未连接', tone: 'off' };
}

export function StatusBar({
  running,
  busy,
  mode,
  modeOptions,
  onModeChange,
  onToggle,
  stream,
  version,
}: Props) {
  const st = statusOf(running, busy);
  const streamHint =
    stream === 'open'
      ? '实时通道已连接'
      : stream === 'retrying'
        ? '实时通道断开，正在重连…'
        : stream === 'connecting'
          ? '正在连接实时通道…'
          : '实时通道未启用';

  return (
    <header className="topbar">
      <div className="topbar-left">
        <div className="brand">
          <span className="brand-mark" aria-hidden="true">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
              <path d="M5 12.55a11 11 0 0 1 14.08 0" />
              <path d="M1.42 9a16 16 0 0 1 21.16 0" />
              <path d="M8.53 16.11a6 6 0 0 1 6.95 0" />
              <circle cx="12" cy="20" r="1" fill="currentColor" />
            </svg>
          </span>
          <div>
            <h1 className="brand-title">反向网络共享</h1>
            <div className="brand-sub">
              {streamHint}
              {version ? ` · v${version}` : ''}
            </div>
          </div>
        </div>

        <div className="topbar-mid">
          <span className={`badge badge-${st.tone}`}>
            <span className="badge-dot" />
            {st.label}
          </span>

          <div className="segmented" role="group" aria-label="运行模式">
            {modeOptions.map((m) => (
              <button
                key={m.id}
                type="button"
                className={m.id === mode ? 'seg-btn seg-btn-active' : 'seg-btn'}
                onClick={() => onModeChange(m.id)}
                disabled={busy || m.disabled}
                title={m.title}
              >
                {m.label}
              </button>
            ))}
          </div>
        </div>
      </div>

      <div className="topbar-right">
        <button
          type="button"
          className={running ? 'btn btn-danger btn-lg' : 'btn btn-primary btn-lg'}
          onClick={onToggle}
          disabled={busy}
          title="快捷键：Ctrl + Enter"
        >
          {busy ? '处理中…' : running ? '断开共享' : '连接共享'}
        </button>
      </div>
    </header>
  );
}
