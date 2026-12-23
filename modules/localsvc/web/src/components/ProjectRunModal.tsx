import { useEffect, useMemo, useState } from 'react'
import { Loader2, Play } from 'lucide-react'
import { api } from '../runtime'
import { EnvVarsEditor } from '../runtime'
import { Dialog, Field } from '../runtime'
import { Notice } from '../runtime'
import type { EnvVar } from '../runtime'
import type { ProjectsFrontendCapabilities } from '@workbench-modules/projects/contract'
import { getLocalContext } from '../setup'

type ListScripts = ProjectsFrontendCapabilities['projects.list_scripts.v1']
type Script = ListScripts['res']['scripts'][number]
type RunTarget = ListScripts['res']['run_targets'][number]

/** The project's scripts and run targets, from 项目 (projects.list_scripts.v1). */
function listScripts(projectId: string): Promise<ListScripts['res']> {
  const ctx = getLocalContext()
  if (!ctx) return Promise.reject(new Error('项目未开启'))
  return ctx.capabilities.call<ListScripts['req'], ListScripts['res']>('projects.list_scripts.v1', { project_id: projectId })
}
import { localApi } from '../api'
import type { LocalServiceSpec, LocalSnapshot } from '../types'

/** The project fields 本机运行 needs. */
export interface RunProject {
  id: string
  name: string
  local_dir: string
}

export interface RunScript {
  name: string
  command: string
  /** Repository-relative working directory. */
  dir: string
}

interface AutostartStatus {
  supported: boolean
  enabled: boolean
}

const joinDir = (root: string, dir: string) => (!dir || dir === '.' ? root : `${root.replace(/\/+$/, '')}/${dir.replace(/^\.\//, '')}`)

/**
 * 项目 › 本机运行: runs a project command as a dashbord-supervised process (本机服务, kind "process")
 * linked to the project, with restart policy, start-with-dashbord and environment.
 */
