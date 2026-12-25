import { useState, type ReactNode } from 'react'
import { ArrowLeft, Loader2, Power } from 'lucide-react'
import { EmptyState } from '@workbench/ui'
import { FrameLayout as ShellLayout, useFeatures, useLive, useShellChrome } from '@workbench/shell'
import { BUILTIN_BY_ID } from '../shell/builtinModules'

/** `nav` keeps the sidebar of a module whose other pages still work (merged modules). */
export function ModuleDisabled({ moduleId, nav }: { moduleId: string; nav?: ReactNode }) {
  const { setModule, notify, refreshModules } = useShellChrome()
  const { setFeature } = useFeatures()
  const { reloadSummary } = useLive()
  const [busy, setBusy] = useState(false)
  const meta = BUILTIN_BY_ID[moduleId]
  const Icon = meta?.icon || Power

  const enable = async () => {
    setBusy(true)
    try {
      const f = await setFeature(moduleId, true)
      refreshModules()
      reloadSummary().catch(() => {})
      notify(f?.has_widgets ? `已启用「${meta?.label || moduleId}」，并已添加到工作台` : `已启用「${meta?.label || moduleId}」`)
    } catch (e: any) {
      notify(`启用失败：${e.message}`, true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <ShellLayout nav={nav}>
      <div className="mx-auto max-w-lg pt-12">
        <EmptyState
          icon={Icon}
          title={`「${meta?.label || moduleId}」已在本机停用`}
          description="该模块的所有数据均已完整保留，多端同步不受影响。随时可以重新启用，启用后界面与后台任务立即恢复。"
          action={
            <div className="flex items-center justify-center gap-2">
              <button type="button" onClick={() => setModule('home')} className="ui-btn">
                <ArrowLeft className="h-3.5 w-3.5" />
                返回工作台
              </button>
              <button type="button" disabled={busy} onClick={enable} className="ui-btn ui-btn-primary">
                {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Power className="h-3.5 w-3.5" />}
                启用该模块
              </button>
            </div>
          }
        />
      </div>
    </ShellLayout>
  )
}
