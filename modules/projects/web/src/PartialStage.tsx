/** 局部暂存只提交行号和服务端版本。关闭弹窗后丢弃全部预览，不把仓库内容或写入授权放进本机草稿。 */
import { useLayoutEffect, useRef, useState } from 'react'
import { api, Dialog, Notice, useShell } from './runtime'
import type { GitStatus, HubProject } from './api'

type Line = { id?: number; kind: '+' | '-' | ' '; text: string; old?: number; new?: number; no_lf?: boolean }
type Block = { header: string; lines: Line[] }
type Snapshot = { version: string; blocks: Block[] }
type Preview = { patch: string; token: string }
type Receipt = { applied: boolean; status?: GitStatus; project?: HubProject }
type Props = {
  project: string; path: string; staged: boolean; root: string
  isCurrent: () => boolean
  begin: (kind: 'index') => (verified: boolean) => void
  close: () => void; refreshed: (result: Receipt) => void
}

/** 接收 block（单个差异块），返回其可选的变更行号。上下文与行尾标记不能作为独立操作，无异常。 */
function idsIn(block: Block) {
  return block.lines.flatMap(line => line.id ? [line.id] : [])
}

/** 接收 Props（工作树身份、相对路径、暂存方向、授权校验、回执登记及关闭与刷新回调），返回逐块逐行选择和只读补丁确认界面。
 * 后端重新读取完整差异，失败时禁止使用变更列表中的截断预览替代原始内容。
 */
export function PartialStage({ project, path, staged, root, isCurrent, begin, close, refreshed }: Props) {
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
  const session = useRef<AbortController | null>(null)
  const writing = useRef(false)

  /** 无参数及返回值。关闭时先中止只读请求，写入发出后则等待回执，避免把中止网络误认为撤销索引修改。 */
  function dismiss() {
    if (writing.current) return
    session.current?.abort()
    close()
  }

  // 每次重读都分配独立的取消信号，防止上一轮回包在下次打开时因挂载标志恢复而被接受。
  useLayoutEffect(() => {
    const ctl = new AbortController()
    session.current = ctl
    setSnapshot(undefined)
    setLines(new Set())
    setPreview(undefined)
    setError('')
    /** 无参数，返回本次完整读取的异步结果。重新加载或切换文件后忽略晚到的旧版本。 */
    async function read() {
      try {
        const data = await api<Snapshot>(url, { method: 'POST', body: JSON.stringify({ path, staged }), signal: ctl.signal })
        if (ctl.signal.aborted || !isCurrent()) return
        if (typeof data.version !== 'string' || !/^[a-f0-9]{64}$/.test(data.version) || !Array.isArray(data.blocks) || !data.blocks.length ||
          data.blocks.some(block => !Array.isArray(block?.lines))) throw new Error('差异不完整，请重新读取')
        setSnapshot(data)
      } catch (reason) {
        if (!ctl.signal.aborted && isCurrent()) setError(reason instanceof Error ? reason.message : '无法读取完整差异，请按文件操作')
      }
    }
    void read()
    return () => ctl.abort()
  }, [url, root, path, staged, reload, isCurrent])

  /** 接收 ids（要变更的行号数组）、checked（勾选状态）。清除旧批准，无返回值，提交期间禁止改动。 */
  function toggle(ids: number[], checked: boolean) {
    if (sending.current || !isCurrent() || session.current?.signal.aborted) return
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
    const signal = session.current?.signal
    if (!snapshot || !lines.size || sending.current || !signal || signal.aborted || !isCurrent()) return
    sending.current = true
    setBusy(true)
    setError('')
    const body = JSON.stringify({ path, staged, version: snapshot.version, lines: [...lines], confirm: preview?.token })
    const finish = preview ? begin('index') : undefined
    writing.current = !!preview
    let verified = false
    try {
      if (!preview) {
        const result = await api<Preview>(url, { method: 'POST', body, signal, timeoutMs: 25000 })
        if (signal.aborted || !isCurrent()) return
        if (typeof result.token !== 'string' || !/^[a-f0-9]{64}$/.test(result.token) || typeof result.patch !== 'string' || !result.patch.trim()) {
          throw new Error('补丁预览不完整，请重新核对')
        }
        setPreview(result)
        return
      }
      const reply = await api<Receipt>(url, { method: 'POST', body, timeoutMs: 25000 })
      if (signal.aborted || !isCurrent()) return
      // 宿主替换索引后可能无法读取状态，此时只返回 applied。带状态的回执必须同时匹配项目和绑定目录。
      if (reply.applied !== true || (!!reply.status !== !!reply.project) ||
        (reply.project && (reply.project.id !== project || reply.project.local_dir !== root))) {
        throw new Error('未收到匹配的索引回执')
      }
      verified = true
      notify('已' + label + ' ' + lines.size + ' 行' + (reply.status ? '' : '，正在重新读取仓库'))
      refreshed(reply)
    } catch (reason) {
      if (signal.aborted || !isCurrent()) return
      const message = reason instanceof Error ? reason.message : '未收到操作结果'
      setError(message + (preview ? '。请重新读取索引，核对实际结果。' : ''))
      setPreview(undefined)
      if (preview || (reason as { status?: number })?.status === 409) setSnapshot(undefined)
    } finally {
      finish?.(verified)
      writing.current = false
      sending.current = false
      if (!signal.aborted) setBusy(false)
    }
  }

  return <Dialog title={label + '选中改动'} description={path} onClose={dismiss}
    footer={<>
      <button type="button" className="ui-btn" disabled={busy && !!preview} onClick={dismiss}>取消</button>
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
