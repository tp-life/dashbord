import { ArrowRight, Loader2, RefreshCw, Settings } from 'lucide-react'
import { moduleSettingsTab, useShell } from '../../shell/context'
import { ModuleFooterSettings } from '../../shell/Layout'

/**
 * 项目 sidebar footer: the current check / inspection intervals with quick actions. The intervals
 * themselves are set in the settings center (设置 › 项目, see SettingsPane.tsx).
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
  const { authStatus, openPanelSettings } = useShell()
  const repo = authStatus?.repo_refresh_minutes ?? 5
  const inspect = authStatus?.auto_inspect_minutes ?? 0

  const label = repo > 0 ? `仓库每 ${repo} 分钟检查` : '仓库自动检查已关闭'
  return (
    <ModuleFooterSettings label={`${label} · 无 Agent 部署`} extra={extra} title="仓库检查与巡检">
      {(close) => (
        <div className="space-y-3">
          <div className="text-[12px] text-muted">
            {label}；部署机器{inspect > 0 ? `每 ${inspect} 分钟巡检` : '后台巡检已关闭'}。
          </div>
          <div className="flex flex-wrap gap-2">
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
            <button
              type="button"
              className="ui-btn ui-btn-sm"
              onClick={() => {
                close()
                openPanelSettings(moduleSettingsTab('projects'))
              }}
            >
              <Settings className="h-3.5 w-3.5" /> 检查与巡检设置
            </button>
          </div>
        </div>
      )}
    </ModuleFooterSettings>
  )
}
