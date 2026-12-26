import { memo, useDeferredValue, useEffect, useMemo, useRef, useState } from 'react';
import type { IndexedLogEntry } from '../hooks/useBackend';
import type { LogEntry } from '../types';
import { formatClock } from '../format';
import { copyToClipboard } from '../utils/clipboard';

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

interface LogPanelProps {
  logs: IndexedLogEntry[];
  onClear?: () => void;
  trace?: boolean;
  onToggleTrace?: (enabled: boolean) => void;
}

export const LogPanel = memo(function LogPanel({
  logs,
  onClear,
  trace = false,
  onToggleTrace,
}: LogPanelProps) {
  const [filter, setFilter] = useState<Filter>('all');
  const [query, setQuery] = useState('');
  const [paused, setPaused] = useState(false);
  const [autoScroll, setAutoScroll] = useState(true);
  const [copied, setCopied] = useState(false);
  const listRef = useRef<HTMLDivElement>(null);
  const copyTimerRef = useRef<number | undefined>(undefined);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== undefined) window.clearTimeout(copyTimerRef.current);
    };
  }, []);

  const deferredQuery = useDeferredValue(query);

  const visible = useMemo(() => {
    const q = deferredQuery.trim().toLowerCase();
    return logs.filter((l) => {
      if (!matchFilter(l, filter)) return false;
      if (q && !l.message.toLowerCase().includes(q) && !l.level.toLowerCase().includes(q)) {
        return false;
      }
      return true;
    });
  }, [logs, filter, deferredQuery]);

  useEffect(() => {
    if (!autoScroll || paused) return;
    const frame = window.requestAnimationFrame(() => {
      const el = listRef.current;
      if (el) el.scrollTop = el.scrollHeight;
    });
    return () => window.cancelAnimationFrame(frame);
  }, [visible, autoScroll, paused]);

  const onScroll = () => {
    const el = listRef.current;
    if (!el) return;
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
    setAutoScroll(atBottom);
  };

  const scrollToBottom = () => {
    setPaused(false);
    setAutoScroll(true);
    const el = listRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  };

  const handleCopy = () => {
    if (visible.length === 0) return;
    const text = visible
      .map((e) => `${formatClock(e.time)} [${e.level.toUpperCase()}] ${e.message}`)
      .join('\n');
    void copyToClipboard(text).then((ok) => {
      if (!ok) return;
      setCopied(true);
      if (copyTimerRef.current !== undefined) window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = window.setTimeout(() => setCopied(false), 1500);
    });
  };

  const handleExport = () => {
    if (visible.length === 0) return;
    const text = visible
      .map((e) => `${e.time} [${e.level.toUpperCase()}] ${e.message}`)
      .join('\n');
    const blob = new Blob([text + '\n'], { type: 'text/plain;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `rvt-logs-${new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-')}.log`;
    a.click();
    URL.revokeObjectURL(url);
  };

  return (
    <section className="card log-page">
      <div className="card-head">
        <div>
          <h2 className="card-title">实时运行日志</h2>
          <span className="card-note">
            共 {visible.length} 条{query.trim() ? `（筛选自 ${logs.length} 条）` : '记录'}
          </span>
        </div>
        <div className="log-toolbar">
          <div className="log-toolbar-group" role="search">
            <input
              type="search"
              className="input input-search"
              placeholder="搜索关键词…"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              aria-label="搜索日志关键词"
            />
            <div className="segmented segmented-sm" role="group" aria-label="日志级别过滤">
              {FILTERS.map((f) => (
                <button
                  key={f.id}
                  type="button"
                  className={filter === f.id ? 'seg-btn seg-btn-active' : 'seg-btn'}
                  aria-pressed={filter === f.id}
                  onClick={() => setFilter(f.id)}
                >
                  {f.label}
                </button>
              ))}
            </div>
          </div>
          <div className="log-toolbar-group" aria-label="日志操作">
            {onToggleTrace && (
              <button
                type="button"
                className={trace ? 'btn btn-ghost btn-xs btn-trace-on' : 'btn btn-ghost btn-xs'}
                onClick={() => onToggleTrace(!trace)}
                title="开启后在日志中打印每条 TCP/UDP/DNS 的域名与分流去向"
              >
                {trace ? 'Trace 开' : 'Trace 关'}
              </button>
            )}
            <button
              type="button"
              className="btn btn-ghost btn-xs"
              onClick={handleCopy}
              disabled={visible.length === 0}
            >
              {copied ? '已复制' : '复制'}
            </button>
            <button
              type="button"
              className="btn btn-ghost btn-xs"
              onClick={handleExport}
              disabled={visible.length === 0}
            >
              导出
            </button>
            {onClear && (
              <button
                type="button"
                className="btn btn-ghost btn-xs"
                onClick={onClear}
                disabled={logs.length === 0}
              >
                清空
              </button>
            )}
            <button
              type="button"
              className="btn btn-ghost btn-xs"
              onClick={() => {
                if (paused || !autoScroll) {
                  scrollToBottom();
                } else {
                  setPaused(true);
                }
              }}
            >
              {paused || !autoScroll ? '回到底部' : '暂停'}
            </button>
          </div>
        </div>
      </div>

      <div
        className={`log-list${paused ? ' log-list-paused' : ''}`}
        ref={listRef}
        onScroll={onScroll}
      >
        {visible.length === 0 && (
          <div className="log-empty">
            {filter === 'all' && !query.trim() ? '暂无运行日志' : '当前筛选条件下没有日志'}
          </div>
        )}
        {visible.map((entry) => (
          <div key={entry.seq} className={`log-row log-${entry.level}`}>
            <span className="log-time mono">{formatClock(entry.time)}</span>
            <span className="log-level">{entry.level.toUpperCase()}</span>
            <span className="log-msg">{entry.message}</span>
          </div>
        ))}
      </div>
    </section>
  );
});
