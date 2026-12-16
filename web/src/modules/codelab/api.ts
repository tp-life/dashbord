import { api as rawApi } from '../../api';

const api = {
  get: <T,>(p: string) => rawApi<T>(`/api${p}`),
  post: <T = any,>(p: string, body?: unknown) =>
    rawApi<T>(`/api${p}`, { method: 'POST', body: body !== undefined ? JSON.stringify(body) : undefined }),
  put: <T = any,>(p: string, body?: unknown) =>
    rawApi<T>(`/api${p}`, { method: 'PUT', body: body !== undefined ? JSON.stringify(body) : undefined }),
  del: <T = any,>(p: string) => rawApi<T>(`/api${p}`, { method: 'DELETE' }),
};

export interface RecommendedRepo {
  repo: string;
  remote_url: string;
  name: string;
  focus: string;
  difficulty: number;
  ref: string;
  subdir: string;
  start_file: string;
  reason: string;
}

/** Background clone on this machine: running, or failed until the next try. */
export interface CloneStatus {
  running: boolean;
  error?: string;
  /** The recorded commit is gone from the remote; the newest version can be used instead. */
  pinned_missing?: boolean;
}

export interface CodelabRepo {
  id: string;
  remote_url: string;
  display_name: string;
  ref: string;
  commit: string;
  subdir: string;
  local_dir?: string;
  source?: string;
  cloned: boolean;
  routes_count?: number;
  steps_total?: number;
  steps_done?: number;
  files_read?: number;
  clone?: CloneStatus;
  /** Unix seconds of the last read file, finished step or new route. */
  last_active_at?: number;
  next_step?: CodelabNextStep;
}

/** First unfinished step of the most recently used route. */
export interface CodelabNextStep extends CodelabRouteStep {
  route_id: string;
  goal: string;
  index: number;
  total: number;
}

export interface CodelabMap {
  id: string;
  repo_id: string;
  commit: string;
  one_liner: string;
  summary_md: string;
  mermaid: string;
  model: string;
  created_at: number;
}

export interface CodelabRouteStep {
  file: string;
  symbol?: string;
  line?: number;
  question: string;
  est_min: number;
}

export interface CodelabProgress {
  id: string;
  route_id: string;
  step_index: number;
  done_at: number;
  notes: string;
}

export interface CodelabRoute {
  id: string;
  repo_id: string;
  commit: string;
  goal: string;
  steps: CodelabRouteStep[];
  progress?: CodelabProgress[];
}

export interface CodelabMark {
  id: string;
  repo_id: string;
  commit: string;
  file: string;
  line: number;
  kind: string;
  content: string;
}

export interface CodelabQuizItem {
  question: string;
  key_points: string;
  answer: string;
  /** good | partial | poor; empty before grading. */
  verdict: string;
  feedback: string;
  graded_at: number;
}

/** Latest quiz of one file. */
export interface CodelabQuiz {
  id: string;
  repo_id: string;
  commit: string;
  file: string;
  items: CodelabQuizItem[];
  created_at: number;
}

export interface CodeSearchHit {
  file: string;
  line: number;
  text: string;
}

export interface CallEdge {
  caller: string;
  caller_file: string;
  caller_line: number;
  callee: string;
  via_interface: boolean;
  /** Hops from the symbol (call chains only). */
  level?: number;
}

export interface SymbolLookup {
  name: string;
  defs: { name: string; full: string; kind: string; file: string; line: number }[];
  callers: CallEdge[];
  callees: CallEdge[];
}

/** A place in the repository: line from 1, UTF-16 columns from 0. */
export interface NavLoc {
  file: string;
  line: number;
  col: number;
  end: number;
  text?: string;
  kind?: 'def' | 'call' | 'ref';
  /** Function around it. */
  in?: string;
}

export interface NavInfo {
  found: boolean;
  name?: string;
  kind?: string;
  signature?: string;
  doc?: string;
  defs: NavLoc[];
  at_def: boolean;
  external?: boolean;
  url?: string;
}

