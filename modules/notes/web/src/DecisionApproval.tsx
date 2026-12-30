/** 笔记侧架构决策人工采纳。确认不写入草稿队列，离线重连或模型生成内容都不会触发写入。 */
import { useLayoutEffect, useRef, useState } from 'react'
import { api, openLink, useFeatures, useLiveEvent, useShell } from './runtime'
import { openNote, type Note } from './api'

/** 只在本次核对中展示的任务摘要，跳转按稳定标识交给宿主。 */
type TaskSnapshot = { id: string; number: number; title: string; at: string }
type TaskReview = { project: string; tasks: TaskSnapshot[] }

/** 接收 note（已保存的草稿或决策页面）及 pages（有权浏览的笔记目录），返回采纳入口，权限和版本冲突保留原页。 */
export function DecisionApproval({ note, pages }: { note: Note; pages: Note[] }) {
  const { confirm, notify } = useShell()
  const [previous, setPrevious] = useState('')
  const [busy, setBusy] = useState(false)
  // 当前笔记版本卸载后禁止跳转。采纳本身也会触发笔记刷新，不能把该通知误判成用户已离开页面。
  const mounted = useRef(false)
  useLayoutEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])
  const pending = useRef(false)
  const current = useRef('')
  const draft = note.content.startsWith('# 架构决策草稿')
  const linked = note.content.includes('项目任务@')
  const enabled = useFeatures().enabled('projects')
  const [review, setReview] = useState<TaskReview | null>()
  const [generation, setGeneration] = useState(0)
  const ready = !linked || (enabled && !!review?.tasks?.length)

  /** 无参数和返回值。立即撤销旧确认并刷新当前页，已失效的引用仍能在原文查看或手工移除。 */
  function reload() {
    current.current = ''
    setReview(undefined)
    setGeneration(value => value + 1)
  }

  useLiveEvent(event => {
    if (linked && ['reset', 'projects.changed', 'notes.changed'].includes(event.type)) reload()
  })

  // 页面与项目分别拥有授权。切换版本、关闭功能或收到变更通知时先清理旧标题，再读取当前的可见任务。
  useLayoutEffect(() => {
    setReview(undefined)
    if (!linked || !enabled) return
    const controller = new AbortController()
    void api<TaskReview>('/api/notes/' + encodeURIComponent(note.id) + '/adr/tasks', {
      method: 'POST', signal: controller.signal, cache: 'no-store',
      body: JSON.stringify({ updated_at: note.updated_at }),
    }).then(result => {
      if (!controller.signal.aborted) setReview(result.project && result.tasks?.length ? result : null)
    }).catch(() => { if (!controller.signal.aborted) setReview(null) })
    return () => controller.abort()
  }, [enabled, linked, note.id, note.updated_at, generation])

  // 目录只用于提示。标题前缀无法证明已经采纳，服务端还会验证记录身份、完整正文与继承权限。
  const eligible = pages.filter(page => page.id !== note.id && page.parent_id === note.parent_id &&
    !page.deleted_at && !page.locked && page.title.startsWith('ADR · '))
  const old = eligible.find(page => page.id === previous)
  useLayoutEffect(() => {
    current.current = ready ? JSON.stringify([note.id, note.updated_at, previous, old?.updated_at, generation, review]) : ''
    return () => { current.current = '' }
  }, [note.id, note.updated_at, previous, old?.updated_at, ready, generation, review])

  /** 无参数，返回空。二次确认只提交点击时的完整版本，切换页面或修改选择后不得继续旧确认。 */
  function requestApproval() {
    const version = current.current
    if (!version || !draft) return
    confirm({
      title: '采纳「' + note.title + '」？',
      description: (old ? '新记录将注明替代「' + old.title + '」。' : '') + '请确认已经核对全部章节与关联任务。将保存独立的决策页面和采纳原文，保留原草稿和此前结论。',
      confirmLabel: '确认采纳',
      danger: false,
      /** 人工点击后执行一次请求，无参数，返回完成状态。失败只提示核对，不加入离线队列。 */
      onConfirm: async () => {
        if (pending.current || current.current !== version) return
        pending.current = true
        setBusy(true)
        try {
          const result = await api<{ id: string }>('/api/notes/' + encodeURIComponent(note.id) + '/adr/adopt', {
            method: 'POST',
            body: JSON.stringify({ confirm: true, title: note.title, content: note.content, updated_at: note.updated_at,
              tasks: review?.tasks, previous: old?.id, previous_version: old?.updated_at }),
          })
          if (mounted.current) openNote(result.id)
        } catch {
          if (linked) reload()
          notify('采纳未确认，请核对章节完整性、目录权限、关联任务及已有决策', true)
        } finally {
          pending.current = false
          setBusy(false)
        }
      },
    })
  }

  return <section className="mt-6 space-y-2 border-t border-hairline-soft pt-4 text-xs">
    {linked && <div className="space-y-1">
      <p className="font-medium">当前关联任务</p>
      {!enabled ? <p>项目功能已停用，保留原文中的任务标识。</p> : review === undefined ? <p>正在核对任务…</p> :
        review === null ? <div className="flex flex-wrap items-center gap-2">
          <span>无法核对，请检查目录、权限及任务是否已回收。{draft && '可在原文移除失效引用后重新保存。'}</span>
          <button type="button" className="ui-btn ui-btn-sm" onClick={reload}>重新核对</button>
        </div> : review.tasks.map(task => <button key={task.id} type="button"
          className="block w-full truncate text-left hover:underline" disabled={busy}
          onClick={() => openLink({ module: 'projects', tab: review.project, ref: 'task:' + task.id })}>
          #{task.number} · {task.title} · {task.id.slice(0, 8)}
        </button>)}
    </div>}
    {draft && <>
    <p>请填写全部章节。仅带“项目任务@”标记的引用会自动核对，手写编号或链接请自行确认。没有任务请填写“无”。</p>
    <div className="flex flex-wrap gap-2">
      <select className="ui-input min-w-0 flex-1" aria-label="替代的决策" disabled={busy}
        value={previous} onChange={event => setPrevious(event.target.value)}>
        <option value="">独立决策，不替代旧记录</option>
        {eligible.map(page => <option key={page.id} value={page.id}>{page.title} · {page.id.slice(0, 8)}</option>)}
      </select>
      <button type="button" className="ui-btn" disabled={busy || !ready || (!!previous && !old)} onClick={requestApproval}>采纳决策…</button>
    </div>
    </>}
  </section>
}
