/** 项目概览中的置顶命令入口，不读取编辑器内的环境变量。 */
import { useMemo, useState } from 'react'
import { Loader2, Pin, Play, Square, Terminal } from 'lucide-react'
import { useShell } from './runtime'
import { CAP, useCapability } from './runtime'
import { useProjectScripts } from './useProjectScripts'
import { useExecutionScope } from './useExecutionScope'
import { useResourceWindow } from './useResourceVisibility'
import { Card } from './runtime'
import { StateIcon } from './CITab'
import { scriptsApi, type HubProject, type Script, type ScriptRun } from './api'

const runState = (s: ScriptRun['status']) => (s === 'error' ? 'failure' : s)

/** 按 project（项目）与 onOpenRun（定位回调）展示置顶项。无目录、无命令或读取失败时返回空，启动错误由通知展示。 */
export function PinnedScriptsCard({
  project,
  onOpenRun,
}: {
  project: HubProject
  onOpenRun: (runId?: string) => void
}) {
  const { notify } = useShell()
  const scriptCap = useCapability(CAP.projectScripts)
  const current = useExecutionScope(JSON.stringify([project.id, project.local_dir]), scriptCap.available)
  const page = useResourceWindow()
  const { data, err, load } = useProjectScripts(project.id, 'overview', !!project.local_dir)
  const scripts = data?.scripts.filter(s => s.pinned) ?? []
  const runs = data?.runs ?? []
  const [starting, setStarting] = useState('')

  const lastRun = useMemo(() => {
    const out: Record<string, ScriptRun> = {}
    for (const r of runs) if (!out[r.script_id]) out[r.script_id] = r
    return out
  }, [runs])

  if (err || !project.local_dir || scripts.length === 0) return null

  /** 接收 s（置顶命令），异步打开运行记录，无返回值。失败刷新版本，禁止自动重新执行。 */
  const start = async (s: Script) => {
    if (!current() || !page.isCurrent()) return
    setStarting(s.id)
    try {
      const r = await scriptsApi.run(project.id, s, data?.custom_version)
      if (!current() || !page.isCurrent() || r.project_id !== project.id) return
      notify(`已启动命令：${s.name}`)
      onOpenRun(r.id)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setStarting('')
      void load()
    }
  }

  /** 接收 id（本机运行标识），只停止当前项目的置顶任务，返回完成信号。撤权时退出，失败不重发。 */
  const stop = (id: string) => {
    if (!current() || !page.isCurrent()) return
    return scriptsApi.stop(project.id, id).then(() => void load(), (e) => notify(e.message, true))
  }

  return (
    <Card
      title="快捷命令"
      actions={
        <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={() => onOpenRun()}>
          <Terminal className="h-3.5 w-3.5" /> 全部命令
        </button>
      }
    >
      <div className="space-y-2">
        {scripts.map((s) => {
          const last = lastRun[s.id]
          const running = last?.status === 'running'
          return (
            <div key={s.id} className="flex items-center gap-2 text-[13px]">
              {last ? <StateIcon state={runState(last.status)} className="h-3.5 w-3.5" /> : <Pin className="h-3.5 w-3.5 shrink-0 text-muted-soft" />}
              <button
                type="button"
                className="min-w-0 flex-1 text-left hover:text-primary"
                title={s.command}
                onClick={() => onOpenRun(last?.id)}
              >
                <div className="truncate font-medium text-ink">{s.name}</div>
                <div className="truncate font-mono text-[11px] text-muted-soft">
                  {s.dir && s.dir !== '.' ? `${s.dir}/ · ` : ''}
                  {s.command}
                </div>
              </button>
              {running ? (
                <button type="button" className="ui-btn h-7 px-2 text-[12px]" onClick={() => void stop(last.id)}>
                  <Square className="h-3 w-3" /> 停止
                </button>
              ) : (
                <button
                  type="button"
                  className="ui-btn h-7 px-2 text-[12px]"
                  disabled={starting === s.id || !scriptCap.available}
                  title={scriptCap.available ? undefined : `在此主机不可用：${scriptCap.reason || ''}`}
                  onClick={() => void start(s)}
                >
                  {starting === s.id ? <Loader2 className="h-3 w-3 animate-spin" /> : <Play className="h-3 w-3" />} 运行
                </button>
              )}
            </div>
          )
        })}
      </div>
    </Card>
  )
}