export interface NavRefs {
  refs: NavLoc[];
  impls: NavLoc[];
  truncated: boolean;
}

/** The TypeScript compiler behind navigation in TypeScript, downloaded on request. */
export interface TSTools {
  supported: boolean;
  reason?: string;
  installed: boolean;
  installing: boolean;
  error?: string;
  version: string;
}

const navQuery = (p: { file: string; line: number; col: number }) => `path=${encodeURIComponent(p.file)}&line=${p.line}&col=${p.col}`;

export interface CodelabQA {
  id: string;
  repo_id: string;
  file: string;
  start_line: number;
  end_line: number;
  question: string;
  answer: string;
  created_at: number;
}

export interface CodelabFileRead {
  id: string;
  repo_id: string;
  commit: string;
  path: string;
  read_at: number;
}

export interface AnalysisResult {
  module_path: string;
  subdir: string;
  mode: 'typed' | 'syntax_fallback';
  fallback_warning?: string;
  packages: { import_path: string; rel_dir: string; name: string; files: number; loc: number; has_tests: boolean; inbound_deps: number; is_core: boolean; imports: string[] }[];
  dep_edges: { from: string; to: string }[];
  types: { pkg: string; name: string; kind: string; file: string; line: number; methods: string[]; ref_count: number }[];
  impls: { interface_pkg: string; interface_name: string; concrete_pkg: string; concrete_name: string; concrete_file: string; concrete_line: number }[];
  entrypoints: { kind: string; name: string; detail: string; file: string; line: number }[];
  call_edges: CallEdge[];
  symbols: { name: string; full: string; kind: string; pkg: string; file: string; line: number; end_line: number }[];
  files: { path: string; pkg: string; loc: number }[];
}

