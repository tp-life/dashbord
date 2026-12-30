/** 项目执行确认只属于当前窗口和当前权限，不作为项目配置参与同步、备份。 */
import { useLayoutEffect, useMemo, useRef } from 'react'

/**
 * 接收 key（string，项目或执行目标的身份）和 enabled（boolean，当前是否允许执行）。
 * 返回无参数的校验函数，异步响应或延迟确认已失效时返回 false，不抛异常。最终权限由宿主复核。
 */
export function useExecutionScope(key: string, enabled: boolean) {
  // 每次切换分配新的对象，即使切回原账号也不能复活旧确认。只在提交渲染后更新，避免并发渲染提前撤销操作。
  const scope = useMemo(() => ({ key, enabled }), [key, enabled])
  const active = useRef<typeof scope | null>(null)
  useLayoutEffect(() => {
    active.current = scope
    return () => { active.current = null }
  }, [scope])

  /** 无参数，返回发起操作的面板是否仍持有同一次授权，面板卸载后总是返回假。 */
  return function isCurrent() {
    return enabled && active.current === scope
  }
}
