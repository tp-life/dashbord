/** 环境变量写入和配置重启是两项独立操作，重启状态未知时保留已保存的结果。 */
import { useDeploySubmission } from '../deploySubmission'
import { confirmDeploymentVersion, deploymentPendingNotice } from '../deploymentVersion'
import { updateProjectConfig } from '../projectConfig'
import { useEffect, useRef, useState } from 'react'
import { KeyRound, Loader2, RefreshCw, Save, X } from 'lucide-react'
import { api } from '../runtime'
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

/** 接收 Props（编辑目标和通知回调），返回环境变量编辑弹窗或空节点。写入和重启错误分别提示。 */
export function EnvQuickModal({ target, onClose, onSaved, onNotify }: Props) {
  const [envVars, setEnvVars] = useState<EnvVar[]>([])
  const [saving, setSaving] = useState(false)
  const [preparing, setPreparing] = useState(false)
  const savingRestart = useRef(false)
  const syncPending = useRef(false)
  const { submit, blocked, running, notice } = useDeploySubmission(target?.kind === 'deployment' ? target.deployment.id : undefined, {
    /** 接收 task（DeployTask，重启终态），无返回值和错误。只有确认成功后才提示新配置已经生效。 */
    finished(task) {
      const ok = task.status === 'success'
      const message = ok ? '环境变量已保存并同步重启生效。' : '环境变量已保存，请核对服务状态。' + (task.summary || '')
      onNotify(message + (syncPending.current ? deploymentPendingNotice : ''), !ok || syncPending.current)
      onSaved()
      onClose()
    },
    /** 接收 message（string，拒绝原因），无返回值和错误。保存已完成，退出旧表单防止再次写入。 */
    rejected(message) {
      onNotify('环境变量已保存，重启请求未受理。' + message + (syncPending.current ? deploymentPendingNotice : ''), true)
      onClose()
    },
  })
  const syncing = preparing || running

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

  /** 无参数，返回 Promise<void>。只写配置，保存失败保留输入，登记延迟单独显示。 */
  const saveOnly = async () => {
    setSaving(true)
    try {
      const cleaned = envVars.filter((kv) => kv.key.trim() !== '')
      if (target.kind === 'project') {
        await updateProjectConfig({ ...target.project, default_env_vars: cleaned })
        onNotify(`已保存服务「${target.project.name}」默认环境变量（${cleaned.length} 项）`)
      } else {
        const saved = await api<Deployment>(`/api/deployments/${target.deployment.id}`, {
          method: 'PUT',
          body: JSON.stringify({ ...target.deployment, env_vars: cleaned }),
        })
        onNotify(saved.sync_pending ? deploymentPendingNotice : '实例变量已保存为草稿，发布后生效', !!saved.sync_pending)
      }
      onSaved()
      onClose()
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setSaving(false)
    }
  }

  /** 无参数，返回 Promise<void>。保存成功后按新版本复核目标，单独报告重启失败，避免重复提交旧表单。 */
  const saveAndSync = async () => {
    if (target.kind !== 'deployment' || savingRestart.current || blocked) return
    savingRestart.current = true
    setPreparing(true)
    let saved: Deployment | undefined
    try {
      const cleaned = envVars.filter((kv) => kv.key.trim() !== '')
      saved = await api<Deployment>(`/api/deployments/${target.deployment.id}`, {
        method: 'PUT',
        body: JSON.stringify({ ...target.deployment, env_vars: cleaned }),
      })

      // 对刚保存的版本做预检，任务受理和取得实例锁时仍要复核。任务正文没有环境变量或凭据。
      if (saved.id !== target.deployment.id || saved.project_id !== target.deployment.project_id || saved.host_id !== target.deployment.host_id) {
        throw new Error('保存回执与所选实例不匹配，请先核对实例配置')
      }
      const confirmedVersion = saved.updated_at
      await confirmDeploymentVersion(target.deployment, confirmedVersion)
      syncPending.current = !!saved.sync_pending
      // 即使随后失联也要刷新已经保存的实例版本，防止用户继续使用过期表单。
      onSaved()
      await submit({
        kind: 'single', mode: 'deploy', action: 'config_sync', project_id: saved.project_id, deployment_id: saved.id,
        expected_versions: { [saved.id]: confirmedVersion },
      }, [target.deployment])
    } catch (e: any) {
      if (saved) {
        onSaved()
        onClose()
        onNotify(`环境变量已保存，未能确认重启结果，请先核实服务状态。${e.message}${saved.sync_pending ? deploymentPendingNotice : ''}`, true)
      } else {
        onNotify(e.message, true)
      }
    } finally {
      savingRestart.current = false
      setPreparing(false)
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

        {notice}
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
            disabled={saving || preparing || blocked}
            onClick={saveOnly}
            className="ui-btn ui-btn-lg disabled:opacity-50"
          >
            {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
            仅保存
          </button>
          {target.kind === 'deployment' && (
            <button
              type="button"
              disabled={saving || preparing || blocked}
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
