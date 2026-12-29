/** 项目命令浏览、启动、输出与草稿编辑。 */
import { useEffect, useMemo, useRef, useState } from 'react'
import { Copy, Download, Eye, EyeOff, KeyRound, Loader2, MonitorPlay, Pencil, Pin, Play, Plus, RefreshCw, Square, Terminal, Trash2 } from 'lucide-react'
import { useShell } from './runtime'
import { CAP, useCapability } from './runtime'
import { useProjectScripts } from './useProjectScripts'
import { copyText, COPY_FAILED } from './runtime'
import { Dialog } from './runtime'
import { Card, EmptyState, Notice, Tag } from './runtime'
import { StateIcon } from './CITab'
import { AIDiagnosePanel, AIDiagnoseTrigger, useAIDiagnose } from './AIDiagnoseBox'
import { fmtDuration, relTime, scriptsApi, stripAnsi, type CustomScript, type HubProject, type Script, type ScriptRun } from './api'

const SOURCE_LABEL: Record<string, string> = {
  make: 'Makefile',
  just: 'justfile',
  npm: 'npm',
  pnpm: 'pnpm',
  yarn: 'yarn',
  bun: 'bun',
  go: 'Go',
  cargo: 'Cargo',
  custom: '自定义',
}

const runState = (s: ScriptRun['status']) => (s === 'error' ? 'failure' : s)

type ScriptsProps = {
  project: HubProject
  focusRun?: string | null
  /** 传入名称、命令和子目录，由宿主打开本机服务编辑器，无返回值。 */
  onRunLocal?: (script: { name: string; command: string; dir: string }) => void
}

/** 以 props（项目与运行定位参数）渲染命令页，无异常。切换项目销毁旧草稿和运行选择。 */
export function ScriptsTab(props: ScriptsProps) {
  return <ProjectCommands key={props.project.id} {...props} />
}