export const codelabApi = {
  recommended: () => api.get<{ items: RecommendedRepo[] }>('/codelab/recommended'),
  importableProjects: () => api.get<{ items: { id: string; name: string; repo_url: string; local_dir: string }[] }>('/codelab/projects-importable'),
  getSettings: () => api.get<{ settings: { call_graph_depth: number; auto_gen_map: boolean }; local: { clone_root: string }; effective_clone_dir: string }>('/codelab/settings'),
  saveSettings: (body: { settings?: { call_graph_depth: number; auto_gen_map: boolean }; local?: { clone_root: string } }) => api.put('/codelab/settings', body),

  listRepos: () => api.get<{ items: CodelabRepo[] }>('/codelab/repos'),
  addRepo: (body: { remote_url?: string; display_name?: string; ref?: string; subdir?: string; project_id?: string; local_dir?: string; auto_clone?: boolean }) =>
    api.post<{ repo: CodelabRepo; existed?: boolean }>('/codelab/repos', body),
  getRepo: (id: string) =>
    api.get<{ repo: CodelabRepo; map?: CodelabMap; routes: CodelabRoute[]; marks: CodelabMark[]; qa: CodelabQA[]; files_read: CodelabFileRead[]; clone?: CloneStatus; switchable: boolean; start_file?: string; quizzes?: CodelabQuiz[] }>(
      `/codelab/repos/${encodeURIComponent(id)}`,
    ),
  deleteRepo: (id: string) => api.del(`/codelab/repos/${encodeURIComponent(id)}`),
  /** Starts cloning in the background; `latest` gives up the recorded commit. */
  cloneRepo: (id: string, latest = false) => api.post<{ clone?: CloneStatus }>(`/codelab/repos/${encodeURIComponent(id)}/clone${latest ? '?latest=1' : ''}`),
  checkoutRepo: (id: string, ref: string, subdir: string) =>
    api.post<CodelabRepo>(`/codelab/repos/${encodeURIComponent(id)}/checkout`, { ref, subdir }),
  analyze: (id: string) => api.post<AnalysisResult>(`/codelab/repos/${encodeURIComponent(id)}/analyze`),
  getAnalysis: (id: string) => api.get<AnalysisResult & { analyzed?: boolean; error?: string }>(`/codelab/repos/${encodeURIComponent(id)}/analysis`),
  readFile: (id: string, path: string) => api.get<{ path: string; content: string }>(`/codelab/repos/${encodeURIComponent(id)}/file?path=${encodeURIComponent(path)}`),
  findSymbol: (id: string, name: string) =>
    api.get<SymbolLookup>(`/codelab/repos/${encodeURIComponent(id)}/symbol?name=${encodeURIComponent(name)}`),
  /** Call chain with the depth from the module settings. */
  callGraph: (id: string, symbol: string, dir: 'up' | 'down') =>
    api.get<{ edges: CallEdge[] | null }>(`/codelab/repos/${encodeURIComponent(id)}/callgraph?symbol=${encodeURIComponent(symbol)}&dir=${dir}`),
  tree: (id: string) => api.get<{ files: { path: string; size: number }[]; truncated: boolean }>(`/codelab/repos/${encodeURIComponent(id)}/tree`),
  search: (id: string, q: string) =>
    api.get<{ items: CodeSearchHit[]; truncated: boolean }>(`/codelab/repos/${encodeURIComponent(id)}/search?q=${encodeURIComponent(q)}`),

  tsTools: () => api.get<TSTools>('/codelab/ts-tools'),
  installTSTools: () => api.post<TSTools>('/codelab/ts-tools/install'),
  navInfo: (id: string, p: { file: string; line: number; col: number }) => api.get<NavInfo>(`/codelab/repos/${encodeURIComponent(id)}/nav/info?${navQuery(p)}`),
  navReferences: (id: string, p: { file: string; line: number; col: number }) =>
    api.get<NavRefs>(`/codelab/repos/${encodeURIComponent(id)}/nav/references?${navQuery(p)}`),
  navTokens: (id: string, path: string) =>
    api.get<{ tokens: { l: number; c: number; k: string }[] }>(`/codelab/repos/${encodeURIComponent(id)}/nav/tokens?path=${encodeURIComponent(path)}`),

  genMap: (id: string) => api.post<CodelabMap>(`/codelab/repos/${encodeURIComponent(id)}/map`),
  genRoute: (id: string, goal: string) => api.post<CodelabRoute>(`/codelab/repos/${encodeURIComponent(id)}/routes`, { goal }),
  deleteRoute: (routeId: string) => api.del(`/codelab/routes/${encodeURIComponent(routeId)}`),
  /** Leaving out `notes` keeps the ones already written. */
  toggleProgress: (routeId: string, idx: number, done: boolean, notes?: string) =>
    api.put(`/codelab/routes/${encodeURIComponent(routeId)}/steps/${idx}`, { done, notes }),
  ask: (id: string, body: { file: string; start_line: number; end_line: number; question: string }) =>
    api.post<CodelabQA>(`/codelab/repos/${encodeURIComponent(id)}/ask`, body),
  quiz: (id: string, body: { file: string; question?: string; user_answer?: string }) =>
    api.post<CodelabQuiz>(`/codelab/repos/${encodeURIComponent(id)}/quiz`, body),
  deleteQA: (qaId: string) => api.del(`/codelab/qa/${encodeURIComponent(qaId)}`),
  exportNote: (id: string) => api.post<{ note_id: string }>(`/codelab/repos/${encodeURIComponent(id)}/export-note`),
  saveMark: (id: string, body: { id?: string; file: string; line: number; kind?: string; content: string }) =>
    api.post<CodelabMark>(`/codelab/repos/${encodeURIComponent(id)}/marks`, body),
  deleteMark: (markId: string) => api.del(`/codelab/marks/${encodeURIComponent(markId)}`),
  toggleFileRead: (id: string, path: string, read: boolean) =>
    api.post(`/codelab/repos/${encodeURIComponent(id)}/read`, { path, read }),
};
