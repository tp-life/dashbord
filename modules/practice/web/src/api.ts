// 学习模块内部的 HTTP 消息和请求适配器。
import { confirmedPost } from './TutorConsent';
import { api as rawApi } from './runtime';

const api = {
  get: <T,>(p: string) => rawApi<T>(`/api${p}`),
  post: <T = any,>(p: string, body?: unknown) =>
    confirmedPost<T>(p, body),
  put: <T = any,>(p: string, body?: unknown) =>
    rawApi<T>(`/api${p}`, { method: 'PUT', body: body !== undefined ? JSON.stringify(body) : undefined }),
  del: <T = any,>(p: string) => rawApi<T>(`/api${p}`, { method: 'DELETE' }),
};

/** 复习策略只允许明确版本。固定周期的失败规则与目标保持率分别由对应算法校验。 */
export interface ReviewPolicy {
  algorithm: 'sm2' | 'fsrs' | 'fixed'
  version: string
  retention?: number
  days?: number[]
  failure?: 'reset' | 'step'
}

/** 个人保持率建议仅含临时统计。样本不足或近期误差未改善时，服务端省略建议值。 */
export interface RetentionAdvice {
  target: number
  suggested?: number
  samples: number
  units: number
  verified: number
  observed: number
  expected: number
  reason: string
}

/** 修订保留旧参数，回退仍走完整预览流程。 */
export interface PolicyHead {
  parent?: string
  at?: number
  range?: { count: number; first: number; last: number }
  id: string
  seq: number
  policy: ReviewPolicy
  before?: ReviewPolicy
}

/** 同一批评分下的逐日比较。凭据只对应当前方案，不能复用到其他日期或参数。 */
export interface PolicyPreview {
  head: PolicyHead
  target: ReviewPolicy
  dates: string[]
  before: number[]
  after: number[]
  changes: { key: string; title: string; before: string; after: string }[]
  pending: number
  units: number
  zone: string
  token: string
}