/** 根据项目、运行标识和本机服务入口渲染命令及运行记录。请求失败在页面提示，保留打开的草稿。 */
function ProjectCommands({ project, focusRun, onRunLocal }: ScriptsProps) {
  const { notify } = useShell()
  // 命令实际在宿主上执行，入口由宿主能力开关控制。
  const scriptCap = useCapability(CAP.projectScripts)
  const { data, err, load } = useProjectScripts(project.id, 'editor')
  const scripts = data?.scripts
  const runs = data?.runs ?? []
  const [selected, setSelected] = useState<string | null>(focusRun ?? null)
  const [editing, setEditing] = useState(false)
  const [starting, setStarting] = useState('')

  // 初始展示最近一次运行，后续同步刷新时保持用户手动选择的记录。
  useEffect(() => {
    if (focusRun) setSelected(focusRun)
  }, [focusRun])
  useEffect(() => {
    if (data) setSelected(cur => cur ?? data.runs[0]?.id ?? null)
  }, [data])

  const lastRun = useMemo(() => {
    const out: Record<string, ScriptRun> = {}
    for (const r of runs) if (!out[r.script_id]) out[r.script_id] = r
    return out
  }, [runs])

  const groups = useMemo(() => {
    const g: { key: string; label: string; items: Script[] }[] = []
    for (const s of scripts || []) {
      const key = `${s.source}:${s.dir}`
      let grp = g.find((x) => x.key === key)
      if (!grp) {
        grp = { key, label: SOURCE_LABEL[s.source] + (s.dir !== '.' ? ` · ${s.dir}/` : ''), items: [] }
        g.push(grp)
      }
      grp.items.push(s)
    }
    return g
  }, [scripts])

  /** 接收 s（可运行命令），异步选中新运行，无返回值。失败提示后读回当前命令，不自动重试执行。 */
  const start = async (s: Script) => {
    setStarting(s.id)
    try {
      const r = await scriptsApi.run(project.id, s, data?.custom_version)
      setSelected(r.id)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setStarting('')
      void load()
    }
  }
  const stop = (id: string) => scriptsApi.stop(id).catch((e) => notify(e.message, true))

  if (err && !editing) return <Notice tone="error">{err} <button type="button" className="ui-btn" onClick={load}>重新读取</button></Notice>
  if (!data || !scripts) return <div className="text-[13px] text-muted">识别项目命令…</div>

  return (
    <div className="grid gap-5 lg:grid-cols-[minmax(280px,380px)_1fr]">
      <Card
        flush
        title="命令"
        description={project.local_dir ? '从 Makefile、package.json、justfile、go.mod、Cargo.toml 识别' : '可编辑同步的自定义命令。绑定本机目录后才能识别文件和运行。'}
        actions={
          <>
            <button type="button" className="ui-btn ui-btn-ghost h-8 px-2" onClick={load} title="重新识别">
              <RefreshCw className="h-3.5 w-3.5" />
            </button>
            <button type="button" className="ui-btn h-8" disabled={!data.custom_version} title={data.custom_version ? undefined : '请升级服务端后编辑'} onClick={() => setEditing(true)}>
              <Pencil className="h-3.5 w-3.5" /> 自定义
            </button>
          </>
        }
      >
        {data.custom_warning && <Notice tone="error">{data.custom_warning}。已暂停相关命令，请打开「自定义」修改。</Notice>}
        {groups.length === 0 ? (
          <div className="p-5">
            <EmptyState
              icon={Terminal}
              title="没有识别到命令"
              description="可以添加自定义命令，例如 ./scripts/build.sh"
              action={
                <button type="button" className="ui-btn ui-btn-primary" disabled={!data.custom_version} title={data.custom_version ? undefined : '请升级服务端后编辑'} onClick={() => setEditing(true)}>
                  <Plus className="h-3.5 w-3.5" /> 添加命令
                </button>
              }
            />
          </div>
        ) : (
          groups.map((g) => (
            <div key={g.key} className="border-b border-hairline-soft last:border-b-0">
              <div className="bg-surface px-4 py-1.5 text-[11.5px] font-medium text-muted">{g.label}</div>
              {g.items.map((s) => {
                const last = lastRun[s.id]
                const running = last?.status === 'running'
                return (
                  <div key={s.id} className={`group flex items-center gap-2 px-4 py-2 ${last && selected === last.id ? 'bg-surface' : ''}`}>
                    <button type="button" className="min-w-0 flex-1 text-left" onClick={() => last && setSelected(last.id)} disabled={!last} title={s.command}>
                      <span className="flex items-center gap-2">
                        {last ? <StateIcon state={runState(last.status)} className="h-3.5 w-3.5" /> : <span className="w-3.5" />}
                        <span className="truncate text-[13px] text-ink">{s.name}</span>
                        {s.pinned && <Pin className="h-3 w-3 shrink-0 text-tone-warn" aria-label="已置顶到概览" />}
                        {s.has_env && <Tag title="已配置命令环境变量">ENV</Tag>}
                        {s.long && <Tag title="通常会一直运行，需要手动停止">常驻</Tag>}
                      </span>
                      <span className="block truncate pl-[22px] font-mono text-[11px] text-muted-soft">
                        {s.source === 'custom' && s.dir && s.dir !== '.' ? `${s.dir}/ · ` : ''}
                        {s.command}
                      </span>
                    </button>
                    {project.local_dir && onRunLocal && (
                      <button
                        type="button"
                        className={`ui-btn ui-btn-ghost h-7 px-2 text-[12px] ${s.long ? '' : 'opacity-100 sm:opacity-0 sm:group-hover:opacity-100 sm:focus:opacity-100'}`}
                        title="作为本机服务托管运行：可开机启动、异常退出自动重启，出现在「本机服务」"
                        onClick={() => onRunLocal(s)}
                      >
                        <MonitorPlay className="h-3 w-3" /> 本机服务
                      </button>
                    )}
                    {running ? (
                      <button type="button" className="ui-btn h-7 px-2 text-[12px]" onClick={() => stop(last.id)}>
                        <Square className="h-3 w-3" /> 停止
                      </button>
                    ) : (
                      <button
                        type="button"
                        className="ui-btn h-7 px-2 text-[12px]"
                        disabled={!project.local_dir || starting === s.id || !scriptCap.available}
                        title={!project.local_dir ? '请先绑定本机目录' : scriptCap.available ? undefined : `在此主机不可用：${scriptCap.reason || ''}`}
                        onClick={() => start(s)}
                      >
                        {starting === s.id ? <Loader2 className="h-3 w-3 animate-spin" /> : <Play className="h-3 w-3" />} 运行
                      </button>
                    )}
                  </div>
                )
              })}
            </div>
          ))
        )}
      </Card>

      <div className="min-w-0 space-y-3">
        {runs.length > 0 && (
          <div className="flex flex-wrap gap-1.5">
            {runs.map((r) => (
              <button
                key={r.id}
                type="button"
                onClick={() => setSelected(r.id)}
                className={`inline-flex items-center gap-1.5 rounded-md border px-2 py-1 text-[12px] ${selected === r.id ? 'border-tone-info bg-tone-info-soft/40 text-ink' : 'border-hairline text-muted hover:bg-surface'}`}
              >
                <StateIcon state={runState(r.status)} className="h-3 w-3" />
                {r.name}
                <span className="text-muted-soft">{relTime(r.started_at)}</span>
              </button>
            ))}
          </div>
        )}
        {selected && runs.some((r) => r.id === selected) ? (
          <RunOutput key={selected} projectId={project.id} runId={selected} onStop={stop} onFinished={load} />
        ) : (
          <div className="rounded-md border border-dashed border-hairline p-8 text-center text-[13px] text-muted">
            运行一个命令后在这里查看输出。运行记录只保存在内存里（每个项目最近 10 次），重启 Dashbord 后清空。
          </div>
        )}
      </div>

      {editing && (
        <CustomDialog
          projectId={project.id}
          initial={data.custom}
          version={data.custom_version ?? ''}
          onClose={() => setEditing(false)}
          onSaved={() => {
            setEditing(false)
            load()
          }}
        />
      )}
    </div>
  )
}

