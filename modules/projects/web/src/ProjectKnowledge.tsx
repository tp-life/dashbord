/** 独立资料引用与模板入口。项目只保存标识，搜索结果、授权标题和操作标识仅保存在当前面板。 */
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { api, openLink, useFeatures, useLiveEvent, useShell } from './runtime'
import { notesLink, type NoteHit } from './notesLink'
import { DecisionTaskPicker, type DecisionPick } from './DecisionTaskPicker'
import { operationId } from './taskRequests'
import type { ProjectNoteNode } from './api'
import { matchesKnowledgePage, type KnowledgePage } from './knowledgePage'

const templates = {
  overview: '项目说明', design: '需求设计', meeting: '会议记录', api: '接口说明',
  runbook: '操作手册', incident: '故障复盘', adr: '架构决策草稿',
}

/** 接收 project（项目标识）、path（字符串，项目接口）、root（已授权主笔记）、treeScope（主树版本摘要）和 isCurrent（窗口周期校验函数）。返回模板表单，失败保留操作标识供用户核对后重试。 */
function TemplateForm({ project, path, root, treeScope, isCurrent }: { project: string; path: string; treeScope?: string; root?: ProjectNoteNode | null; isCurrent: () => boolean }) {
  const [tasks, setTasks] = useState<DecisionPick[]>([])
  const [kind, setKind] = useState('overview')
  const [title, setTitle] = useState('')
  const [busy, setBusy] = useState(false)
  const operation = useRef('')
  const activeRoot = useRef<string | undefined>(undefined)
  const previousScope = useRef('')
  // 请求提交后可能已切换项目、账号或收回目录授权。成功写入仍归原目录，不能用迟到回执打开旧页面。
  useLayoutEffect(() => {
    // 暂时隐藏时保留原意图。重新核权后若目录或访问身份已经变化，不能复用旧任务标题和创建请求号。
    if (root && treeScope) {
      if (previousScope.current && previousScope.current !== treeScope) {
        operation.current = ''
        setTitle('')
        setTasks([])
      }
      previousScope.current = treeScope
    }
    activeRoot.current = root ? treeScope : undefined
    return () => { activeRoot.current = undefined }
  }, [root, treeScope])
  const { notify } = useShell()

  /** 无参数，返回在线创建的完成状态。标题或模板发生变化代表新意图，响应丢失时相同意图复用原键。 */
  async function create() {
    if (busy || !root || !treeScope || !title.trim() || !isCurrent()) return
    setBusy(true)
    try {
      operation.current ||= operationId()
      const receipt = await api<{ id: string; parent_id: string; scope: string; operation: string }>(path + '/create', {
        method: 'POST', body: JSON.stringify({
          scope: treeScope, parent_id: root.id, parent_version: root.updated_at, kind, title: title.trim(), operation: operation.current,
          tasks: tasks.map(({ id, at }) => ({ id, at })),
        }),
      })
      // 不完整回执不能证明创建落在原目录。保留操作标识供人工核对，禁止凭父页标识打开错误页面。
      if (receipt.scope !== treeScope || receipt.operation !== operation.current || typeof receipt.id !== 'string' || !receipt.id.trim() || receipt.id === root.id || receipt.parent_id !== root.id) {
        throw new Error('创建回执与原目录不一致')
      }
      operation.current = ''
      setTitle('')
      setTasks([])
      if (activeRoot.current === treeScope && isCurrent()) openLink({ module: 'notes', tab: receipt.id })
    } catch {
      notify(tasks.length ? '创建未确认，请先检查主笔记目录，再重新选择已变化的任务' : '创建未确认，请先检查主笔记目录，避免重复新建', true)
    } finally {
      setBusy(false)
    }
  }

  // 主目录重新核权期间仅收起表单。保留人工标题和幂等键，避免切换标签页后再次创建同一意图。
  if (!root || !treeScope) return null
  return <div className="flex flex-wrap items-center gap-2">
    <select className="ui-input w-auto" aria-label="资料模板" value={kind} disabled={busy}
      onChange={event => { operation.current = ''; setTasks([]); setKind(event.target.value) }}>
      {Object.entries(templates).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
    </select>
    <input className="ui-input min-w-32 flex-1" aria-label="资料标题" placeholder="资料标题" value={title}
      disabled={busy} onChange={event => { operation.current = ''; setTitle(event.target.value) }} />
    <button type="button" className="ui-btn ui-btn-sm" disabled={busy || !title.trim()} onClick={() => void create()}>从模板新建</button>
    {kind === 'adr' && <DecisionTaskPicker project={project} selected={tasks} busy={busy}
      onChange={rows => { operation.current = ''; setTasks(rows) }} />}
  </div>
}

/** 接收 project（项目标识）与 root（当前授权主树，可空）、binding（主笔记标识）、treeScope（主树版本摘要）、visibility（可见周期）和 isCurrent（窗口周期校验函数），返回资料列表。读取失败不清除持久关联，停用时仅允许解除。 */
export function ProjectKnowledge({ project, root, binding, treeScope, visibility, isCurrent }: { project: string; treeScope?: string; root?: ProjectNoteNode | null; binding?: string; visibility: number; isCurrent: () => boolean }) {
  const enabled = useFeatures().enabled('notes')
  const path = '/api/projects-hub/' + encodeURIComponent(project) + '/knowledge'
  const [page, setPage] = useState<KnowledgePage>()
  const [history, setHistory] = useState([''])
  const [picker, setPicker] = useState<string | null>(null)
  const [query, setQuery] = useState('')
  const [hits, setHits] = useState<NoteHit[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const request = useRef<AbortController | null>(null)
  const generation = useRef(0)
  const searchVersion = useRef(0)
  const { notify } = useShell()

  /** 无参数，返回空。立即撤销旧请求展示资格，防止权限变化后迟到的标题重新出现。 */
  const closePicker = useCallback(() => {
    searchVersion.current++
    setPicker(null)
    setQuery('')
    setHits([])
  }, [])

  /** 无参数，返回空。仅接受最新游标对应的只读响应，失联时提供手动重试。 */
  const reload = useCallback(() => {
    request.current?.abort()
    const current = ++generation.current
    closePicker()
    setPage(undefined)
    setError('')
    if (!visibility) return
    const controller = new AbortController()
    request.current = controller
    const after = history[history.length - 1] || ''
    void api<KnowledgePage>(path + '?after=' + encodeURIComponent(after), {
      signal: controller.signal, cache: 'no-store',
    })
      .then(result => {
        if (current !== generation.current) return
        if (!matchesKnowledgePage(result, project, after)) throw new Error('资料回执不完整')
        setPage(result)
      })
      .catch(() => { if (current === generation.current) setError('资料列表暂不可用') })
  }, [path, project, history, closePicker, visibility])

  // 在浏览器绘制前撤下旧页，避免休眠中错过撤权通知时短暂显示上次的资料标题。
  useLayoutEffect(() => {
    reload()
    return () => { request.current?.abort(); generation.current++; searchVersion.current++ }
  }, [reload, enabled])
  useLiveEvent(event => {
    if (['notes.changed', 'projects.changed', 'reset', 'features.changed'].includes(event.type)) reload()
  })

  /** 搜索按输入防抖。关闭面板或更换目标时让未完成的能力调用失效，避免用上一次授权的候选重选。 */
  useEffect(() => {
    if (!visibility || !enabled || picker === null) return
    const current = ++searchVersion.current
    const timer = window.setTimeout(() => {
      void notesLink.search(query.trim()).then(result => {
        if (current === searchVersion.current) setHits(result.filter(hit => hit.id !== binding && hit.id !== picker && !hit.locked && !page?.items.some(item => item.id === hit.id)))
      }).catch(() => { if (current === searchVersion.current) setError('无法搜索可关联的笔记') })
    }, 220)
    return () => { window.clearTimeout(timer); searchVersion.current++ }
  }, [query, picker, enabled, binding, page, visibility])

  /** 接收 add、remove（新旧标识字符串，空值表示省略）。返回写入完成状态，冲突后刷新版本，绝不自动重放。 */
  async function change(add: string, remove: string) {
    if (!page || busy || !isCurrent()) return
    setBusy(true)
    try {
      const receipt = await api<{ saved: boolean; project_id: string; scope: string }>(path, {
        method: 'POST', body: JSON.stringify({ add, remove, expected: page.updated_at, scope: page.scope }),
      })
      if (receipt.saved !== true || receipt.project_id !== project || receipt.scope !== page.scope) throw new Error('关联回执不符')
    } catch {
      notify('关联变更未确认，请核对刷新后的列表', true)
    } finally {
      setBusy(false)
      setHistory([''])
    }
  }

  return <section className="mt-3 space-y-2 border-t border-hairline-soft pt-3 text-xs">
    {enabled && binding && <TemplateForm key={binding} treeScope={treeScope} project={project} path={path} isCurrent={isCurrent}
      root={visibility && root?.id === binding ? root : null} />}
    <div className="flex items-center justify-between gap-2">
      <span className="text-muted">共享资料 · 解除后保留原文</span>
      {enabled && <button type="button" className="ui-btn ui-btn-sm" disabled={!page || busy}
        onClick={() => { closePicker(); setPicker('') }}>关联资料</button>}
    </div>
    {enabled && page?.headers_unavailable && <div role="status" className="flex flex-wrap items-center gap-2 text-tone-warn">
      标题暂不可用，关联已保留
      <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={reload}>重新核对</button>
    </div>}
    {error && <button type="button" onClick={reload}>{error} · 重试</button>}
    {enabled && picker !== null && <div className="space-y-1">
      <div className="flex gap-2">
        <input className="ui-input flex-1" aria-label="搜索资料" placeholder={picker ? '搜索替代资料' : '搜索笔记'}
          value={query} onChange={event => { searchVersion.current++; setHits([]); setQuery(event.target.value) }} />
        <button type="button" onClick={closePicker}>取消</button>
      </div>
      <div className="max-h-52 overflow-auto">
        {hits.map(hit => <button type="button" className="block w-full truncate p-2 text-left hover:bg-surface"
          key={hit.id} disabled={busy} onClick={() => void change(hit.id, picker)}>{hit.icon} {hit.title || '无标题'}</button>)}
      </div>
    </div>}
    {page?.items.map(item => <div className="flex items-center gap-3" key={item.id}>
      <button type="button" disabled={!enabled || !item.header} className="min-w-0 flex-1 truncate text-left disabled:text-muted"
        onClick={() => openLink({ module: 'notes', tab: item.id })}>
        {enabled && item.header ? item.header.title || '无标题' : '暂不可用 · ' + item.id.slice(0, 8)}
      </button>
      {enabled && <button type="button" disabled={busy} onClick={() => { closePicker(); setPicker(item.id) }}>重选</button>}
      <button type="button" disabled={busy} onClick={() => void change('', item.id)}>解除</button>
    </div>)}
    <div className="flex justify-end gap-3">
      {history.length > 1 && <button type="button" disabled={busy} onClick={() => setHistory(history.slice(0, -1))}>上一页</button>}
      {page?.next && <button type="button" disabled={busy} onClick={() => setHistory([...history, page.next])}>下一页</button>}
    </div>
  </section>
}
