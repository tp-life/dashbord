import { api } from '../api'

/** Scoped API tokens (接入令牌): machine-local, never synced; the secret is returned once on create. */
export interface APIToken {
  id: string
  name: string
  hint: string
  scopes: string[]
  created_at: string
  last_used_at?: string
}

export const tokenApi = {
  list: () => api<{ tokens: APIToken[] }>('/api/api-tokens').then((r) => r.tokens),
  create: (name: string, scopes: string[]) => api<{ token: APIToken; secret: string }>('/api/api-tokens', { method: 'POST', body: JSON.stringify({ name, scopes }) }),
  remove: (id: string) => api('/api/api-tokens/' + id, { method: 'DELETE' }),
}

/** Scopes the browser extension may hold, with what they open and the module they belong to.
 * `later` scopes are labelled on existing tokens but not offered yet (their features ship later). */
export const EXTENSION_SCOPES: { scope: string; label: string; hint: string; feature: string; later?: boolean }[] = [
  { scope: 'collect:write', label: '写入收藏', hint: '收藏网页、摘抄与划线、抓图、查询本页是否已收藏', feature: 'collect' },
  { scope: 'rss:subscribe', label: '订阅 RSS', hint: '把网页提供的订阅源加入阅读；把视频（带页面字幕）送入视频学习', feature: 'rss' },
  { scope: 'notes:append', label: '追加笔记', hint: '闪记追加到今日笔记、同页划线汇总成读书笔记（不能读取已有笔记）', feature: 'notes' },
  { scope: 'ai:companion', label: 'AI 伴读', hint: '侧边栏针对当前网页提问（使用面板里配置的模型）', feature: 'ai' },
  { scope: 'practice:write', label: '生成学习卡片', hint: '从网页内容生成候选卡片并加入牌组', feature: 'practice' },
  { scope: 'assets:write', label: '转存素材中心', hint: '把收藏的图片转存到素材中心', feature: 'assets' },
  { scope: 'books:write', label: '发送到书架', hint: '把浏览器里打开的 PDF / EPUB 发送到阅读 · 书架（不能读取书架和标注）', feature: 'rss' },
]

export function extensionScopeLabel(scope: string): string | undefined {
  return EXTENSION_SCOPES.find((s) => s.scope === scope)?.label
}