function RunOutput({ projectId, runId, onStop, onFinished }: { projectId: string; runId: string; onStop: (id: string) => void; onFinished: () => void }) {
  const { notify } = useShell()
  const diag = useAIDiagnose()
  const [run, setRun] = useState<ScriptRun | null>(null)
  const [text, setText] = useState('')
  const [trunc, setTrunc] = useState(false)
  const [err, setErr] = useState('')
  const offset = useRef(0)
  const box = useRef<HTMLDivElement | null>(null)
  const stick = useRef(true)

  useEffect(() => {
    let alive = true
    let timer: ReturnType<typeof setTimeout>
    const tick = async () => {
      try {
        const r = await scriptsApi.output(runId, offset.current)
        if (!alive) return
        if (r.truncated) setTrunc(true)
        if (r.output) setText((t) => (t + stripAnsi(r.output)).slice(-400_000))
        offset.current = r.next
        setRun((prev) => {
          if (prev?.status === 'running' && r.run.status !== 'running') onFinished()
          return r.run
        })
        if (r.run.status === 'running') timer = setTimeout(tick, 700)
      } catch (e: any) {
        if (alive) setErr(e.message)
      }
    }
    tick()
    return () => {
      alive = false
      clearTimeout(timer)
    }
  }, [runId, onFinished])

  useEffect(() => {
    if (stick.current && box.current) box.current.scrollTop = box.current.scrollHeight
  }, [text])

  if (err) return <Notice tone="error">{err}</Notice>
  if (!run) return <div className="text-[13px] text-muted">读取输出…</div>
  return (
    <div className="overflow-hidden rounded-md border border-hairline">
      <div className="flex items-center gap-2 border-b border-hairline bg-surface px-3 py-2 text-[12.5px]">
        <StateIcon state={runState(run.status)} className="h-3.5 w-3.5" />
        <span className="font-medium text-ink">{run.name}</span>
        <span className="min-w-0 flex-1 truncate font-mono text-[11.5px] text-muted">
          {run.dir !== '.' && `${run.dir}/ · `}
          {run.command}
        </span>
        <span className="font-mono text-[11.5px] text-muted">{fmtDuration(run.started_at, run.finished_at)}</span>
        {run.status === 'error' && (
          <AIDiagnoseTrigger
            projectId={projectId}
            payload={{ source: 'script', run_id: run.id }}
            onStart={(u, b) => void diag.start(u, b)}
            busy={diag.busy}
          />
        )}
        <button
          type="button"
          className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]"
          title="复制输出"
          disabled={!text}
          onClick={() => void copyText(text).then((ok) => notify(ok ? '已复制输出' : COPY_FAILED, !ok))}
        >
          <Copy className="h-3 w-3" />
        </button>
        <button
          type="button"
          className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]"
          title="下载日志"
          disabled={!text}
          onClick={() => {
            const blob = new Blob([text], { type: 'text/plain;charset=utf-8' })
            const url = URL.createObjectURL(blob)
            const a = document.createElement('a')
            a.href = url
            a.download = `${run.name.replace(/[^\w.-]+/g, '_')}.log`
            a.click()
            URL.revokeObjectURL(url)
          }}
        >
          <Download className="h-3 w-3" />
        </button>
        {run.status === 'running' && (
          <button type="button" className="ui-btn h-7 px-2 text-[12px]" onClick={() => onStop(run.id)}>
            <Square className="h-3 w-3" /> 停止
          </button>
        )}
      </div>
      <div
        ref={box}
        onScroll={(e) => {
          const el = e.currentTarget
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40
        }}
        className="h-[56vh] overflow-auto bg-[#0d1117] p-3 font-mono text-[11.5px] leading-[1.55] text-[#c9d1d9]"
      >
        {trunc && <div className="mb-2 text-[#d29922]">…前面的输出过长，只保留最后 1 MB</div>}
        <pre className="whitespace-pre-wrap break-all">{text}</pre>
      </div>
      {diag.open && (
        <div className="border-t border-hairline p-3">
          <AIDiagnosePanel open={diag.open} busy={diag.busy} text={diag.text} err={diag.err} onClose={diag.close} />
        </div>
      )}
    </div>
  )
}

