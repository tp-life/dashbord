/** 局部暂存只提交行号和服务端版本。关闭弹窗后丢弃全部预览，不把仓库内容或写入授权放进本机草稿。 */
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice, useShell } from './runtime'
import type { GitStatus, HubProject } from './api'

type Line = { id?: number; kind: '+' | '-' | ' '; text: string; old?: number; new?: number; no_lf?: boolean }
type Block = { header: string; lines: Line[] }
type Snapshot = { version: string; blocks: Block[] }
type Preview = { patch: string; token: string }
type Receipt = { applied: boolean; status?: GitStatus; project?: HubProject }
type Props = {
  project: string; path: string; staged: boolean
  close: () => void; refreshed: (result: Receipt) => void
}

/** 接收 block（单个差异块），返回其可选的变更行号。上下文与行尾标记不能作为独立操作，无异常。 */
function idsIn(block: Block) {
  return block.lines.flatMap(line => line.id ? [line.id] : [])
}

/** 接收项目、相对路径、是否已暂存及关闭与刷新回调，返回逐块逐行选择和只读补丁确认界面。
 * 后端重新读取完整差异，失败时禁止使用变更列表中的截断预览替代原始内容。
 */
export function PartialStage({ project, path, staged, close, refreshed }: Props) {
  const { notify } = useShell()
  const url = '/api/projects-hub/' + encodeURIComponent(project) + '/git/partial'
  const label = staged ? '取消暂存' : '暂存'
  const [snapshot, setSnapshot] = useState<Snapshot>()
  const [lines, setLines] = useState(new Set<number>())
  const [preview, setPreview] = useState<Preview>()
  const [reload, setReload] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const sending = useRef(false)
  const mounted = useRef(false)

  useEffect(() => {
    const ctl = new AbortController()
    mounted.current = true
    setSnapshot(undefined)
    setLines(new Set())
    setPreview(undefined)
    setError('')
    /** 无参数，返回本次完整读取的异步结果。重新加载或切换文件后忽略晚到的旧版本。 */
    async function read() {
      try {
        const data = await api<Snapshot>(url, { method: 'POST', body: JSON.stringify({ path, staged }), signal: ctl.signal })
        if (!ctl.signal.aborted) setSnapshot(data)
      } catch (reason) {
        if (!ctl.signal.aborted) setError(reason instanceof Error ? reason.message : '无法读取完整差异，请按文件操作')
      }
    }
    void read()
    return () => { mounted.current = false; ctl.abort() }
  }, [url, path, staged, reload])

  /** 接收 ids（要变更的行号数组）、checked（勾选状态）。清除旧批准，无返回值，提交期间禁止改动。 */
  function toggle(ids: number[], checked: boolean) {
    if (sending.current) return
    const next = new Set(lines)
    for (const id of ids) {
      if (checked) next.add(id)
      else next.delete(id)
    }
    setLines(next)
    setPreview(undefined)
    setError('')
  }

  /** 无参数，返回预览或确认的异步结果。确认丢失回执时只提供重新读取入口，禁止复用原来的授权。 */
  async function submit() {
    if (!snapshot || !lines.size || sending.current) return
    sending.current = true
    setBusy(true)
    setError('')
    const body = JSON.stringify({ path, staged, version: snapshot.version, lines: [...lines], confirm: preview?.token })
    try {
      if (!preview) {
        const result = await api<Preview>(url, { method: 'POST', body, timeoutMs: 25000 })
        if (mounted.current) setPreview(result)
        return
      }
      const reply = await api<Receipt>(url, { method: 'POST', body, timeoutMs: 25000 })
      if (!reply.applied || (reply.project && reply.project.id !== project)) throw new Error('未收到匹配的索引回执')
      if (!mounted.current) return
      notify('已' + label + ' ' + lines.size + ' 行' + (reply.status ? '' : '，正在重新读取仓库'))
      refreshed(reply)
    } catch (reason) {
      if (!mounted.current) return
      const message = reason instanceof Error ? reason.message : '未收到操作结果'
      setError(message + (preview ? '。请重新读取索引，核对实际结果。' : ''))
      setPreview(undefined)
      if (preview || (reason as { status?: number })?.status === 409) setSnapshot(undefined)
    } finally {
      sending.current = false
      if (mounted.current) setBusy(false)
    }
  }

  return <Dialog title={label + '选中改动'} description={path} onClose={() => { if (!sending.current) close() }}
    footer={<>
      <button type="button" className="ui-btn" disabled={busy} onClick={close}>取消</button>
      {preview && <button type="button" className="ui-btn" disabled={busy} onClick={() => setPreview(undefined)}>返回选行</button>}
      {error && <button type="button" className="ui-btn" disabled={busy} onClick={() => setReload(n => n + 1)}>重新读取</button>}
      {snapshot && <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !lines.size} onClick={() => void submit()}>
        {busy ? '处理中…' : (preview ? '确认' + label : '预览补丁') + ' · ' + lines.size + ' 行'}
      </button>}
    </>}>
    <div className="space-y-3 text-sm">
      {error && <Notice tone="error">{error}</Notice>}
      {!snapshot && !error && <p>正在读取完整差异…</p>}
      {preview ? <>
        <p>以下补丁将应用到当前索引，工作区文件保持原样。{staged && '取消暂存的加减方向与原始差异相反。'}</p>
        <pre className="max-h-[52vh] overflow-auto rounded border border-hairline p-3 font-mono text-xs">{preview.patch}</pre>
      </> : snapshot && <>
        <p className="text-xs text-muted">{staged ? '当前差异从上次提交到索引。' : '当前差异从索引到工作区。'}替换一行时，勾选旧行与新行可完整{label}该次替换。</p>
        <div className="max-h-[52vh] overflow-auto rounded border border-hairline font-mono text-xs">
          {snapshot.blocks.map((block, index) => {
            const ids = idsIn(block)
            const picked = ids.filter(id => lines.has(id)).length
            return <section key={index} className="min-w-max">
              <label className="flex cursor-pointer items-center gap-2 bg-tone-info-soft px-3 py-2">
                <input type="checkbox" disabled={busy} checked={picked === ids.length}
                  ref={box => { if (box) box.indeterminate = picked > 0 && picked < ids.length }}
                  onChange={event => toggle(ids, event.target.checked)} />
                整块 {picked}/{ids.length} <span className="text-muted">{block.header}</span>
              </label>
              {block.lines.map((line, n) => <label key={n} className={'flex items-center gap-2 px-3 leading-6 ' +
                (line.kind === '+' ? 'cursor-pointer bg-tone-ok-soft' : line.kind === '-' ? 'cursor-pointer bg-tone-error-soft' : '')}>
                <span className="w-4">{line.id && <input type="checkbox" disabled={busy} checked={lines.has(line.id)}
                  aria-label={(line.kind === '+' ? '新增行 ' + line.new : '删除行 ' + line.old) + ' · ' + line.text}
                  onChange={event => toggle([line.id!], event.target.checked)} />}</span>
                <span className="w-10 select-none text-right text-muted">{line.old}</span>
                <span className="w-10 select-none text-right text-muted">{line.new}</span>
                <span className="whitespace-pre">{line.kind} {line.text}</span>
                {line.no_lf && <span className="text-muted">末尾无换行</span>}
              </label>)}
            </section>
          })}
        </div>
      </>}
    </div>
  </Dialog>
}
