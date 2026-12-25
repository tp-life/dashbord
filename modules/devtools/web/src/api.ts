import { api as rawApi } from './runtime';

const api = {
  get: <T,>(p: string) => rawApi<T>(`/api${p}`),
  post: <T = any,>(p: string, body?: unknown) =>
    rawApi<T>(`/api${p}`, { method: 'POST', body: body !== undefined ? JSON.stringify(body) : undefined }),
  put: <T = any,>(p: string, body?: unknown) =>
    rawApi<T>(`/api${p}`, { method: 'PUT', body: body !== undefined ? JSON.stringify(body) : undefined }),
  del: <T = any,>(p: string) => rawApi<T>(`/api${p}`, { method: 'DELETE' }),
};

export interface DevtoolsKV {
  key: string;
  value: string;
  enabled: boolean;
}

export interface DevtoolsAuth {
  type: 'none' | 'inherit' | 'bearer' | 'basic' | 'apikey';
  username?: string;
  key_name?: string;
  key_in?: 'header' | 'query';
  has_secret?: boolean;
  secret?: string;
}

export interface DevtoolsWSMessage {
  id: string;
  name: string;
  format: WSFormat;
  data: string;
}

export type WSFormat = 'text' | 'json' | 'hex' | 'base64';

export interface DevtoolsWS {
  subprotocols: string[];
  ping_sec: number;
  messages: DevtoolsWSMessage[];
}

export interface DevtoolsRequest {
  id: string;
  /** 'ws' = WebSocket, otherwise HTTP. */
  kind?: 'ws' | '';
  collection_id: string;
  folder_id: string;
  name: string;
  method: string;
  url: string;
  params: DevtoolsKV[];
  headers: DevtoolsKV[];
  body: { mode: 'none' | 'json' | 'raw' | 'urlencoded' | 'multipart'; raw?: string; form?: DevtoolsKV[] };
  auth: DevtoolsAuth;
  options: { timeout_sec: number; follow_redirects: boolean; insecure_tls: boolean; use_proxy: boolean };
  ws?: DevtoolsWS;
  sort: number;
}

export interface DevtoolsCollection {
  id: string;
  name: string;
  default_headers: DevtoolsKV[];
  auth: DevtoolsAuth;
  sort: number;
}

export interface DevtoolsFolder {
  id: string;
  collection_id: string;
  parent_id: string;
  name: string;
  sort: number;
}

export interface DevtoolsEnv {
  id: string;
  name: string;
  sort: number;
}

export interface DevtoolsVar {
  id: string;
  scope: 'global' | 'env' | 'collection';
  scope_id: string;
  key: string;
  value: string;
  secret: boolean;
  has_secret?: boolean;
  enabled: boolean;
}

export interface DevtoolsHistoryEntry {
  id: string;
  kind?: 'ws' | '';
  method: string;
  url: string;
  request_json: string;
  status_code: number;
  duration_ms: number;
  size_bytes: number;
  error?: string;
  created_at: number;
}

export interface SendResponse {
  status_code: number;
  status: string;
  headers: Record<string, string[]>;
  content_type: string;
  body: string;
  is_base64?: boolean;
  truncated?: boolean;
  size_bytes: number;
  /** A text/event-stream response: its content arrives as events, body stays empty. */
  stream?: boolean;
  timing: { dns_ms: number; connect_ms: number; tls_ms: number; ttfb_ms: number; total_ms: number };
  missing_vars?: string[];
  error?: string;
}

export interface SSEEvent {
  id?: string;
  event?: string;
  data: string;
  /** Milliseconds since the request was sent. */
  at_ms: number;
}

/** One line of the NDJSON answer of /http/stream. */
export type StreamLine =
  | { type: 'head' | 'done'; response: SendResponse }
  | { type: 'event'; event: SSEEvent };

/** What the panel reports about a WebSocket session (see ws_debug.go). */
export interface WSEvent {
  type: 'open' | 'message' | 'ping' | 'pong' | 'closed' | 'error';
  at: number;
  dir?: 'in' | 'out';
  binary?: boolean;
  /** Base64 when binary. */
  data?: string;
  size?: number;
  status?: string;
  headers?: Record<string, string[]>;
  subprotocol?: string;
  duration_ms?: number;
  code?: number;
  reason?: string;
  error?: string;
  missing_vars?: string[];
}

export interface ImportSummary {
  format: string;
  name: string;
  folders: number;
  requests: number;
  vars: number;
  sample: string[];
  warnings: string[] | null;
  collection_id?: string;
}

export interface Workspace {
  collections: DevtoolsCollection[];
  folders: DevtoolsFolder[];
  requests: DevtoolsRequest[];
  envs: DevtoolsEnv[];
  vars: DevtoolsVar[];
  history: DevtoolsHistoryEntry[];
}

export const devtoolsApi = {
  workspace: () => api.get<Workspace>('/devtools/http/workspace'),
  saveCollection: (c: Partial<DevtoolsCollection>) =>
    c.id ? api.put<DevtoolsCollection>(`/devtools/http/collections/${c.id}`, c) : api.post<DevtoolsCollection>('/devtools/http/collections', c),
  deleteCollection: (id: string) => api.del(`/devtools/http/collections/${id}`),
  saveFolder: (f: Partial<DevtoolsFolder>) => api.post<DevtoolsFolder>('/devtools/http/folders', f),
  deleteFolder: (id: string) => api.del(`/devtools/http/folders/${id}`),
  saveRequest: (r: Partial<DevtoolsRequest>) =>
    r.id ? api.put<DevtoolsRequest>(`/devtools/http/requests/${r.id}`, r) : api.post<DevtoolsRequest>('/devtools/http/requests', r),
  deleteRequest: (id: string) => api.del(`/devtools/http/requests/${id}`),
  saveEnv: (e: Partial<DevtoolsEnv>) =>
    e.id ? api.put<DevtoolsEnv>(`/devtools/http/envs/${e.id}`, e) : api.post<DevtoolsEnv>('/devtools/http/envs', e),
  deleteEnv: (id: string) => api.del(`/devtools/http/envs/${id}`),
  saveVar: (v: Partial<DevtoolsVar>) =>
    v.id ? api.put<DevtoolsVar>(`/devtools/http/vars/${v.id}`, v) : api.post<DevtoolsVar>('/devtools/http/vars', v),
  deleteVar: (id: string) => api.del(`/devtools/http/vars/${id}`),
  duplicateRequest: (id: string) => api.post<DevtoolsRequest>(`/devtools/http/requests/${id}/duplicate`),
  importFile: (content: string, save: boolean) => api.post<ImportSummary>('/devtools/import', { content, save }),
  importCurl: (command: string) => api.post<DevtoolsRequest>('/devtools/http/import-curl', { command }),
  exportCode: (request: DevtoolsRequest, env_id: string, format: 'curl' | 'go') =>
    api.post<{ code: string; missing_vars?: string[] }>('/devtools/http/export-code', { request, env_id, format }),
  clearHistory: () => api.del('/devtools/http/history'),
};

export const errText = (e: unknown, fallback: string) => (e instanceof Error && e.message ? e.message : fallback);