/**
 * 接收项目标识、命令列表、版本和关闭、保存回调，返回编辑弹窗。失败原样保留草稿。
 * 打开时冻结版本，事件刷新只能提示有更新，不能将未核对的旧输入绑定到更新后的版本。
 */
function CustomDialog({ projectId, initial, version, onClose, onSaved }: { projectId: string; initial: CustomScript[]; version: string; onClose: () => void; onSaved: () => void }) {
  const [baseline] = useState(version)
  const stale = baseline !== version
  const [list, setList] = useState<CustomScript[]>(initial.length ? initial.map((s) => ({ ...s, env: s.env ? s.env.map((e) => ({ ...e })) : [] })) : [{ name: '', command: '', dir: '', pinned: false, env: [] }])
  const [openEnv, setOpenEnv] = useState<Record<number, boolean>>({})
  const [showVals, setShowVals] = useState<Record<string, boolean>>({})
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const set = (i: number, patch: Partial<CustomScript>) => setList(list.map((s, j) => (j === i ? { ...s, ...patch } : s)))
  /** 无参提交返回 Promise<void>。保留已有标识，新增项由服务端分配，版本冲突时提示重新核对。 */
  const save = async () => {
    if (busy || stale) return
    setBusy(true)
    setErr('')
    try {
      await scriptsApi.saveCustom(
        projectId,
        baseline,
        list
          .filter((s) => s.id || s.name.trim() || s.command.trim())
          .map((s) => ({
            id: s.id,
            name: s.name.trim(),
            command: s.command.trim(),
            dir: (s.dir || '').trim() || undefined,
            pinned: !!s.pinned || undefined,
            env: (s.env || []).filter((e) => e.key.trim()).map((e) => ({ key: e.key.trim(), value: e.value })),
          })),
      )
      onSaved()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      title="自定义命令"
      description="在项目目录或子目录执行。请把凭据填入加密环境变量，在命令中用 $API_TOKEN 等变量引用。只有变量值受「同步凭据」开关保护。"
      onClose={onClose}
      wide="xl"
      footer={
        <>
          <button type="button" className="ui-btn mr-auto" onClick={() => setList([...list, { name: '', command: '', dir: '', pinned: false, env: [] }])}>
            <Plus className="h-3.5 w-3.5" /> 添加命令
          </button>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={busy || stale} onClick={save}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}保存
          </button>
        </>
      }
    >
      <div className="space-y-3">
        {stale && <Notice tone="error">命令或本机目录已更新。当前草稿已保留，请复制需要的修改，关闭后重新打开核对。</Notice>}
        {list.map((s, i) => {
          const envs = s.env || []
          const envOpen = !!openEnv[i] || envs.length > 0
          return (
            <div key={s.id ?? i} className="space-y-2 rounded-lg border border-hairline-soft bg-surface/50 p-3">
              <div className="flex flex-wrap items-center gap-2 sm:flex-nowrap">
                <input className="ui-input min-w-[120px] flex-1 sm:w-36 sm:flex-none" placeholder="名称，如 deploy" value={s.name} onChange={(e) => set(i, { name: e.target.value })} />
                <input className="ui-input min-w-[160px] flex-1 font-mono text-[12.5px]" placeholder="命令，如 ./scripts/deploy.sh" value={s.command} onChange={(e) => set(i, { command: e.target.value })} />
                <input className="ui-input min-w-[90px] sm:w-28 sm:flex-none font-mono text-[12px]" placeholder="子目录（可选）" value={s.dir || ''} onChange={(e) => set(i, { dir: e.target.value })} title="相对项目根目录的子目录，如 web" />
                <button
                  type="button"
                  className={`ui-btn h-8 px-2 text-[12px] ${s.pinned ? 'border-tone-warn-line bg-tone-warn-soft/60 text-tone-warn' : 'ui-btn-ghost'}`}
                  title="置顶到项目概览页快捷运行"
                  onClick={() => set(i, { pinned: !s.pinned })}
                >
                  <Pin className="h-3.5 w-3.5" />
                </button>
                <button
                  type="button"
                  className="ui-btn ui-btn-ghost h-8 px-2 text-[12px]"
                  title="配置命令环境变量"
                  onClick={() => {
                    setOpenEnv((cur) => ({ ...cur, [i]: !cur[i] }))
                    if (!envOpen && envs.length === 0) set(i, { env: [{ key: '', value: '' }] })
                  }}
                >
                  <KeyRound className="h-3.5 w-3.5" />
                  {envs.length > 0 && <span className="font-mono text-[11px]">{envs.length}</span>}
                </button>
                <button type="button" className="ui-btn ui-btn-ghost h-8 px-2" onClick={() => {
                  // 行删除后下标会复用，所有变量恢复遮罩，避免将下一条命令的值意外显示出来。
                  setShowVals({})
                  setOpenEnv({})
                  setList(list.filter((_, j) => j !== i))
                }} title="删除">
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
              {envOpen && (
                <div className="space-y-1.5 border-t border-hairline-soft pt-2">
                  <div className="flex items-center justify-between text-[11.5px] text-muted">
                    <span>环境变量（同步受「同步凭据」开关控制）</span>
                    <button
                      type="button"
                      className="text-primary hover:underline"
                      onClick={() => set(i, { env: [...envs, { key: '', value: '' }] })}
                    >
                      + 添加变量
                    </button>
                  </div>
                  {envs.map((ev, ei) => {
                    const k = `${i}:${ei}`
                    return (
                      <div key={ei} className="flex items-center gap-2">
                        <input
                          className="ui-input h-7 w-40 font-mono text-[12px]"
                          placeholder="KEY"
                          value={ev.key}
                          onChange={(e) => set(i, { env: envs.map((x, j) => (j === ei ? { ...x, key: e.target.value } : x)) })}
                        />
                        <input
                          type={showVals[k] ? 'text' : 'password'}
                          className="ui-input h-7 flex-1 font-mono text-[12px]"
                          placeholder="VALUE"
                          value={ev.value}
                          onChange={(e) => set(i, { env: envs.map((x, j) => (j === ei ? { ...x, value: e.target.value } : x)) })}
                        />
                        <button
                          type="button"
                          className="ui-btn ui-btn-ghost h-7 px-1.5"
                          onClick={() => setShowVals((v) => ({ ...v, [k]: !v[k] }))}
                          title={showVals[k] ? '隐藏值' : '显示值'}
                        >
                          {showVals[k] ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                        </button>
                        <button
                          type="button"
                          className="ui-btn ui-btn-ghost h-7 px-1.5"
                          onClick={() => {
                            setShowVals({})
                            set(i, { env: envs.filter((_, j) => j !== ei) })
                          }}
                          title="删除变量"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    )
                  })}
                </div>
              )}
            </div>
          )
        })}
      </div>
      {err && <div className="text-[12px] text-tone-error">{err}</div>}
    </Dialog>
  )
}
