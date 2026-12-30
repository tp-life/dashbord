/** 首页组网容器只处理宿主导航和登录生命周期，模块数据由各自的插槽拥有。 */
import { type ReactNode, useEffect, useState } from 'react'
import { ArrowUpRight, Network, Shield } from 'lucide-react'
import { authLostEvent, openLink } from '@workbench/shell'

/**
 * 接收 children（ReactNode，组合根装配的独立视图），返回原有组网卡片或空值。
 * 登录丢失立即卸载全部插槽并取消读取，避免迟到事件恢复旧账户数据。新登录由宿主重新挂载。
 */
export function NetworkWidget({ children }: { children: ReactNode }) {
  const [revoked, setRevoked] = useState(false)
  useEffect(() => {
    const event = authLostEvent()
    /** 无参数，无返回值。失权后只关闭当前挂载周期，不尝试复用旧权限。 */
    const revoke = () => setRevoked(true)
    window.addEventListener(event, revoke)
    return () => window.removeEventListener(event, revoke)
  }, [])
  if (revoked) return null
  return (
    <div className="ui-card flex h-full flex-col overflow-hidden">
      <div className="flex items-center justify-between border-b border-hairline-soft px-4 py-2.5">
        <div className="flex items-center gap-2 text-[13px] font-semibold text-ink">
          <Network className="h-4 w-4 text-violet-500" />
          <span>组网</span>
        </div>
        <div className="flex items-center gap-1">
          <button
            type="button"
            onClick={() => openLink({ module: 'network', tab: 'headscale' })}
            className="rounded px-1.5 py-0.5 text-[11px] text-muted hover:bg-surface-strong hover:text-ink"
            title="打开 Headscale 控制面"
          >
            <Shield className="inline h-3 w-3" /> Headscale
          </button>
          <button
            type="button"
            onClick={() => openLink({ module: 'network' })}
            className="rounded p-1 text-muted hover:bg-surface-strong hover:text-ink"
            title="打开组网模块"
          >
            <ArrowUpRight className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      {children}
    </div>
  )
}
