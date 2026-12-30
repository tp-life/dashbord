/** 浏览器访问流水只在当前用户和当前设备库内有效，明确排除出同步、偏好、模块快照和整机备份。 */
import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { readVisits, recordVisit, type DetailTab, type Visit } from './projectVisits'

/** 接收 key（带身份范围的存储键）和 fallback（内存记录），返回最近访问顺序。禁用存储时保留当前页面的访问。 */
function read(key: string, fallback: Visit[]): Visit[] {
  try {
    return key ? readVisits(localStorage.getItem(key)) : fallback
  } catch {
    return fallback
  }
}

/** 接收 key（已核对范围的键）和 visits（仅含标识、页签和时间的列表），返回是否写入成功。配额或权限异常不阻断导航。 */
function save(key: string, visits: Visit[]): boolean {
  if (!key) return false
  try {
    localStorage.setItem(key, JSON.stringify(visits))
    return true
  } catch {
    return false
  }
}

/**
 * 接收 scope（工作台身份摘要，null 表示尚未取得，空串表示会话失效），返回列表和稳定的访问回调。
 * 仅显式打开详情、切换实际页签和展示编辑器时记录。身份加载、项目刷新和其他标签页通知不产生新的访问。
 */
export function useProjectVisits(scope: string | null) {
  const [visits, setVisits] = useState<Visit[]>([])
  const session = useRef({ key: '', locked: false, memory: [] as Visit[], unsaved: false })

  useLayoutEffect(() => {
    const state = session.current
    const key = scope ? 'dashbord.projects.visits.v1.' + scope : ''
    state.locked = scope === ''
    if (state.key !== key || state.locked) {
      // 初次身份请求返回前可能已经打开深链。只合并本次页面的未归属操作，禁止从另一个已知身份带入记录。
      const pending = !state.key && key ? state.memory : []
      state.key = key
      state.memory = read(key, [])
      for (const visit of [...pending].reverse()) state.memory = recordVisit(state.memory, visit)
      state.unsaved = !!pending.length && !save(key, state.memory)
      setVisits(state.memory)
    }
    if (!key) return
    /** 接收 event（同源存储变更），只读取当前用户记录，无返回值。迟到的旧通知不能覆盖新的身份。 */
    function receive(event: StorageEvent) {
      if (state.key !== key || (event.key !== key && event.key !== null)) return
      state.memory = read(key, state.memory)
      state.unsaved = false
      setVisits(state.memory)
    }
    window.addEventListener('storage', receive)
    return () => window.removeEventListener('storage', receive)
  }, [scope])

  /** 接收 id（已打开的项目）、tab（实际页签）和 ref（可选已显示计划项），无返回值。存储失败只影响跨刷新恢复。 */
  const visit = useCallback((id: string, tab: DetailTab, ref?: string) => {
    const state = session.current
    if (state.locked) return
    const previous = state.unsaved ? state.memory : read(state.key, state.memory)
    state.memory = recordVisit(previous, { id, tab, ref, at: Date.now() })
    state.unsaved = !save(state.key, state.memory)
    setVisits(state.memory)
  }, [])

  return { visits: scope === '' ? [] : visits, visit }
}
