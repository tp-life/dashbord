import { useCallback, useEffect, useState } from 'react'
import { Download, Loader2 } from 'lucide-react'
import { codelabApi, type TSTools } from './api'

/** State of the TypeScript component; asked for once a TypeScript file is open, followed while it installs. */
export function useTSTools(active: boolean): { tools: TSTools | null; install: () => void } {
  const [tools, setTools] = useState<TSTools | null>(null)
  const load = useCallback(() => void codelabApi.tsTools().then(setTools).catch(() => {}), [])
  const installing = Boolean(tools?.installing)
  useEffect(() => {
    if (active) load()
  }, [active, load])
  useEffect(() => {
    if (!installing) return
    const t = window.setInterval(load, 1000)
    return () => window.clearInterval(t)
  }, [installing, load])
  const install = () =>
    void codelabApi
      .installTSTools()
      .then(setTools)
      .catch((e: unknown) => setTools((t) => t && { ...t, installing: false, error: e instanceof Error ? e.message : '安装失败' }))
  return { tools, install }
}

/** Offers the download above a TypeScript file until the component is there. */
export function TSToolsBar({ tools, onInstall }: { tools: TSTools | null; onInstall: () => void }) {
  if (!tools || tools.installed) return null
  return (
    <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-hairline bg-primary-soft/40 px-3 py-1.5 text-[12px] text-body">
      {!tools.supported ? (
        <span>{tools.reason}</span>
      ) : (
        <>
          <span className="min-w-0 flex-1">
            {tools.error ? (
              <span className="text-tone-error">安装失败：{tools.error}</span>
            ) : (
              `跳转和引用需要 TypeScript ${tools.version}（从 npm 下载，解压后约 30 MB，只保存在本机，只读取代码）`
            )}
          </span>
          <button type="button" disabled={tools.installing} onClick={onInstall} className="ui-btn ui-btn-primary ui-btn-sm h-6 px-2 text-[11px]">
            {tools.installing ? <Loader2 className="h-3 w-3 animate-spin" /> : <Download className="h-3 w-3" />}
            {tools.installing ? '下载中…' : tools.error ? '重试' : '下载并启用'}
          </button>
        </>
      )}
    </div>
  )
}
