import { api as rawApi } from './runtime';

const api = {
  get: <T,>(p: string) => rawApi<T>(`/api${p}`),
  post: <T = any,>(p: string, body?: unknown) =>
    rawApi<T>(`/api${p}`, { method: 'POST', body: body !== undefined ? JSON.stringify(body) : undefined }),
  put: <T = any,>(p: string, body?: unknown) =>
    rawApi<T>(`/api${p}`, { method: 'PUT', body: body !== undefined ? JSON.stringify(body) : undefined }),
  del: <T = any,>(p: string) => rawApi<T>(`/api${p}`, { method: 'DELETE' }),
};

export interface ScheduleState {
  reps: number;
  lapses: number;
  interval_days: number;
  ease: number;
  last_at?: string;
  due_at?: string;
  last_grade?: string;
  total_count: number;
}

export interface PracticeProblem {
  slug: string;
  frontend_id: string;
  title: string;
  title_cn: string;
  difficulty: 'Easy' | 'Medium' | 'Hard' | string;
  tags: string[];
  paid_only: boolean;
  schedule?: ScheduleState;
  flags?: PracticeProblemFlags;
}

export interface PracticeProblemFlags {
  slug: string;
  suspended: boolean;
  mastered: boolean;
  unordered_cmp: boolean;
}

export interface TestCase {
  name: string;
  input: string;
  expected: string;
}

export interface PracticeAttempt {
  id: string;
  slug: string;
  mode: string;
  started_at: string;
  finished_at: string;
  grade: 'again' | 'hard' | 'good' | 'easy';
  hints_used: number;
  used_answer: boolean;
  passed: boolean;
  code: string;
  duration_s: number;
  notes: string;
  ai_review: string;
}

export interface PracticeAnswer {
  slug: string;
  approach_md: string;
  code: string;
  verified: boolean;
  verify_note?: string;
  model: string;
  created_at: number;
}

export interface RunResult {
  run_id?: string;
  supported: boolean;
  unsupported_reason?: string;
  compile_ok: boolean;
  compile_output?: string;
  compile_errors?: { line: number; col: number; message: string }[];
  passed_all: boolean;
  passed_count: number;
  total_count: number;
  cases: {
    name: string;
    input: string;
    expected: string;
    actual: string;
    stdout?: string;
    error?: string;
    passed: boolean;
    duration_ms: number;
    timed_out?: boolean;
  }[];
}

export interface TodayItem {
  slug: string;
  frontend_id: string;
  title: string;
  title_cn: string;
  difficulty: string;
  tags: string[];
  reason: 'daily' | 'review' | 'list' | 'weak_tag';
  overdue_days?: number;
  done_today: boolean;
  schedule: ScheduleState;
}

export interface TodayPlan {
  date: string;
  streak: number;
  items: TodayItem[];
  due_problems: number;
  due_cards: number;
  pending_cards: number;
  daily_done: number;
}

export interface PracticeList {
  id: string;
  name: string;
  kind: 'builtin' | 'custom';
  slugs: string[];
  solved_count?: number;
  entries?: {
    slug: string;
    frontend_id: string;
    title: string;
    title_cn: string;
    difficulty: string;
    last_grade: string;
    solved: boolean;
  }[];
}

export interface PracticeDeck {
  id: string;
  name: string;
  suspended: boolean;
  sort: number;
  card_count?: number;
  pending_count?: number;
}

export interface PracticeCard {
  id: string;
  deck_id: string;
  kind: 'qa' | 'cloze' | 'concept';
  front: string;
  back: string;
  tags: string[];
  source_kind: string;
  source_id?: string;
  source_url?: string;
  status: 'pending' | 'active' | 'suspended' | 'mastered';
  created_at?: number;
  updated_at?: number;
}

export interface ParsedCard {
  kind: 'qa' | 'cloze' | 'concept';
  front: string;
  back: string;
  tags: string[];
}

export interface CardUnit {
  card: PracticeCard;
  cloze: number;
  schedule: ScheduleState;
  is_new: boolean;
  overdue_days: number;
}

export interface PracticeInterview {
  id: string;
  kind: 'algo' | 'design';
  topic: string;
  status: 'active' | 'finished';
  stage: string;
  started_at: string;
  finished_at?: string;
  report: string;
  scores_json: string;
  weak_tags?: string[];
  messages?: { id: string; role: string; content: string; created_at: string }[];
}

export interface PracticeSettings {
  daily_count: number;
  difficulty_pref: string;
  include_review: boolean;
  show_in_calendar: boolean;
  daily_new_cards: number;
  daily_max_reviews: number;
  run_timeout_sec: number;
  /** List the daily picks work through; empty: weakest tags. */
  recommend_source?: string;
}

