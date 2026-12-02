import { useEffect, useMemo, useRef, useState } from 'react';
import type { LogEntry } from '../types';
import { formatClock } from '../format';

type Filter = 'all' | 'warn' | 'error';

const FILTERS: { id: Filter; label: string }[] = [
  { id: 'all', label: '全部' },
  { id: 'warn', label: '警告' },
  { id: 'error', label: '错误' },
];

function matchFilter(entry: LogEntry, filter: Filter): boolean {
  if (filter === 'all') return true;
  if (filter === 'warn') return entry.level === 'warn' || entry.level === 'error';
  return entry.level === 'error';
}

export function LogPanel({ logs }: { logs: LogEntry[] }) {
  const [filter, setFilter] = useState<Filter>('all');
  const [paused, setPaused] = useState(false);
  const [autoScroll, setAutoScroll] = useState(true);
  // 日志默认收起：没有日志时它是一块 300px 的空地，白白把首屏推下去。
  // 一旦真的来了日志会自动展开，但用户手动关过就不再自动打开。
  const [open, setOpen] = useState(false);
  const userToggled = useRef(false);
  const listRef = useRef<HTMLDivElement>(null);

  const visible = useMemo(() => logs.filter((l) => matchFilter(l, filter)), [logs, filter]);

  useEffect(() => {
    if (!userToggled.current && logs.length > 0) setOpen(true);
  }, [logs.length]);

  useEffect(() => {
    if (!open || !autoScroll || paused) return;
    const el = listRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [visible, open, autoScroll, paused]);

  const onScroll = () => {
    const el = listRef.current;
    if (!el) return;
    // 用户手动上滚时暂停自动跟随
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
    setAutoScroll(atBottom);
  };

  const toggle = () => {
    userToggled.current = true;
    setOpen((v) => !v);
    setAutoScroll(true);
  };

  return (
    <section className="card log-card">
      <div className="card-head">
        <h2 className="card-title">实时日志</h2>
        <div className="card-actions">
          {open && (
            <>
              <div className="segmented segmented-sm" role="group" aria-label="日志级别过滤">
                {FILTERS.map((f) => (
                  <button
                    key={f.id}
                    type="button"
                    className={filter === f.id ? 'seg-btn seg-btn-active' : 'seg-btn'}
                    onClick={() => setFilter(f.id)}
                  >
                    {f.label}
                  </button>
                ))}
              </div>
              <button
                type="button"
                className={paused ? 'btn btn-ghost' : 'btn btn-ghost btn-ghost-warn'}
                onClick={() => {
                  setPaused((p) => !p);
                  setAutoScroll(true);
                }}
                title="暂停后不再自动滚动到底部"
              >
                {paused ? '继续滚动' : '暂停滚动'}
              </button>
            </>
          )}
          <span className="card-note">{visible.length} 条</span>
          <button
            type="button"
            className="btn btn-ghost"
            onClick={toggle}
            aria-expanded={open}
            title={open ? '收起日志面板' : '展开日志面板'}
          >
            {open ? '收起' : '展开'}
          </button>
        </div>
      </div>

      {open && (
        <div
          className={`log-list${paused ? ' log-list-paused' : ''}`}
          ref={listRef}
          onScroll={onScroll}
        >
          {visible.length === 0 && (
            <div className="log-empty">
              {filter === 'all' ? '暂无日志' : '当前筛选条件下没有日志'}
            </div>
          )}
          {visible.map((entry, i) => (
            <div key={`${entry.time}-${i}`} className={`log-row log-${entry.level}`}>
              <span className="log-time mono">{formatClock(entry.time)}</span>
              <span className="log-level">{entry.level.toUpperCase()}</span>
              <span className="log-msg">{entry.message}</span>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
