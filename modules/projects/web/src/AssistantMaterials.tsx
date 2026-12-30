/** 助手选材按需检索，只在当前会话持有标题、版本和翻页位置。正文由服务端在用户选择后重新授权读取。 */
import { useEffect, useState } from 'react'
import { api } from './runtime'

export type Material = { id: string; title: string; at: string; revision?: string }
type Results = { items: Material[]; next?: string; limited?: boolean; revision?: string }
type Search = { query: string; cursors: string[] }

/** 接收 root（项目助手路径）、kind（来源种类）、task（可选任务标识）、pages（已选资料）和 change（替换选择的回调），返回选择器。
 * 检索失败可按当前条件重试。收起、切换关键词或卸载立即取消旧请求，避免过期标题重现。
 */
export function AssistantMaterials({ root, kind = 'note', task, pages, change }: {
  root: string; kind?: 'note' | 'commit'; task?: string; pages: Material[]; change: (pages: Material[]) => void
}) {
  const commits = kind === 'commit'
  const [keyword, setKeyword] = useState('')
  const [search, setSearch] = useState<Search>()
  const [results, setResults] = useState<Results | null>()

  /** 接收可选 next（新搜索条件），清除本页后重新查询，无返回值。旧页标题不会进入翻页栈。 */
  function load(next?: Search) {
    setResults(undefined)
    setSearch(next)
  }
  /** 无参按当前来源和任务加载一页，返回取消函数或空值。旧响应和网络错误均不复用上一页内容。 */
  useEffect(() => {
    if (!search) return
    const controller = new AbortController()
    const cursor = search.cursors[search.cursors.length - 1]
    void api<Results>(root + (commits ? '/commits' : '/materials'), {
      method: 'POST', body: JSON.stringify({ query: search.query, cursor, task_id: commits ? task : undefined }),
      signal: controller.signal, timeoutMs: commits ? 7000 : 5000,
    }).then(page => { if (!controller.signal.aborted) setResults(page) })
      .catch(() => { if (!controller.signal.aborted) setResults(null) })
    return () => controller.abort()
  }, [root, search, commits, task])

  // 新检索可能跨过切换分支或撤销关联。要求重新选取，避免用户在同一次预览中混用不同快照。
  const stale = commits && results && pages.some(item => item.revision !== results.revision)

  /** 接收 item（当前可见的资料版本），返回空。跨页按稳定标识去重，选择满额时只能先取消。 */
  function toggle(item: Material) {
    if (pages.some(page => page.id === item.id)) change(pages.filter(page => page.id !== item.id))
    else if (pages.length < 3) change([...pages, item])
  }

  return <div className="space-y-2 rounded-md border border-hairline-soft p-2">
    <div className="flex flex-wrap items-center gap-2">
      <span className="text-xs">{commits ? '本机提交摘要' : '主目录与共享资料'} · 已选 {pages.length}/3</span>
      <button type="button" className="ui-btn ui-btn-sm" onClick={() => load(search ? undefined : { query: keyword.trim(), cursors: [''] })}>
        {search ? '收起候选' : commits ? '选择提交' : '选择资料'}
      </button>
    </div>
    {pages.map(item => <button type="button" key={item.id} className="block max-w-full truncate text-left underline" onClick={() => toggle(item)}>
      移除 · {commits && item.id.slice(0, 10) + ' · '}{item.title || '无标题'}
    </button>)}
    {search && <>
      {commits && <p className="text-xs text-muted">
        只列出当前 HEAD 可达的最近 500 条提交。{task && '仅限任务已关联或已采纳的提交。'}默认只附带标题和时间。源码或差异需单独选择。
      </p>}
      {stale && <button type="button" className="ui-btn ui-btn-sm" onClick={() => change([])}>范围已变化，清空旧选择</button>}
      <div className="flex gap-2">
        <input type="search" className="ui-input min-w-0 flex-1" aria-label={commits ? '检索本机提交摘要' : '检索项目资料'} autoComplete="off"
          value={keyword} placeholder={commits ? '检索标题或前 10 位提交标识' : '留空查看最近更新'} onChange={event => setKeyword(event.target.value)}
          onKeyDown={event => {
            if (event.key === 'Enter' && !event.nativeEvent.isComposing) {
              event.preventDefault()
              load({ query: keyword.trim(), cursors: [''] })
            }
          }} />
        <button type="button" className="ui-btn" onClick={() => load({ query: keyword.trim(), cursors: [''] })}>检索</button>
      </div>
      {results === undefined ? <p role="status">正在核对资料…</p> : results === null ?
        <button type="button" className="ui-btn" onClick={() => load({ query: search.query, cursors: [''] })}>
          {commits ? '仓库或选择范围已变化，请核对本机绑定后重新检索' : '资料暂不可用，重试'}
        </button> : <>
          {results.limited && <p className="text-xs text-muted">更早的提交未纳入检索。</p>}
          <div className="max-h-44 overflow-auto">
            {results.items.length === 0 && <p>没有可选的资料</p>}
            {results.items.map(item => {
              const selected = pages.some(page => page.id === item.id)
              return <label key={item.id} className="flex items-center gap-2 py-1.5">
                <input type="checkbox" checked={selected} disabled={!selected && (!!stale || pages.length >= 3)} onChange={() => toggle(item)} />
                {commits && <code className="text-xs">{item.id.slice(0, 10)}</code>}
                <span className="min-w-0 flex-1 truncate" title={item.title}>{item.title || '无标题'}</span>
                <time dateTime={item.at} className="text-xs text-muted">{new Date(item.at).toLocaleDateString()}</time>
              </label>
            })}
          </div>
          <div className="flex gap-2">
            {search.cursors.length > 1 && <button type="button" className="ui-btn ui-btn-sm"
              onClick={() => load({ ...search, cursors: search.cursors.slice(0, -1) })}>上一页</button>}
            {results.next && <button type="button" className="ui-btn ui-btn-sm"
              onClick={() => load({ ...search, cursors: [...search.cursors, results.next!] })}>下一页</button>}
          </div>
        </>}
    </>}
  </div>
}