export function ProjectRunModal({
  project,
  script,
  onClose,
  onSaved,
}: {
  project: RunProject
  script?: RunScript | null
  onClose: () => void
  /** start: the caller starts it (building first when it has a build command). */
  onSaved: (snap: LocalSnapshot, start: boolean) => void
}) {
  const [scripts, setScripts] = useState<Script[] | null>(null)
  const [targets, setTargets] = useState<RunTarget[]>([])
  const [build, setBuild] = useState('')
  const [note, setNote] = useState('')
  const [name, setName] = useState(script ? `${project.name} · ${script.name}` : project.name)
  const [command, setCommand] = useState(script?.command || '')
  const [cwd, setCwd] = useState(joinDir(project.local_dir, script?.dir || ''))
  const [restart, setRestart] = useState<LocalServiceSpec['restart']>('on-failure')
  const [autostart, setAutostart] = useState(false)
  const [startNow, setStartNow] = useState(true)
  const [env, setEnv] = useState<EnvVar[]>([])
  const [saving, setSaving] = useState(false)
  const [err, setErr] = useState('')
  const [boot, setBoot] = useState<AutostartStatus | null>(null)

  useEffect(() => {
    listScripts(project.id).then(
      (r) => {
        setScripts(r.scripts)
        const ts = r.run_targets || []
        setTargets(ts)
        // Nothing chosen yet: start from the first suggestion (e.g. the Go binary).
        if (!script && ts.length) applyTarget(ts[0])
      },
      () => setScripts([]),
    )
    api<AutostartStatus>('/api/settings/autostart').then(setBoot, () => setBoot(null))
  }, [project.id])

  // Long-running scripts (dev servers, run targets) first.
  const choices = useMemo(() => [...(scripts || [])].sort((a, b) => Number(b.long) - Number(a.long)), [scripts])
  function applyTarget(t: RunTarget) {
    setBuild(t.build)
    setCommand(t.command)
    setCwd(joinDir(project.local_dir, t.dir))
    // "Go · server" in project "shop" → "shop · server"; a binary named like the project → "shop".
    const bin = /^(Go|Rust) · (.+)$/.exec(t.label)?.[2]
    setName(bin && bin !== project.name ? `${project.name} · ${bin}` : project.name)
    setNote(t.note || '')
  }
  const pick = (id: string) => {
    if (id.startsWith('t:')) {
      const t = targets[Number(id.slice(2))]
      if (t) applyTarget(t)
      return
    }
    const s = choices.find((x) => x.id === id)
    if (!s) return
    setBuild('')
    setNote('')
    setCommand(s.command)
    setCwd(joinDir(project.local_dir, s.dir))
    setName(`${project.name} · ${s.name}`)
  }

  const save = async () => {
    setSaving(true)
    setErr('')
    try {
      const snap = await localApi.create({
        kind: 'process',
        name: name.trim(),
        group_name: '项目',
        project_id: project.id,
        spec: { command: command.trim(), build: build.trim(), cwd: cwd.trim(), restart, autostart },
        env_vars: env.filter((kv) => kv.key.trim()),
      })
      onSaved(snap, startNow)
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog
      title={`本机运行 · ${project.name}`}
      description="由 Dashbord 托管运行，并加入「本机服务」：可以启停、看日志和资源曲线，异常退出时按策略重启。"
      onClose={onClose}
      wide
      footer={
        <>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={saving || !command.trim() || !name.trim()} onClick={save}>
            {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}
            {startNow ? (build.trim() ? '添加并构建启动' : '添加并启动') : '添加'}
          </button>
        </>
      }
    >
      <div className="space-y-4">
        {(targets.length > 0 || choices.length > 0) && (
          <Field label="运行方式" hint="「推荐」按项目类型识别（Go 的 cmd/*、Cargo、package.json start 等）；也可以用项目里的任意命令">
            <select className="ui-select" value="" onChange={(e) => pick(e.target.value)}>
              <option value="">选择…</option>
              {targets.length > 0 && (
                <optgroup label="推荐">
                  {targets.map((t, i) => (
                    <option key={i} value={`t:${i}`}>
                      {t.label} — {t.build ? `${t.build} → ` : ''}
                      {t.command}
                    </option>
                  ))}
                </optgroup>
              )}
              {choices.length > 0 && (
                <optgroup label="项目命令">
                  {choices.map((s) => (
                    <option key={s.id} value={s.id}>
                      {s.long ? '常驻 · ' : ''}
                      {s.name} — {s.command}
                    </option>
                  ))}
                </optgroup>
              )}
            </select>
          </Field>
        )}
        <Field label="构建命令（可选）" hint="编译型项目先构建再运行。只在「重新构建并重启」和首次启动时执行；异常重启、开机启动直接运行已有的产物。构建失败不影响正在运行的进程。">
          <input className="ui-input font-mono" value={build} onChange={(e) => setBuild(e.target.value)} placeholder="例如：make build 或 go build -o bin/app ./cmd/app" />
        </Field>
        <Field
          label="启动命令"
          hint={
            <>
              {note && <span className="text-tone-warn">{note}。</span>}
              通过 /bin/sh -c 执行，支持 && 与 $VAR。进程在独立进程组中运行，Dashbord 重启后会重新接管。
            </>
          }
        >
          <textarea className="ui-textarea font-mono" rows={2} value={command} onChange={(e) => setCommand(e.target.value)} placeholder="例如：./bin/app --addr 127.0.0.1:8080" />
        </Field>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="名称">
            <input className="ui-input" value={name} onChange={(e) => setName(e.target.value)} />
          </Field>
          <Field label="工作目录">
            <input className="ui-input font-mono" value={cwd} onChange={(e) => setCwd(e.target.value)} />
          </Field>
          <Field label="重启策略">
            <select className="ui-select" value={restart || 'never'} onChange={(e) => setRestart(e.target.value as LocalServiceSpec['restart'])}>
              <option value="never">不自动重启</option>
              <option value="on-failure">异常退出时重启</option>
              <option value="always">总是重启</option>
            </select>
          </Field>
          <Field label="启动">
            <div className="flex h-9 items-center gap-4 text-[13px] text-body">
              <label className="flex items-center gap-2">
                <input type="checkbox" checked={autostart} onChange={(e) => setAutostart(e.target.checked)} />
                开机启动
              </label>
              <label className="flex items-center gap-2">
                <input type="checkbox" checked={startNow} onChange={(e) => setStartNow(e.target.checked)} />
                {build.trim() ? '添加后构建并启动' : '添加后立即启动'}
              </label>
            </div>
          </Field>
        </div>
        {autostart && boot && (
          <p className="text-[12px] text-muted">
            开机启动 = Dashbord 启动时自动拉起。
            {boot.enabled ? 'Dashbord 已设置为开机自启。' : boot.supported ? 'Dashbord 本身还没有设置开机自启，可以在「面板设置」里打开。' : ''}
          </p>
        )}
        <EnvVarsEditor title="环境变量" subtitle="在继承面板环境的基础上追加，加密存储" value={env} onChange={setEnv} />
        {err && <Notice tone="error">{err}</Notice>}
      </div>
    </Dialog>
  )
}
