import { useCallback, useEffect, useRef, useState } from 'react';
import {
  ApiError,
  checkAttachments,
  clearLogs,
  fetchDevices,
  fetchLogs,
  fetchState,
  runDiagnose,
  saveConfig,
  setAutoStart,
  start,
  stop,
  updateAttachments,
} from '../api';
import { useEventStream, type StreamEvent, type StreamStatus } from './useEventStream';
import type {
  ConfigRequest,
  DeviceInfo,
  DiagnoseReport,
  LogEntry,
  Mode,
  StartRequest,
  StopRequest,
  State,
  UpdateAttachmentRequest,
} from '../types';

const MAX_LOG_ROWS = 500;

export interface BackendStore {
  state: State | null;
  devices: DeviceInfo[];
  logs: LogEntry[];
  /** 后端 state.lastError */
  lastError: string;
  /** 后端 state.adbError：设备枚举失败的原因（adb 服务端无响应等） */
  adbError: string;
  /** 后端 state.adbRestarting：正在自动重启 adb 服务端 */
  adbRestarting: boolean;
  /** 本地 API 调用产生的错误 */
  apiError: string;
  busy: boolean;
  stream: StreamStatus;
  refresh: () => Promise<void>;
  refreshDevices: () => Promise<void>;
  doStart: (req: StartRequest) => Promise<void>;
  doStop: (req: StopRequest) => Promise<void>;
  doSaveConfig: (req: ConfigRequest) => Promise<void>;
  doSetAutoStart: (enabled: boolean) => Promise<void>;
  doCheckAttachments: (serial: string) => Promise<void>;
  doUpdateAttachments: (req: UpdateAttachmentRequest) => Promise<void>;
  doClearLogs: () => Promise<void>;
  doDiagnose: () => Promise<DiagnoseReport>;
  clearApiError: () => void;
}

/**
 * 聚合后端状态：初次拉取 + SSE 增量推送。
 */
export function useBackend(): BackendStore {
  const [state, setState] = useState<State | null>(null);
  const [devices, setDevices] = useState<DeviceInfo[]>([]);
  const [logs, setLogs] = useState<LogEntry[]>([]);
  const [apiError, setApiError] = useState('');
  const [busy, setBusy] = useState(false);

  // 日志去重：后端 /api/logs 与 SSE 可能送来同一条。
  const seenLogs = useRef<Set<string>>(new Set());

  const pushLogs = useCallback((entries: LogEntry[]) => {
    if (entries.length === 0) return;
    const fresh: LogEntry[] = [];
    for (const entry of entries) {
      const key = `${entry.time}|${entry.level}|${entry.message}`;
      if (seenLogs.current.has(key)) continue;
      seenLogs.current.add(key);
      fresh.push(entry);
    }
    if (fresh.length === 0) return;
    if (seenLogs.current.size > MAX_LOG_ROWS * 2) {
      seenLogs.current = new Set(Array.from(seenLogs.current).slice(-MAX_LOG_ROWS));
    }
    setLogs((prev) => {
      const next = [...prev, ...fresh];
      return next.length > MAX_LOG_ROWS ? next.slice(next.length - MAX_LOG_ROWS) : next;
    });
  }, []);

  const pushLog = useCallback((entry: LogEntry) => {
    pushLogs([entry]);
  }, [pushLogs]);

  const refresh = useCallback(async () => {
    try {
      const next = await fetchState();
      setState(next);
      setApiError('');
      if (Array.isArray(next.devices)) {
        setDevices(next.devices);
      }
    } catch (err) {
      setApiError(err instanceof Error ? err.message : String(err));
    }
  }, []);

  const refreshDevices = useCallback(async () => {
    try {
      const list = await fetchDevices();
      setDevices(Array.isArray(list) ? list : []);
    } catch (err) {
      setApiError(err instanceof Error ? err.message : String(err));
    }
  }, []);

  useEffect(() => {
    void refresh();
    void refreshDevices();
    fetchLogs()
      .then((list) => {
        const entries = Array.isArray(list) ? list : [];
        pushLogs(entries);
      })
      .catch(() => {
        /* 历史日志拿不到不影响主流程，SSE 会继续补齐 */
      });
  }, [refresh, refreshDevices, pushLogs]);

  const handleEvent = useCallback(
    (event: StreamEvent) => {
      if (event.type === 'state') {
        setState(event.data);
        if (Array.isArray(event.data.devices)) {
          setDevices(event.data.devices);
        }
      } else {
        pushLog(event.data);
      }
    },
    [pushLog],
  );

  const stream = useEventStream(handleEvent);

  // 兜底轮询：SSE 没连上（或中途断线重连期间）时，界面不能靠旧快照停住。
  // 没有这一层，任何一次事件流失效都会让设备状态永久冻结在首屏——那时后端
  // 早已识别到手机，界面却一直显示「未检测到设备」。
  useEffect(() => {
    if (stream === 'open') return;
    const id = window.setInterval(() => {
      void refresh();
    }, 3000);
    return () => window.clearInterval(id);
  }, [stream, refresh]);

  const runAction = useCallback(async (action: () => Promise<unknown>) => {
    setBusy(true);
    try {
      await action();
      setApiError('');
    } catch (err) {
      const msg =
        err instanceof ApiError ? err.message : err instanceof Error ? err.message : String(err);
      setApiError(msg);
    } finally {
      setBusy(false);
    }
  }, []);

  const doStart = useCallback(
    (req: StartRequest) => runAction(async () => {
      await start(req);
      await refresh();
    }),
    [runAction, refresh],
  );

  const doStop = useCallback(
    (req: StopRequest) => runAction(async () => {
      await stop(req);
      await refresh();
    }),
    [runAction, refresh],
  );

  const doSaveConfig = useCallback(
    (req: ConfigRequest) => runAction(async () => {
      await saveConfig(req);
      await refresh();
    }),
    [runAction, refresh],
  );

  const clearApiError = useCallback(() => setApiError(''), []);

  const doSetAutoStart = useCallback(
    (enabled: boolean) => runAction(async () => {
      await setAutoStart(enabled);
      await refresh();
    }),
    [runAction, refresh],
  );

  const doCheckAttachments = useCallback(
    (serial: string) => runAction(async () => {
      const next = await checkAttachments(serial);
      setState((prev) => (prev ? { ...prev, attachments: next } : prev));
    }),
    [runAction],
  );

  const doUpdateAttachments = useCallback(
    (req: UpdateAttachmentRequest) => runAction(async () => {
      await updateAttachments(req);
      await refresh();
    }),
    [runAction, refresh],
  );

  const doClearLogs = useCallback(async () => {
    try {
      await clearLogs();
      seenLogs.current.clear();
      setLogs([]);
      setApiError('');
    } catch (err) {
      const msg =
        err instanceof ApiError ? err.message : err instanceof Error ? err.message : String(err);
      setApiError(msg);
    }
  }, []);

  const doDiagnose = useCallback(async (): Promise<DiagnoseReport> => {
    const report = await runDiagnose();
    setApiError('');
    return report;
  }, []);

  return {
    state,
    devices,
    logs,
    lastError: state?.lastError ?? '',
    adbError: state?.adbError ?? '',
    adbRestarting: state?.adbRestarting ?? false,
    apiError,
    busy,
    stream,
    refresh,
    refreshDevices,
    doStart,
    doStop,
    doSaveConfig,
    doSetAutoStart,
    doCheckAttachments,
    doUpdateAttachments,
    doClearLogs,
    doDiagnose,
    clearApiError,
  };
}

export type { Mode };