export interface PracticeStats {
  streak: number;
  total_attempts: number;
  solved_problems: number;
  difficulty: Record<string, number>;
  due_problems: number;
  due_cards: number;
  heatmap: Record<string, number>;
  tag_mastery: { tag: string; total: number; solved: number; coverage: number; indep_rate: number; score: number }[];
  deck_stats: { deck_id: string; name: string; card_count: number; reviews: number; lapses: number; lapse_rate: number }[];
  hardest_cards: { card_id: string; front: string; deck_id: string; lapses: number; reviews: number }[];
  total_cards: number;
  total_card_revs: number;
}

export type ProblemStatus = '' | 'new' | 'wrong' | 'due' | 'mastered';

export interface CatalogSyncStatus {
  running: boolean;
  done: number;
  total: number;
  error?: string;
}

export const practiceApi = {
  today: () => api.get<TodayPlan>('/practice/today'),
  stats: () => api.get<PracticeStats>('/practice/stats'),
  getSettings: () => api.get<{ settings: PracticeSettings; pending_sync: number; local: { go_binary_path: string; interview_sync: boolean; interview_backup: boolean }; resolved_go: string; go_status_err: string }>('/practice/settings'),
  saveSettings: (body: { settings?: PracticeSettings; local?: { go_binary_path: string; interview_sync: boolean; interview_backup: boolean } }) =>
    api.put<{ pending_sync: number }>('/practice/settings', body),

  listProblems: (params?: { q?: string; difficulty?: string; tag?: string; status?: ProblemStatus; show_paid?: boolean }) => {
    const qs = new URLSearchParams();
    if (params?.q) qs.set('q', params.q);
    if (params?.difficulty) qs.set('difficulty', params.difficulty);
    if (params?.tag) qs.set('tag', params.tag);
    if (params?.status) qs.set('status', params.status);
    if (params?.show_paid) qs.set('show_paid', '1');
    return api.get<{ items: PracticeProblem[]; total: number; tags: string[] }>(`/practice/problems?${qs}`);
  },
  /** With a query: fetches the matches right away. Without: starts downloading the whole catalog. */
  searchCatalog: (q: string) => api.post<{ synced: number }>(`/practice/problems/sync-catalog?q=${encodeURIComponent(q)}`),
  startCatalogSync: () => api.post<CatalogSyncStatus>('/practice/problems/sync-catalog'),
  catalogSyncStatus: () => api.get<CatalogSyncStatus>('/practice/problems/sync-catalog'),
  getProblem: (slug: string) =>
    api.get<{
      problem: PracticeProblem;
      html: string;
      code_template: string;
      draft_code: string;
      draft_version: string;
      draft_access?: { scope: string; key: string };
      samples: TestCase[];
      attempts: PracticeAttempt[];
      schedule: ScheduleState;
      flags?: PracticeProblemFlags;
      has_answer: boolean;
      answer?: PracticeAnswer;
      run_supported: boolean;
      unsupported_reason?: string;
    }>(`/practice/problems/${encodeURIComponent(slug)}`),
  /** 以题目、代码、原版本和工作区标识提交，返回保存回执或并发版本，网络错误由调用方处理。 */
  saveDraft: (slug: string, code: string, version: string, scope: string) =>
    api.put<{ version: string; conflict?: boolean; code?: string }>(`/practice/problems/${encodeURIComponent(slug)}/draft`, { code, version, scope }),
  saveFlags: (slug: string, flags: Partial<PracticeProblemFlags>) =>
    api.put<PracticeProblemFlags>(`/practice/problems/${encodeURIComponent(slug)}/flags`, flags),
  runProblem: (slug: string, code: string, custom_cases: TestCase[] = []) =>
    api.post<RunResult>(`/practice/problems/${encodeURIComponent(slug)}/run`, { code, custom_cases }),
  formatGo: (slug: string, code: string) => api.post<{ code: string }>(`/practice/problems/${encodeURIComponent(slug)}/format`, { code }),
  createAttempt: (slug: string, body: Record<string, unknown>) =>
    api.post<PracticeAttempt>(`/practice/problems/${encodeURIComponent(slug)}/attempts`, body),
  reviewAttempt: (id: string) => api.post<PracticeAttempt>(`/practice/attempts/${encodeURIComponent(id)}/review`),
  deleteAttempt: (id: string) => api.del(`/practice/attempts/${encodeURIComponent(id)}`),
  saveAttemptNote: (id: string) => api.post<{ note_id: string }>(`/practice/attempts/${encodeURIComponent(id)}/save-note`),
  hint: (slug: string, level: number, code: string) =>
    api.post<{ level: number; hint: string }>(`/practice/problems/${encodeURIComponent(slug)}/hint`, { level, code }),
  answer: (slug: string, regenerate = false) =>
    api.post<PracticeAnswer>(`/practice/problems/${encodeURIComponent(slug)}/answer${regenerate ? '?regenerate=1' : ''}`),
  communitySolutions: (slug: string) =>
    api.get<{ items: { slug: string; title: string; author: string; summary: string; upvotes: number; url: string }[]; error?: string }>(
      `/practice/problems/${encodeURIComponent(slug)}/community-solutions`,
    ),
  askProblem: (slug: string, question: string, code: string, history: { q: string; a: string }[]) =>
    api.post<{ answer: string }>(`/practice/problems/${encodeURIComponent(slug)}/ask`, { question, code, history }),

  reviewQueue: () =>
    api.get<{
      problems: { slug: string; frontend_id: string; title: string; title_cn: string; difficulty: string; overdue_days: number; schedule: ScheduleState }[];
      cards: CardUnit[];
    }>('/practice/review'),

  listLists: () => api.get<{ items: PracticeList[] }>('/practice/lists'),
  createList: (body: { name: string; slugs: string[] }) => api.post<PracticeList>('/practice/lists', body),
  updateList: (id: string, body: { name: string; slugs: string[] }) => api.put<PracticeList>(`/practice/lists/${encodeURIComponent(id)}`, body),
  deleteList: (id: string) => api.del(`/practice/lists/${encodeURIComponent(id)}`),

  listDecks: () => api.get<{ items: PracticeDeck[] }>('/practice/decks'),
  createDeck: (body: Partial<PracticeDeck>) => api.post<PracticeDeck>('/practice/decks', body),
  updateDeck: (id: string, body: Partial<PracticeDeck>) => api.put<PracticeDeck>(`/practice/decks/${encodeURIComponent(id)}`, body),
  deleteDeck: (id: string) => api.del(`/practice/decks/${encodeURIComponent(id)}`),

  listCards: (params?: { deck_id?: string; status?: string }) => {
    const qs = new URLSearchParams();
    if (params?.deck_id) qs.set('deck_id', params.deck_id);
    if (params?.status) qs.set('status', params.status);
    return api.get<{ items: PracticeCard[] }>(`/practice/cards?${qs}`);
  },
  createCard: (body: Partial<PracticeCard>) => api.post<PracticeCard>('/practice/cards', body),
  updateCard: (id: string, body: Partial<PracticeCard>) => api.put<PracticeCard>(`/practice/cards/${encodeURIComponent(id)}`, body),
  deleteCard: (id: string) => api.del(`/practice/cards/${encodeURIComponent(id)}`),
  reviewCard: (id: string, cloze: number, grade: 'again' | 'hard' | 'good' | 'easy') =>
    api.post<{ review: { id: string }; schedule: ScheduleState }>(`/practice/cards/${encodeURIComponent(id)}/review`, { cloze, grade }),
  undoCardReview: (reviewId: string) => api.del(`/practice/card-reviews/${encodeURIComponent(reviewId)}`),
  batchCards: (ids: string[], op: { action: 'move'; deck_id: string } | { action: 'status'; status: PracticeCard['status'] } | { action: 'delete' }) =>
    api.post<{ done: number }>('/practice/cards/batch', { ids, ...op }),
  generateCards: (body: { title: string; text: string; deck_id?: string; source_kind?: string; source_id?: string; source_url?: string; max_cards?: number }) =>
    api.post<{ candidates: ParsedCard[] }>('/practice/cards/generate', body),
  importCards: (body: { format: 'markdown' | 'tsv'; deck_id: string; text: string }) =>
    api.post<{ imported: number }>('/practice/cards/import', body),

  designTopics: () => api.get<{ topics: { id: string; title: string; category: string; difficulty: string; hints: string[] }[]; stages: string[] }>('/practice/interviews/design-topics'),
  listInterviews: () => api.get<{ items: PracticeInterview[] }>('/practice/interviews'),
  startInterview: (kind: 'algo' | 'design', topic?: string) => api.post<PracticeInterview>('/practice/interviews', { kind, topic }),
  getInterview: (id: string) => api.get<PracticeInterview>(`/practice/interviews/${encodeURIComponent(id)}`),
  sendInterviewMsg: (id: string, content: string, code?: string, stage?: string) =>
    api.post(`/practice/interviews/${encodeURIComponent(id)}/message`, { content, code, stage }),
  finishInterview: (id: string) => api.post<{ interview: PracticeInterview; pending_cards: PracticeCard[] }>(`/practice/interviews/${encodeURIComponent(id)}/finish`),
  saveInterviewNote: (id: string) => api.post<{ note_id: string }>(`/practice/interviews/${encodeURIComponent(id)}/save-note`),
  deleteInterview: (id: string) => api.del(`/practice/interviews/${encodeURIComponent(id)}`),
};
