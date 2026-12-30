/** 列编辑始终从打开时的快照开始。服务端预览包含当前筛选之外的任务，确认前不改变实际布局。 */
import { useState } from 'react'
import { planApi } from './api'
import { columnStatus, semanticNames, type BoardColumn, type ColumnReceipt, type Semantic } from './boardColumns'
import { Dialog, Notice } from './runtime'
import { operationId } from './taskRequests'

/** 接收 project（项目标识）、layout（当前列）和 reload（刷新回调），返回入口与独立编辑窗口，无额外请求。 */
export function BoardSettings({ project, layout, reload }: { project: string; layout: BoardColumn[]; reload: () => Promise<void> }) {
  const [original, setOriginal] = useState<BoardColumn[]>()
  return <>
    <button type="button" className="ui-btn h-9" onClick={() => setOriginal(layout)}>管理列</button>
    {original && <ColumnEditor project={project} original={original} close={() => setOriginal(undefined)} reload={reload} />}
  </>
}

/** 接收 project、original（打开时配置）、close 和 reload（关闭与刷新回调），返回列编辑与迁移确认界面。
 * 预览或确认失败保留编辑内容并撤销旧令牌，避免重复提交已失效的迁移计划。 */
function ColumnEditor({ project, original, close, reload }: {
  project: string; original: BoardColumn[]; close: () => void; reload: () => Promise<void>
}) {
  const [columns, setColumns] = useState(original)
  const [targets, setTargets] = useState<Record<string, string>>({})
  const [preview, setPreview] = useState<ColumnReceipt>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const removed = original.filter(c => !columns.some(row => row.id === c.id))

  /** 接收 index（当前下标）和 offset（方向），在边界内变更顺序，无返回值或异常。 */
  function move(index: number, offset: number) {
    const next = columns.slice()
    if (index + offset < 0 || index + offset >= next.length) return
    const [item] = next.splice(index, 1)
    next.splice(index + offset, 0, item)
    setColumns(next)
  }
  /** 无参数或返回值。新列在本次编辑中复用稳定标识，无法生成标识时保留所有已有设置。 */
  function add() {
    try { setColumns([...columns, { id: operationId(), name: '', semantic: 'ready' }]) }
    catch { setError('当前环境无法生成列标识') }
  }
  /** 无参数，返回请求完成的 Promise。只有服务端确认实际保存才能关闭，预览后修改目标必须重新获取令牌。 */
  async function submit() {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      const mapping = Object.fromEntries(removed.map(c => [c.id, targets[c.id] ?? '']))
      const result = await planApi.columns(project, {
        expected: original, columns: columns.map(c => ({ ...c, name: c.name.trim() })), mapping, confirm: preview?.token,
      })
      if (result.saved) {
        close()
        await reload()
      } else if (result.token) setPreview(result)
      else throw new Error('看板未返回有效预览')
    } catch (e) {
      setError(e instanceof Error ? e.message : '保存看板失败')
      setPreview(undefined)
    } finally { setBusy(false) }
  }

  return <Dialog title="管理看板列" description="列名和顺序不影响统计。至少保留一个工作列和一个完成列。" onClose={() => { if (!busy) close() }}>
    <div className="space-y-3 text-[13px]">
      <fieldset disabled={busy || !!preview} className="min-w-0 space-y-2">
        {columns.map((c, i) => {
          /** 接收 patch（名称或新列语义），保留标识及其他列，无返回值或异常。 */
          function patch(values: Partial<Pick<BoardColumn, 'name' | 'semantic'>>) {
            setColumns(columns.map(row => row.id === c.id ? { ...row, ...values } : row))
          }
          return <div key={c.id} className="flex flex-wrap items-center gap-1">
            <input className="ui-input min-w-24 flex-1" aria-label={'第 ' + (i + 1) + ' 列名称'} placeholder="列名" maxLength={40}
              value={c.name} onChange={e => patch({ name: e.target.value })} />
            <select aria-label="列语义" className="ui-select w-auto" value={c.semantic} disabled={original.some(row => row.id === c.id)}
              onChange={e => patch({ semantic: e.target.value as Semantic })}>
              {Object.entries(semanticNames).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
            </select>
            <button className="ui-btn ui-btn-sm" aria-label="左移" disabled={!i} onClick={() => move(i, -1)}>←</button>
            <button className="ui-btn ui-btn-sm" aria-label="右移" disabled={i === columns.length - 1} onClick={() => move(i, 1)}>→</button>
            <button className="ui-btn ui-btn-sm" onClick={() => setColumns(columns.filter(row => row.id !== c.id))}>移除</button>
          </div>
        })}
        <button className="ui-btn" onClick={add}>添加列</button>
        {removed.map(c => <label className="block" key={c.id}>移除「{c.name}」后将任务移至
          <select className="ui-select ml-2 w-auto" value={targets[c.id] ?? ''} onChange={e => setTargets({ ...targets, [c.id]: e.target.value })}>
            <option value="">选择目标列</option>
            {columns.filter(row => (columnStatus(row) === 'done') === (columnStatus(c) === 'done')).map(row => <option key={row.id} value={row.id}>{row.name}</option>)}
          </select>
        </label>)}
      </fieldset>
      {preview && <div role="status" className="space-y-1 rounded-md border border-hairline p-3">
        <p>调整后共 {columns.length} 列，涉及 {Object.values(preview.counts).reduce((a, b) => a + b, 0)} 个任务（含回收站）。</p>
        {original.filter(c => targets[c.id] || preview.counts[c.id]).map(c =>
          <p key={c.id}>{c.name} → {columns.find(row => row.id === (targets[c.id] || c.id))?.name} · {preview.counts[c.id] ?? 0} 个</p>)}
      </div>}
      {error && <Notice tone="error">{error}</Notice>}
      <div className="flex justify-end gap-2">
        <button className="ui-btn" disabled={busy} onClick={() => preview ? setPreview(undefined) : close()}>{preview ? '返回编辑' : '取消'}</button>
        <button className="ui-btn ui-btn-primary" disabled={busy} onClick={() => void submit()}>{preview ? '确认保存' : '预览变更'}</button>
      </div>
    </div>
  </Dialog>
}
