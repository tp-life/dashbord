import { api as rawApi } from '../../api';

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

export interface DevtoolsRequest {
  id: string;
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
  timing: { dns_ms: number; connect_ms: number; tls_ms: number; ttfb_ms: number; total_ms: number };
  missing_vars?: string[];
  error?: string;
}

export interface InboxItem {
  id: string;
  group: 'notification' | 'review' | 'my_pr' | 'issue' | 'release';
  repo: string;
  title: string;
  subtitle?: string;
  url: string;
  unread: boolean;
  ci_state?: string;
  tag_name?: string;
  body?: string;
  updated_at: string;
}

export interface InboxSnapshot {
  items: InboxItem[];
  unread_notifs: number;
  review_count: number;
  my_pr_count: number;
  fetched_at: number;
  poll_interval: number;
  error?: string;
}

export const devtoolsApi = {
  workspace: () =>
    api.get<{
      collections: DevtoolsCollection[];
      folders: DevtoolsFolder[];
      requests: DevtoolsRequest[];
      envs: DevtoolsEnv[];
      vars: DevtoolsVar[];
      history: DevtoolsHistoryEntry[];
    }>('/devtools/http/workspace'),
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
  send: (request: DevtoolsRequest, env_id: string) => api.post<SendResponse>('/devtools/http/send', { request, env_id }),
  importCurl: (command: string) => api.post<DevtoolsRequest>('/devtools/http/import-curl', { command }),
  exportCode: (request: DevtoolsRequest, format: 'curl' | 'go') => api.post<{ code: string }>('/devtools/http/export-code', { request, format }),
  clearHistory: () => api.del('/devtools/http/history'),

  inbox: () => api.get<InboxSnapshot>('/devtools/github/inbox'),
  refreshInbox: () => api.post<InboxSnapshot>('/devtools/github/refresh'),
  markNotifRead: (id: string) => api.post(`/devtools/github/notifications/${encodeURIComponent(id)}/read`),
  releaseSummary: (repo: string, tag: string, body: string) =>
    api.post<{ summary: string }>('/devtools/github/release-summary', { repo, tag, body }),
  getGHSettings: () => api.get<{ watched_repos: string[]; watch_star_releases: boolean; release_repos: string[]; star_release_limit: number }>('/devtools/github/settings'),
  saveGHSettings: (cfg: { watched_repos: string[]; watch_star_releases: boolean; release_repos: string[]; star_release_limit: number }) =>
    api.put('/devtools/github/settings', cfg),
};
