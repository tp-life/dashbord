/** 本机运行表单只持有当前设备的进程草稿，不同步目录、环境变量或运行状态。 */
import { useEffect, useMemo, useRef, useState } from 'react'
import { Loader2, Play } from 'lucide-react'
import { api } from '../runtime'
import { EnvVarsEditor } from '../runtime'
import { Dialog, Field } from '../runtime'
import { Notice } from '../runtime'
import type { EnvVar } from '../runtime'
import type { ListScripts } from '../projectPorts'
import { getLocalContext } from '../setup'

type Script = ListScripts['res']['scripts'][number]
type RunTarget = ListScripts['res']['run_targets'][number]

/** 按 projectId（字符串）加载脚本建议。返回异步结果，模块缺席或拒绝时由表单降级为手工输入。 */
function listScripts(projectId: string): Promise<ListScripts['res']> {
  const ctx = getLocalContext()
  if (!ctx) return Promise.reject(new Error('项目未开启'))
  return ctx.capabilities.call<ListScripts['req'], ListScripts['res']>('projects.list_scripts.v1', { project_id: projectId })
}
import { localApi } from '../api'
import type { LocalServiceSpec, LocalSnapshot } from '../types'

/** 当前选中项目的标识、展示名和工作目录。 */
export interface RunProject {
  id: string
  name: string
  local_dir: string
}

export interface RunScript {
  name: string
  command: string
  /** 相对仓库根目录的工作目录。 */
  dir: string
}

interface AutostartStatus {
  supported: boolean
  enabled: boolean
}

/** 按 root（根目录字符串）与 dir（相对目录字符串）生成工作路径，不访问文件系统，无异常。 */
const joinDir = (root: string, dir: string) => (!dir || dir === '.' ? root : `${root.replace(/\/+$/, '')}/${dir.replace(/^\.\//, '')}`)

/**
 * 接收 project（RunProject）、可选 script（RunScript）、关闭回调和保存回调，返回运行配置对话框。
 * 无法加载建议时允许手动填写。创建失败时保留草稿并展示错误。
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
  /** 由调用方决定保存后是否立即构建和启动。 */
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

  const edited = useRef(false)

  // 同一弹窗关闭或切换项目后丢弃迟到的结果。若已手动输入命令，建议仅加入选项，避免替换用户将要运行的内容。
  useEffect(() => {
    let active = true
    listScripts(project.id).then(
      (r) => {
        if (!active) return
        setScripts(r.scripts)
        const ts = r.run_targets || []
        setTargets(ts)
        if (!script && !edited.current && ts.length) applyTarget(ts[0])
      },
      () => { if (active) setScripts([]) },
    )
    api<AutostartStatus>('/api/settings/autostart').then(
      (status) => { if (active) setBoot(status) },
      () => { if (active) setBoot(null) },
    )
    return () => { active = false }
  }, [project.id])

  // 优先展示长驻进程，避免误选一次性构建命令。
  const choices = useMemo(() => [...(scripts || [])].sort((a, b) => Number(b.long) - Number(a.long)), [scripts])
  /** 按 t（RunTarget）填写命令、目录及名称，不持久化，无返回值和异常。 */
  function applyTarget(t: RunTarget) {
    setBuild(t.build)
    setCommand(t.command)
    setCwd(joinDir(project.local_dir, t.dir))
    // 同名二进制无需再重复项目名。
    const bin = /^(Go|Rust) · (.+)$/.exec(t.label)?.[2]
    setName(bin && bin !== project.name ? `${project.name} · ${bin}` : project.name)
    setNote(t.note || '')
  }
  /** 按 id（选项字符串）应用建议或脚本，无返回值，过期选项忽略。 */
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

  /** 无参数，异步提交本机进程配置，无返回值，失败时保留输入并展示错误。 */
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
      <div className="space-y-4" onChangeCapture={() => { edited.current = true }}>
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
