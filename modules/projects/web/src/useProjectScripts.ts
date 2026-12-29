/** 命令页和概览卡共同使用的快照读取逻辑。草稿只在编辑器内部持有。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { scriptsApi } from './api'
import { useLiveEvent } from './runtime'

type Snapshot = Awaited<ReturnType<typeof scriptsApi.list>>

/**
 * 接收 id（项目标识）、view（编辑或概览）与 enabled（是否有本机绑定），返回对应快照、错误提示和刷新函数。
 * 失败时保留前一版供编辑器核对，运行和保存都必须带回原版本。切换项目后不复用其他项目的变量。
 */
export function useProjectScripts(id: string, view: 'editor' | 'overview', enabled = true) {
  const [state, setState] = useState<{ id: string; data?: Snapshot; error?: string }>()
  const request = useRef(0)

  /** 无参刷新返回 Promise<void>。手工加载与事件并发时只接受最后一次请求，错误转为提示。 */
  const load = useCallback(async () => {
    if (!enabled) return
    const seq = ++request.current
    try {
      const data = await scriptsApi.list(id, view)
      if (seq === request.current) setState({ id, data })
    } catch (error) {
      if (seq !== request.current) return
      const message = error instanceof Error ? error.message : '读取项目命令失败'
      setState(previous => ({ id, data: previous?.id === id ? previous.data : undefined, error: message }))
    }
  }, [id, view, enabled])

  // 组件卸载和切换项目时让仍在途的请求失效，避免旧响应覆盖新项目。
  useEffect(() => {
    void load()
    return () => { request.current++ }
  }, [load])

  // 任务事件更新运行记录，项目同步和恢复事件还可能带来新命令及新版本。
  useLiveEvent(event => {
    if (event.type === 'projects.changed' || event.type === 'reset' ||
        (event.task?.kind === 'script' && event.task.module === 'projects')) void load()
  })
  const current = enabled && state?.id === id ? state : undefined
  return { data: current?.data, err: current?.error, load }
}
