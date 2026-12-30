// 发行环境可停用专业扩展。只消费学习服务返回的本机状态，不改动用户的置顶、隐藏和跨设备导航顺序。
import { createContext, useContext, type ReactNode } from 'react'

/** 启动配置缺失时先保留通用学习和旧版文字面试。收到旧服务器的完整导航应答后按原有能力显示。 */
export const pendingExtensions: Readonly<Record<string, boolean>> = {
  algorithm: true, lab: true, research: true, job: true, architecture: true,
  english: true, workshop: true, subjects: true, share: true,
}
export const ExtensionLimits = createContext<Readonly<Record<string, boolean>>>(pendingExtensions)

/** 命令标识对旧书签保持稳定。独立于页面注册的快捷命令也须遵循相同开关。 */
export const commandExtension: Readonly<Record<string, string>> = {
  'practice.english.dictation': 'english',
  'practice.interview.architecture': 'architecture',
  'practice.interview.job': 'job',
  'practice.problems.lab': 'lab',
}

/** Extension 接收入口号 name（字符串）及子节点 children，返回允许显示的内容或空节点。
 * 停用时不挂载子组件，因此阅读页不会请求生词本，专业入口也不会启动语音采集。无额外请求或异常。
 */
export function Extension({name, children}: {name: string; children: ReactNode}) {
  const disabled = useContext(ExtensionLimits)
  return disabled[name] ? null : <>{children}</>
}
