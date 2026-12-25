import type {
  ApiResponse,
  AttachmentsState,
  ConfigRequest,
  DeviceInfo,
  DiagnoseReport,
  HotspotDNSOptions,
  HotspotProxyOptions,
  HotspotStartOptions,
  HotspotStatus,
  LogEntry,
  RouterSecurityConfig,
  StartRequest,
  State,
  StopRequest,
  UpdateAttachmentRequest,
} from './types';

// 前端与 API 同源部署（同一个端口），因此这里使用绝对路径的相对形式。
// 具体端口由后端决定，不在前端硬编码。
export const API_BASE = '/api';

const TOKEN_STORAGE_KEY = 'rvt_session_token';

function initAuthToken(): string {
  try {
    const url = new URL(window.location.href);
    const fromQuery = url.searchParams.get('token');
    if (fromQuery) {
      sessionStorage.setItem(TOKEN_STORAGE_KEY, fromQuery);
      url.searchParams.delete('token');
      window.history.replaceState(null, '', url.pathname + url.search + url.hash);
      return fromQuery;
    }
    return sessionStorage.getItem(TOKEN_STORAGE_KEY) || '';
  } catch {
    return '';
  }
}

const sessionToken = initAuthToken();

/** 返回当前会话令牌（由后端启动时注入，供 fetch 与 SSE 鉴权使用）。 */
export function getAuthToken(): string {
  return sessionToken;
}

export class ApiError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'ApiError';
  }
}

async function jsonFetch<T>(path: string, init?: RequestInit): Promise<T> {
  let res: Response;
  const headers: Record<string, string> = { 'Content-Type': 'application/json' };
  if (sessionToken) {
    headers['X-RVT-Token'] = sessionToken;
  }
  try {
    res = await fetch(`${API_BASE}${path}`, {
      ...init,
      headers: {
        ...headers,
        ...(init?.headers as Record<string, string> | undefined),
      },
    });
  } catch (err) {
    throw new ApiError(`无法连接本地服务（${err instanceof Error ? err.message : '网络错误'}）`);
  }
  if (!res.ok) {
    let msg = `服务返回 HTTP ${res.status}`;
    try {
      const body = (await res.json()) as Partial<ApiResponse>;
      if (body && typeof body.error === 'string' && body.error.trim()) {
        msg = body.error;
      }
    } catch {
      // 非 JSON 错误响应保留状态码提示
    }
    throw new ApiError(msg);
  }
  try {
    return (await res.json()) as T;
  } catch {
    throw new ApiError('服务返回的数据不是合法 JSON');
  }
}

/** 通用请求包装：后端以 {ok,error} 表达业务失败。 */
async function callWithOk(path: string, body: unknown): Promise<ApiResponse> {
  const resp = await jsonFetch<ApiResponse>(path, {
    method: 'POST',
    body: JSON.stringify(body),
  });
  if (!resp || resp.ok !== true) {
    throw new ApiError(resp?.error || '未知错误');
  }
  return resp;
}

export function fetchState(): Promise<State> {
  return jsonFetch<State>('/state');
}

export function fetchDevices(): Promise<DeviceInfo[]> {
  return jsonFetch<DeviceInfo[]>('/devices');
}

export function fetchLogs(since?: string): Promise<LogEntry[]> {
  const q = since ? `?since=${encodeURIComponent(since)}` : '';
  return jsonFetch<LogEntry[]>(`/logs${q}`);
}

export function clearLogs(): Promise<ApiResponse> {
  return callWithOk('/logs/clear', {});
}

export function runDiagnose(): Promise<DiagnoseReport> {
  return jsonFetch<DiagnoseReport>('/diagnose', {
    method: 'POST',
    body: '{}',
  });
}

export function start(req: StartRequest): Promise<ApiResponse> {
  return callWithOk('/start', req);
}

export function stop(req: StopRequest): Promise<ApiResponse> {
  return callWithOk('/stop', req);
}

export function saveConfig(req: ConfigRequest): Promise<ApiResponse> {
  return callWithOk('/config', req);
}

/** 开关开机自启。写的是 HKCU 的启动项，不需要管理员权限。 */
export function setAutoStart(enabled: boolean): Promise<ApiResponse> {
  return callWithOk('/autostart', { enabled });
}

export function checkAttachments(serial: string): Promise<AttachmentsState> {
  return jsonFetch<AttachmentsState>('/attachments/check', {
    method: 'POST',
    body: JSON.stringify({ serial }),
  });
}

export function updateAttachments(req: UpdateAttachmentRequest): Promise<ApiResponse> {
  return callWithOk('/attachments/update', req);
}

export function fetchHotspot(): Promise<HotspotStatus> {
  return jsonFetch<HotspotStatus>('/hotspot');
}

export function saveHotspotConfig(opts: HotspotStartOptions): Promise<HotspotStatus> {
  return jsonFetch<HotspotStatus>('/hotspot/config', {
    method: 'POST',
    body: JSON.stringify({
      ssid: opts.ssid ?? '',
      password: opts.password ?? '',
      band: opts.band ?? '',
      sourceId: opts.sourceId ?? '',
    }),
  });
}

export function startHotspot(opts: HotspotStartOptions): Promise<HotspotStatus> {
  return jsonFetch<HotspotStatus>('/hotspot/start', {
    method: 'POST',
    body: JSON.stringify({
      ssid: opts.ssid ?? '',
      password: opts.password ?? '',
      band: opts.band ?? '',
      sourceId: opts.sourceId ?? '',
    }),
  });
}

export function stopHotspot(): Promise<HotspotStatus> {
  return jsonFetch<HotspotStatus>('/hotspot/stop', { method: 'POST', body: '{}' });
}

export function setHotspotClientBlocked(mac: string, ip: string, blocked: boolean): Promise<HotspotStatus> {
  return jsonFetch<HotspotStatus>('/hotspot/client/block', {
    method: 'POST',
    body: JSON.stringify({ mac, ip, blocked }),
  });
}

export function startHotspotWired(publicGuid: string, privateGuid: string): Promise<HotspotStatus> {
  return jsonFetch<HotspotStatus>('/hotspot/wired/start', {
    method: 'POST',
    body: JSON.stringify({ publicGuid, privateGuid }),
  });
}

export function stopHotspotWired(): Promise<HotspotStatus> {
  return jsonFetch<HotspotStatus>('/hotspot/wired/stop', { method: 'POST', body: '{}' });
}

export function configureHotspotProxy(opts: HotspotProxyOptions): Promise<HotspotStatus> {
  return jsonFetch<HotspotStatus>('/hotspot/proxy', {
    method: 'POST',
    body: JSON.stringify(opts),
  });
}

export function configureHotspotDNS(opts: HotspotDNSOptions): Promise<HotspotStatus> {
  return jsonFetch<HotspotStatus>('/hotspot/dns', {
    method: 'POST',
    body: JSON.stringify(opts),
  });
}

export function configureHotspotSecurity(opts: RouterSecurityConfig): Promise<HotspotStatus> {
  return jsonFetch<HotspotStatus>('/hotspot/security', {
    method: 'POST',
    body: JSON.stringify(opts),
  });
}

export function elevateHotspot(): Promise<ApiResponse> {
  return callWithOk('/hotspot/elevate', {});
}

