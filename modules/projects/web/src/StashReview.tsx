/** 本机储藏复核仅保留于当前弹窗，不将对象、批准或文件列表写入项目草稿。 */
import { useRef, useState } from 'react'
import { Dialog, Notice } from './runtime'
import { gitOpsApi, type StashEntry, type StashPreview, type StashSelection } from './api'

type Props = {
  project: string
  entry: StashEntry
  action: StashSelection['action']
  close: () => void
  submit: (command: StashSelection & { token: string }) => Promise<void>
}

const labels = { apply: '应用储藏', pop: '弹出储藏', branch: '恢复到新分支', drop: '删除储藏' }
const effects = {
  apply: '将改动应用到当前工作树，保留原储藏。',
  pop: '应用成功并核对工作树后删除原储藏。若遇冲突，请先处理已写入的文件。',
  branch: '从储藏的原始提交创建并切换到新分支，再恢复改动。原储藏保留，失败时可能已切换分支。',
  drop: '从储藏列表移除这份改动，不改动工作树。删除后可能无法找回。',
}

/** 接收项目键、储藏对象、动作和关闭及提交回调，返回两步复核对话框。
 * 预览只批准本次选择，返回编辑时丢弃旧摘要。失败时由父页面重新读取仓库，禁止直接重复写入。
 */
export function StashReview({ project, entry, action, close, submit }: Props) {
  const [branch, setBranch] = useState('')
  const [index, setIndex] = useState(action === 'branch')
  const [view, setView] = useState<StashPreview>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const sending = useRef(false)
  const command: StashSelection = {
    ref: entry.ref, oid: entry.oid, action, branch: branch.trim(), restore_index: index,
  }

  /** 无参数，返回一次预览或确认的异步结果。序号重排等错误显示在弹窗内，禁止连击发出多个请求。 */
  async function proceed() {
    if (sending.current) return
    sending.current = true
    setBusy(true)
    setError('')
    try {
      if (view) await submit({ ...command, token: view.token })
      else setView(await gitOpsApi.stashPreview(project, command))
    } catch (reason) {
      setView(undefined)
      setError(reason instanceof Error ? reason.message : '预览失败，请刷新储藏列表')
    } finally {
      sending.current = false
      setBusy(false)
    }
  }

  return <Dialog title={labels[action]} description={entry.message} onClose={() => { if (!sending.current) close() }}
    footer={<>
      <button type="button" className="ui-btn" disabled={busy} onClick={close}>取消</button>
      {view && <button type="button" className="ui-btn" disabled={busy} onClick={() => setView(undefined)}>返回修改</button>}
      <button type="button" className={'ui-btn ' + (view && action === 'drop' ? 'text-tone-error' : 'ui-btn-primary')}
        disabled={busy || (action === 'branch' && !branch.trim())} onClick={() => void proceed()}>
        {busy ? '处理中…' : view ? '确认' + labels[action] : '预览影响'}
      </button>
    </>}>
    <div className="space-y-3 break-all text-sm">
      <p>{entry.ref} · {new Date(entry.at).toLocaleString()}</p>
      <p>储藏对象 <code className="select-all text-xs">{entry.oid}</code></p>
      <p>原始提交 <code className="select-all text-xs">{entry.base}</code></p>
      <p>{effects[action]}</p>
      {action === 'branch' && <label className="block">新分支名称
        <input className="ui-input mt-1 w-full" disabled={busy || !!view} value={branch} onChange={e => setBranch(e.target.value)} />
      </label>}
      {action !== 'drop' && <label className="flex items-center gap-2">
        <input type="checkbox" checked={index} disabled={busy || !!view} onChange={e => setIndex(e.target.checked)} />
        同时恢复原来的暂存状态（--index）
      </label>}
      {error && <Notice tone="error">{error}</Notice>}
      {view && <>
        <p>当前工作树 · {view.branch || '游离 HEAD'} · <code>{view.head.slice(0, 12)}</code></p>
        <pre className="max-h-64 overflow-auto rounded bg-surface-sunken p-3 text-xs">{view.summary || '没有文件统计'}</pre>
      </>}
    </div>
  </Dialog>
}
