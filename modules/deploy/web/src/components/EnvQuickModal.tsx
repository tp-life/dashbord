import { useEffect, useRef, useState } from 'react'
import { KeyRound, Loader2, RefreshCw, Save, X } from 'lucide-react'
import { api, wsUrl } from '../runtime'
import { useFormGuard } from '../runtime'
import { EnvVarsEditor } from '../runtime'
import type { Deployment, EnvVar, Project } from '../runtime'
import { ModalShell } from '../runtime'

interface Props {
  target: { kind: 'project'; project: Project } | { kind: 'deployment'; deployment: Deployment; project?: Project } | null
  onClose: () => void
  onSaved: () => void
  onNotify: (msg: string, isError?: boolean) => void
}

export function EnvQuickModal({ target, onClose, onSaved, onNotify }: Props) {
  const [envVars, setEnvVars] = useState<EnvVar[]>([])
  const [saving, setSaving] = useState(false)
  const [syncing, setSyncing] = useState(false)

  const form = useFormGuard(Boolean(target), onClose, Boolean(target) && !saving && !syncing)

  useEffect(() => {
    if (!target) return
    if (target.kind === 'project') {
      setEnvVars(target.project.default_env_vars || [])
    } else {
      setEnvVars(target.deployment.env_vars || [])
    }
  }, [target])

  if (!target) return null

  const saveOnly = async () => {
    setSaving(true)
    try {
      const cleaned = envVars.filter((kv) => kv.key.trim() !== '')
      if (target.kind === 'project') {
        await api(`/api/projects/${target.project.id}`, {
          method: 'PUT',
          body: JSON.stringify({ ...target.project, default_env_vars: cleaned }),
        })
        onNotify(`已保存服务「${target.project.name}」默认环境变量（${cleaned.length} 项）`)
      } else {
        await api(`/api/deployments/${target.deployment.id}`, {
          method: 'PUT',
          body: JSON.stringify({ ...target.deployment, env_vars: cleaned }),
        })
        onNotify('已保存实例环境变量')
      }
      onSaved()
      onClose()
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setSaving(false)
    }
  }

  const wsRef = useRef<WebSocket | null>(null)
  useEffect(() => () => {
    const ws = wsRef.current
    if (ws) {
      ws.onclose = null
      ws.onerror = null
      ws.onmessage = null
      ws.close()
      wsRef.current = null
    }
  }, [])

  const saveAndSync = async () => {
    if (target.kind !== 'deployment') return
    setSyncing(true)
    try {
      const cleaned = envVars.filter((kv) => kv.key.trim() !== '')
      await api(`/api/deployments/${target.deployment.id}`, {
        method: 'PUT',
        body: JSON.stringify({ ...target.deployment, env_vars: cleaned }),
      })

      await new Promise<void>((resolve, reject) => {
        let settled = false
        const finish = (err?: Error) => {
          if (settled) return
          settled = true
          wsRef.current = null
          if (err) reject(err)
          else resolve()
        }
        const ws = new WebSocket(wsUrl(`/api/deployments/${target.deployment.id}/ws/deploy`))
        wsRef.current = ws
        ws.onopen = () => ws.send(JSON.stringify({ mode: 'deploy', action: 'config_sync' }))
        ws.onmessage = (ev) => {
          try {
            const msg = JSON.parse(ev.data)
            if (msg.type === 'done') {
              ws.close()
              finish()
            } else if (msg.type === 'error') {
              ws.close()
              finish(new Error(msg.message || '同步环境变量失败'))
            }
          } catch {
            // ignore
          }
        }
        ws.onerror = () => finish(new Error('WebSocket 连接中断'))
        ws.onclose = () => finish(new Error('WebSocket 连接意外关闭'))
      })

      onNotify('环境变量已保存并同步重启生效！')
      onSaved()
      onClose()
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setSyncing(false)
    }
  }

  const heading =
    target.kind === 'project'
      ? `服务默认环境变量 · ${target.project.name}`
      : `实例环境变量 · ${target.deployment.project_name} @ ${target.deployment.host_name}${
          target.deployment.instance_name ? ` (${target.deployment.instance_name})` : ''
        }`

  return (
    <ModalShell overlayProps={form.formProps}>
      <div className="flex max-h-[85vh] w-full max-w-2xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl">
        <div className="flex shrink-0 items-center justify-between border-b border-hairline-soft px-5 py-3.5">
          <div className="flex min-w-0 items-center gap-2">
            <KeyRound className="h-4 w-4 shrink-0 text-tone-warn" />
            <span className="truncate font-semibold text-ink">{heading}</span>
          </div>
          <button type="button" onClick={onClose} disabled={syncing || saving} className="text-muted hover:text-ink disabled:opacity-40" aria-label="关闭">
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="min-h-0 flex-1 overflow-y-auto p-5 text-xs">
          <EnvVarsEditor
            title={target.kind === 'project' ? '服务级公共环境变量（该服务所有部署实例默认继承）' : '本实例专属覆盖变量（同名 Key 覆盖服务模板默认值）'}
            subtitle={
              target.kind === 'project'
                ? '修改后，下次对各实例执行发版或「同步配置」时会自动合并写入远端 shared/.env'
                : '最终生效变量 = 服务模板默认变量 + 本实例覆盖变量，写入远端 shared/.env 并自动注入 systemd / Docker'
            }
            value={envVars}
            onChange={setEnvVars}
            inherited={target.kind === 'deployment' ? target.project?.default_env_vars : undefined}
          />
        </div>

        <div className="flex shrink-0 flex-wrap items-center justify-end gap-2 border-t border-hairline-soft bg-surface px-5 py-3">
          <button
            type="button"
            disabled={saving || syncing}
            onClick={onClose}
            className="inline-flex h-9 items-center rounded-lg px-3.5 text-xs text-muted hover:bg-surface-strong"
          >
            取消
          </button>
          <button
            type="button"
            disabled={saving || syncing}
            onClick={saveOnly}
            className="ui-btn ui-btn-lg disabled:opacity-50"
          >
            {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
            仅保存
          </button>
          {target.kind === 'deployment' && (
            <button
              type="button"
              disabled={saving || syncing}
              onClick={saveAndSync}
              className="ui-btn ui-btn-primary"
            >
              {syncing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
              保存并同步重启生效
            </button>
          )}
        </div>
      </div>
    </ModalShell>
  )
}