export interface ScheduleState {
  /** 仅对证据充分的 FSRS 单元提供当次估计，旧协议和未知风险保持缺省。 */
  risk?: 'steady' | 'watch' | 'high'
  pending?: number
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

/** 历史修订和当前并发版本分开展示，客户端无需按时间戳推断覆盖顺序。 */
export type CauseRevision = { id: string; seq: number; kind: string; more?: string[]; parents?: string[] }
export type Attribution = { kinds: string[]; heads: string[] }

/** 评估摘要只含已确认的原始自评、用例数量和归因历史，不携带执行凭据。 */
export interface AttemptAssessment {
  raw?: string
  run?: { result: 'passed' | 'failed' | 'compile'; samples: number; total: number; passed: number; version: string; at: number }
  causes?: CauseRevision[]
}

/** 每次失败只传最低限度的题面摘要和定位号。专项回答、参考答案与算法代码均留在原训练页。 */
export type MistakeEntry = {
  id: string; kind: 'code' | 'quiz' | 'retell'; question: string; version?: string; prompt?: string
  at: number; state: string; resolution?: string; resolved_at?: number; attribution: Attribution
}
/** 跨题索引使用稳定知识点标识。历史引用可悬空，知识点不可用时仍允许查阅。 */
export type MistakeGroup = {
  concept: string; scene: string; cause: string; first: number; last: number; questions: number; open: number; history: string[]
}
export type MistakeTarget = { id: string; name: string; available: boolean; scenes: string[] }
export type GroupReport = MistakeReport & {
  targets: Record<string, MistakeTarget>
  index: { groups: MistakeGroup[]; entries: Record<string, MistakeEntry>; incomplete: boolean }
}
/** 组卷前临时携带原作答号，不在网址、偏好或设备副本中保存。 */
export type RetrySelection = Pick<MistakeGroup, 'concept' | 'scene' | 'cause'> & { ids: string[] }

/** 错题投影由全部作答重算。列表只取当前题名，离线缺失题库时沿用稳定题目标识。 */
export interface MistakeReport {
  tags?: Record<string, string[]>
  titles: Record<string, string>
  total: number; independent: number; unverified: number; future: number
  items: {
    slug: string; state: string; count: number; first: number; last: number; cause: string; latest: string; attribution: Attribution
    facts: { id: string; at: number; grade: string; hints: number; answer: boolean; assessment?: AttemptAssessment }[]
  }[]
}

/** 既有作答可无评估信息，不能通过旧版布尔值推测当时的验证方式。 */
export interface PracticeAttempt {
  assessment?: AttemptAssessment;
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

/** 题库运行结果只涵盖已选用例。缺少期望值的用例单独标记，不能进入通过统计。 */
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
    observed?: boolean;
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
  reason: 'daily' | 'review' | 'list' | 'weak_tag' | 'planned';
  overdue_days?: number;
  done_today: boolean;
  schedule: ScheduleState;
}

/** 今日页的可携带偏好。标准模式沿用历史设置的空值，不改变既有记录。 */
export interface TodayDisplay {
  density?: '' | 'compact' | 'pro';
  hide_streak?: boolean;
}

/** 今日练习统计和可选的视图偏好。 */
/** 休假操作只提交安排和用户看到的父版本，服务端决定时间和逻辑序号。 */
export type BreakAction = 'pause' | 'resume' | 'adjust' | 'normal'
export type BreakRequest = { id: string; parents: string[]; mode: BreakAction; zone: string; return?: string; cards?: number; problems?: number }
export type BreakProgress = {
  refresh_after: number
  window: { heads: string[]; choices: (BreakRequest & { at: number })[]; paused: boolean; incomplete: boolean; zone: string; return?: string; cards: number; problems: number }
  card_backlog: number; card_held: number; problem_backlog: number; problem_held: number
}

export interface TodayPlan extends TodayDisplay {
  accepted?: boolean;
  review_paused?: boolean;
  refresh_after?: number;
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

/** 挖空核对只保存在当前对话框。答案列表对应一个共同评分的编号，不按出现位置分派成绩。 */
export type ClozeBinding = { number: number; previous?: number; answers: string[] };
export interface ClozePreview {
  before: ClozeBinding[] | null;
  after: ClozeBinding[] | null;
  preserved?: string;
  reason?: string;
  reviews: Record<number, number>;
  total: number;
  confirm: string;
}

/** 知识卡片含编辑时的字段版本。预览期间保留打开时的原值以便服务端判断并发修改。 */
export interface PracticeCard {
  field_ts?: Record<string, number>;
  id: string;
  deck_id: string;
  kind: 'qa' | 'cloze' | 'concept';
  front: string;
  back: string;
  tags: string[];
  source_kind: string;
  source_id?: string;
  source_url?: string;
  status: 'pending' | 'active' | 'suspended' | 'mastered' | 'withdrawn';
  created_at?: number;
  updated_at?: number;
}

export interface ParsedCard {
  kind: 'qa' | 'cloze' | 'concept';
  front: string;
  back: string;
  tags: string[];
}

/** 评分只在当前工作区获得解密权限。仅主动开启离线启动时，允许保存以独立口令加密的密钥。 */
export interface ReviewAccess { scope: string; key: string }
/** 普通卡片疑问只携带预设原因和原卡版本。时间用于跨端排序，解决状态单向合并。 */
export interface ReviewDoubt {
  id: string; card_id: string; cloze: number; version: string; order: number
  reason: 'explain' | 'answer' | 'source'; solved: boolean
}
/** 标题和改版提示来自本次查询，不进入本机补交和同步载荷。 */
export type OpenDoubt = ReviewDoubt & { title: string; changed: boolean }
export interface RatingBaseline { scope: string; version: string; at: number }
export interface CardUnit {
  version?: string;
  card: PracticeCard;
  cloze: number;
  schedule: ScheduleState;
  is_new: boolean;
  overdue_days: number;
}

/** 重练引用原评分和当时的卡面版本，顺序与重复次数仅用于派发，不参与排期。 */
export interface RelearnUnit extends CardUnit { review_id: string; order: number; repeats?: number }
export interface RelearnStep { review_id: string; action: 'repeat' | 'finish' | 'undo'; target?: string; order: number }

/** 传统面试与岗位复盘共用历史记录，岗位场次只允许保存已确认的自评与文字问答。 */
export interface PracticeInterview {
  id: string;
  kind: 'algo' | 'design' | 'job' | 'architecture';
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

/** 随学习模块同步的练习与展示设置。 */
export interface PracticeSettings extends TodayDisplay {
  weekly_days?: number;
  rest_days?: number;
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
  hide_streak?: boolean;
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

/** 本机配置仅用于当前工作台的表单比对，路径和许可均不得进入学习偏好或同步。 */
export type PracticeLocal = { go_binary_path: string; interview_sync: boolean; interview_backup: boolean }

export const practiceApi = {
  /** 无参数，异步返回当前策略及基线是否就绪，读取失败由表单显示。 */
  reviewPolicy: () => api.get<{ head: PolicyHead; waiting: boolean; blocked: boolean; history: PolicyHead[] }>('/practice/review-policy?history=1'),
  /** 接收整数目标百分比，异步读取本人有效评分的回放结果，非法范围或基线未就绪时由表单提示。 */
  retentionAdvice: (target: number) => api.get<RetentionAdvice>('/practice/review-policy/retention?target=' + target),
  /** 接收目标参数，异步返回比较结果。非法参数或缺少配置基线时拒绝。 */
  previewPolicy: (target: ReviewPolicy) => api.post<PolicyPreview>('/practice/review-policy/preview', { target }),
  /** 接收已预览方案，异步返回新修订；凭据过期或保存失败时需要重新比较。 */
  /** confirmPolicy 接收已核对的策略预览和可选后台工作区 scope，返回新版本；身份或评分变化时拒绝应用。 */
  confirmPolicy: ({ target, token }: PolicyPreview, scope?: string) => !scope
    ? api.post<PolicyHead>('/practice/review-policy/confirm', { target, token })
    : rawApi<PolicyHead>('/api/practice/review-policy/confirm', {
      method: 'POST', headers: { 'X-Practice-Scope': scope }, body: JSON.stringify({ target, token }),
    }),
  today: () => api.get<TodayPlan>('/practice/today'),
  stats: () => api.get<PracticeStats>('/practice/stats'),
  /** getSettings 无参数，返回本机授权、可携带偏好和同步状态。读取失败由表单阻止保存。 */
  getSettings: () => api.get<{ settings: PracticeSettings; pending_sync: number; legacy_peer: boolean; local: PracticeLocal; resolved_go: string; go_status_err: string }>('/practice/settings'),
  /** retrySync 无参数，仅尝试补登本机队列，异步返回剩余数量。服务不可用时拒绝请求，不触发模型或上传。 */
  retrySync: () => rawApi<{ pending_sync: number }>('/api/practice/settings/retry-sync', { method: 'POST' }),
  /** saveSettings 接收待保存内容和本机设置基线，返回服务端实际授权和待登记数。冲突时保留表单，要求重新核对。 */
  saveSettings: (body: { settings?: PracticeSettings; local?: PracticeLocal; local_base?: PracticeLocal }) =>
    api.put<{ pending_sync: number; legacy_peer: boolean; local: PracticeLocal }>('/practice/settings', body),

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
  /** 无参数，异步返回可复核的错题投影，查询失败由页面显示。 */
  // 分组仅在切换视图时构建，失败后仍可单独使用算法错题本。
  mistakeGroups: () => api.get<GroupReport>('/practice/mistakes?groups=1'),
  // 关联复用掌握度证据。重试携带同一操作号，避免响应丢失导致重复关联。
  linkMistake: (id: string, row: MistakeEntry, concept: string, scene: string) =>
    api.post('/practice/mastery', { id, root: id, ref: row.id, kind: row.kind, concept, scene }),
  mistakes: () => api.get<MistakeReport>('/practice/mistakes'),
  /** assignCause 接收作答号、幂等操作号、按主次排列的分类和已见版本，返回保存回执。并发变化时拒绝旧版本。 */
  assignCause: (id: string, operation: string, kinds: string[], heads: string[]) =>
    api.put<{ saved: boolean }>(`/practice/attempts/${encodeURIComponent(id)}/cause`, { operation, kind: kinds[0] ?? '', more: kinds.slice(1), heads }),
  /** 接收题目标识和复测模式，加载对应草稿，失败时不得用空代码覆盖原稿。 */
  getProblem: (slug: string, retest = false) =>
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
    }>(`/practice/problems/${encodeURIComponent(slug)}${retest ? "?retest=1" : ""}`),
  /** 以题目、代码、原版本和工作区标识提交，返回保存回执或并发版本，网络错误由调用方处理。 */
  saveDraft: (slug: string, code: string, version: string, scope: string) =>
    api.put<{ version: string; conflict?: boolean; code?: string }>(`/practice/problems/${encodeURIComponent(slug)}/draft`, { code, version, scope }),
  saveFlags: (slug: string, flags: Partial<PracticeProblemFlags>) =>
    api.put<PracticeProblemFlags>(`/practice/problems/${encodeURIComponent(slug)}/flags`, flags),
  /** runProblem 接收题号、代码、自定义用例和取消信号，返回验证结果。参考答案与用户代码分开运行，预留两轮清理时间，取消时向服务端传递中止。 */
  runProblem: (slug: string, code: string, custom_cases: TestCase[] = [], signal?: AbortSignal) =>
    rawApi<RunResult>(`/api/practice/problems/${encodeURIComponent(slug)}/run`, { method: 'POST', signal, timeoutMs: 195000, body: JSON.stringify({ code, custom_cases }) }),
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

