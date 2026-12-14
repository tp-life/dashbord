import { useState } from 'react'
import { ArrowRight, Loader2, RefreshCw } from 'lucide-react'
import { api } from '../../api'
import { useShell } from '../../shell/context'
import { ModuleFooterSettings } from '../../shell/Layout'

const REPO_OPTIONS = [0, 1, 5, 10, 30, 60]
const INSPECT_OPTIONS = [0, 3, 5, 10, 30]

/**
 * 项目 sidebar footer: the repository status check interval and the deploy machines' background
 * inspection interval. Both live in the local panel settings (this machine's own background work,
 * not synced).
 */
export function ProjectsFooterSettings({
  extra,
  refreshing,
  onRefreshAll,
  onOpenOverview,
}: {
  extra?: React.ReactNode
  refreshing: boolean
  onRefreshAll: () => void
  onOpenOverview: () => void
}) {
  const { authStatus, refreshAuth, notify } = useShell()
  const [saving, setSaving] = useState(false)
  const repo = authStatus?.repo_refresh_minutes ?? 5
  const inspect = authStatus?.auto_inspect_minutes ?? 0

  const save = async (body: Record<string, number>, msg: string) => {
    setSaving(true)
    try {
      await api('/api/settings/panel', { method: 'PUT', body: JSON.stringify(body) })
      refreshAuth()
      notify(msg)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setSaving(false)
    }
  }

  const label = repo > 0 ? `仓库每 ${repo} 分钟检查` : '仓库自动检查已关闭'
  return (
    <ModuleFooterSettings label={`${label} · 无 Agent 部署`} extra={extra} title="仓库检查与巡检">
      {(close) => (
        <div className="space-y-3">
          <label className="block space-y-1">
            <span className="text-[12px] font-medium text-ink">仓库状态检查</span>
            <select
              className="ui-select w-full"
              disabled={saving}
              value={repo}
              onChange={(e) => {
                const v = Number(e.target.value) || 0
                void save({ repo_refresh_minutes: v }, v > 0 ? `仓库状态改为每 ${v} 分钟检查一次` : '已关闭仓库状态自动检查')
              }}
            >
              {REPO_OPTIONS.map((m) => (
                <option key={m} value={m}>
                  {m === 0 ? '关闭（只在手动刷新时检查）' : `每 ${m} 分钟`}
                </option>
              ))}
            </select>
            <span className="block text-[11.5px] text-muted">后台读取本地仓库的分支、改动与领先/落后状态（不会自动 fetch）。</span>
          </label>
          <label className="block space-y-1">
            <span className="text-[12px] font-medium text-ink">部署机器后台巡检</span>
            <select
              className="ui-select w-full"
              disabled={saving}
              value={inspect}
              onChange={(e) => {
                const v = Number(e.target.value) || 0
                void save({ auto_inspect_minutes: v }, v > 0 ? `已开启后台定时巡检：每 ${v} 分钟一次` : '已关闭后台定时自动巡检')
              }}
            >
              {INSPECT_OPTIONS.map((m) => (
                <option key={m} value={m}>
                  {m === 0 ? '关闭' : `每 ${m} 分钟`}
                </option>
              ))}
            </select>
            <span className="block text-[11.5px] text-muted">通过 SSH 检测机器重启、CPU/内存/磁盘与服务存活，无需安装 Agent。</span>
          </label>
          <div className="text-[11px] text-muted-soft">仅本机生效，不参与多端同步。</div>
          <div className="flex flex-wrap gap-2 border-t border-hairline-soft pt-2.5">
            <button type="button" className="ui-btn ui-btn-sm" disabled={refreshing} onClick={onRefreshAll}>
              {refreshing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
              立即检查全部仓库
            </button>
            <button
              type="button"
              className="ui-btn ui-btn-sm"
              onClick={() => {
                close()
                onOpenOverview()
              }}
            >
              巡检概览 <ArrowRight className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      )}
    </ModuleFooterSettings>
  )
}
