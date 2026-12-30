/** 本轮问答的仓库文件授权只在当前窗口保留。选择提交不会自动获取文件清单，列出清单也不会读取源码。 */
import { useEffect, useState } from 'react'
import { api } from './runtime'
import type { Material } from './AssistantMaterials'

/** 空字符串保留用户尚未填完的范围。源码与差异互斥，切换提交或文件时撤回此前的内容授权。 */
export type CodeDraft = { commit: string; file: string; mode: '' | 'code' | 'diff'; from: string; to: string }
type Candidate = { key: string; path: string; status: 'A' | 'D' | 'M' }
type Props = {
  root: string; task?: string; commits: Material[]; draft?: CodeDraft
  change: (draft?: CodeDraft) => void
}
const statuses = { A: '新增', D: '删除', M: '修改' }

/** 接收 draft（可选的编辑状态），返回仅含提交标识、文件键和范围的请求对象，未明确授权或行号无效时返回空，无异常。 */
export function selectedCode(draft?: CodeDraft) {
  if (!draft?.file || !draft.commit || !draft.mode) return undefined
  const choice = { commit: draft.commit, file: draft.file, mode: draft.mode }
  if (draft.mode === 'diff') return choice
  const from = Number(draft.from)
  const to = Number(draft.to)
  if (!Number.isSafeInteger(from) || !Number.isSafeInteger(to) || from < 1 || to < from || to - from >= 80) return undefined
  return { ...choice, from, to }
}

/** 接收助手地址、任务范围、已选提交和当前授权（Props），返回按次选取控件。读取失败后可取消或重新选取，不自动发送其他来源。 */
export function AssistantCode({ root, task, commits, draft, change }: Props) {
  const item = commits.find(row => row.id === draft?.commit)
  const [files, setFiles] = useState<Candidate[]>()
  const [failed, setFailed] = useState(false)
  const current = files?.find(file => file.key === draft?.file)

  /** 无参按手动指定的提交请求文件列表，返回取消函数。切换提交或卸载即停止读取，过时结果不会重新填入新选择。 */
  useEffect(() => {
    if (!item) return
    const ctrl = new AbortController()
    const { id, at, revision } = item
    /** 无参读取文件清单，返回 Promise<void>。接口缺失、提交已变化和权限错误统一提示重新选取。 */
    async function load() {
      try {
        const result = await api<{ items: Candidate[] }>(root + '/commit-files', {
          method: 'POST', body: JSON.stringify({ task_id: task, commit: { id, at, revision } }),
          signal: ctrl.signal, timeoutMs: 7000,
        })
        if (ctrl.signal.aborted) return
        if (!Array.isArray(result.items)) throw new Error('文件列表不可用')
        setFiles(result.items)
      } catch {
        if (!ctrl.signal.aborted) setFailed(true)
      }
    }
    void load()
    return () => ctrl.abort()
  }, [root, task, item])

  /** 接收 commit（提交标识，空值撤回选择），无返回值或异常。先清空列表与行号，再按新版范围读取候选。 */
  function choose(commit: string) {
    setFailed(false)
    setFiles(undefined)
    change(commit ? { commit, file: '', mode: '', from: '1', to: '20' } : undefined)
  }

  return <div className="space-y-2 rounded-md border border-hairline-soft p-2">
    <label className="block">附加一份源码或差异
      <select className="ui-select w-full" value={draft?.commit ?? ''} onChange={e => choose(e.target.value)}>
        <option value="">不附加文件内容</option>
        {commits.map(row => <option key={row.id} value={row.id}>{row.id.slice(0, 10)} · {row.title}</option>)}
      </select>
    </label>
    {draft && <>
      <p className="text-xs text-muted">仅列所选提交变更的普通源码文件。合并提交、浅克隆边界和超过 200 份候选的提交无法选取。</p>
      {failed ? <p role="alert">文件列表不可用，请取消附加或重新选择提交。</p> :
        !files ? <p role="status">正在核对文件清单…</p> :
        !files.length ? <p role="status">此提交没有可选源码，请选择其他提交或取消附加。</p> :
        <label className="block">文件
          <select className="ui-select w-full" value={draft.file}
            onChange={e => change({ ...draft, file: e.target.value, mode: '', from: '1', to: '20' })}>
            <option value="">请选择文件</option>
            {files.map(file => <option key={file.key} value={file.key}>{statuses[file.status]} · {file.path}</option>)}
          </select>
        </label>}
      {current && <>
        <div className="flex flex-wrap gap-3">
          {current.status !== 'D' && <label><input type="radio" checked={draft.mode === 'code'}
            onChange={() => change({ ...draft, mode: 'code' })} /> 提交后的源码选段</label>}
          <label><input type="radio" checked={draft.mode === 'diff'}
            onChange={() => change({ ...draft, mode: 'diff' })} /> 单文件差异（含删除行）</label>
        </div>
        {draft.mode === 'code' && <div className="flex flex-wrap gap-2">
          <label>源码起始行 <input className="ui-input w-24" type="number" min={1} step={1} value={draft.from}
            onChange={e => change({ ...draft, from: e.target.value })} /></label>
          <label>源码结束行 <input className="ui-input w-24" type="number" min={1} step={1} value={draft.to}
            onChange={e => change({ ...draft, to: e.target.value })} /></label>
          {!selectedCode(draft) && <p role="alert">请输入从 1 开始的连续行范围，最多 80 行。</p>}
        </div>}
        {draft.mode === 'diff' && <p>仅发送增删行和行号。新增或删除文件会包含整个文件内容。</p>}
        <p className="text-xs text-muted">最多 80 行、4000 字节。相对路径仅供本机核对。请在预览中检查是否含敏感内容。</p>
      </>}
      <button type="button" className="ui-btn ui-btn-sm" onClick={() => choose('')}>取消附加文件</button>
    </>}
  </div>
}