  /** changeBreak 接收休假或返学请求，返回服务端确认。父版本失效、参数错误和网络故障交由页面处理。 */
  changeBreak: (body: BreakRequest) => api.post<BreakRequest>('/practice/review/break', body),
  /** reviewQueue 无参数，返回当前可派发题卡和暂缓数量，读取失败时拒绝请求。 */
  reviewQueue: () =>
    api.get<{
      problems: { slug: string; frontend_id: string; title: string; title_cn: string; difficulty: string; overdue_days: number; schedule: ScheduleState }[];
      cards: CardUnit[];
      relearn?: RelearnUnit[];
      doubts?: OpenDoubt[];
      server_time: number;
      access?: ReviewAccess | null;
      progress: BreakProgress;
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
  /** 接收原卡、草案、保存方式和确认值，返回已写入的卡片或只读对照。版本冲突与无效语法以请求错误返回。 */
  editCloze: (base: PracticeCard, draft: Partial<PracticeCard>, action: 'check' | 'preserve' | 'split', confirm?: string) =>
    api.put<{ card?: PracticeCard; preview?: ClozePreview }>(`/practice/cards/${encodeURIComponent(base.id)}?cloze=${action}`, { base, draft, confirm }),
  deleteCard: (id: string) => api.del(`/practice/cards/${encodeURIComponent(id)}`),
  /** 接收单元、评分与操作号，返回已保存记录。原请求失败时必须保留操作号以便重发。 */
  reviewCard: (id: string, cloze: number, grade: 'again' | 'hard' | 'good' | 'easy', operation: string, base?: RatingBaseline) =>
    rawApi<{ review: { id: string }; voided?: boolean; schedule?: ScheduleState }>(`/api/practice/cards/${encodeURIComponent(id)}/review`,
      { method: 'POST', timeoutMs: 12000, body: JSON.stringify({ cloze, grade, operation, relearn: grade === 'again', ...base }) }),
  /** 接收疑问 body 和工作区 scope，返回原操作号回执。网络、授权和版本错误交给加密队列处理。 */
  reviewDoubt: (body: ReviewDoubt, scope: string) =>
    rawApi<{ id: string }>('/api/practice/review/doubts', { method: 'POST', timeoutMs: 12000,
      headers: { 'X-Practice-Scope': scope }, body: JSON.stringify(body) }),
  /** 接收重练步骤 body 与工作区 scope，返回操作号回执。超时重用原号，避免重复计数。 */
  relearn: (body: RelearnStep & { id: string; card_id: string; cloze: number; version: string }, scope: string) =>
    rawApi<{ id: string }>('/api/practice/review/relearn', { method: 'POST', timeoutMs: 12000,
      headers: scope ? { 'X-Practice-Scope': scope } : {}, body: JSON.stringify(body) }),
  /** 撤销按原评分号幂等，带身份的补交还需服务端核对当前工作区。 */
  undoCardReview: (reviewId: string, scope?: string) => rawApi<{ ok: boolean }>(`/api/practice/card-reviews/${encodeURIComponent(reviewId)}`,
    { method: 'DELETE', timeoutMs: 12000, headers: scope ? { 'X-Practice-Scope': scope } : {} }),
  batchCards: (ids: string[], op: { action: 'move'; deck_id: string } | { action: 'status'; status: PracticeCard['status'] } | { action: 'delete' }) =>
    api.post<{ done: number }>('/practice/cards/batch', { ids, ...op }),
  generateCards: (body: { title: string; text: string; deck_id?: string; source_kind?: string; source_id?: string; source_url?: string; max_cards?: number }) =>
    api.post<{ candidates: ParsedCard[] }>('/practice/cards/generate', body),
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
