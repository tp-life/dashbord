/** 本机写入可能已完成而浏览器没收到回执。仅保留核对方向，不持久化路径、补丁或批准，不参与同步与备份。 */
import { useLayoutEffect, useRef } from 'react'
import { useResourceSuspension } from './useResourceVisibility'

export const gitRecoveryHints = {
  tree: '请展开分支页的「本机工作树」，核对目录、端口和运行记录。',
  index: '请刷新仓库，在变更页核对已暂存和未暂存的差异。',
  discard: '请刷新仓库，在变更页打开「本机恢复列表」核对原件。',
  branch: '请核对当前分支和变更页的储藏列表，切换前可能已自动储藏。',
  stash: '请核对变更页的储藏列表和工作区文件。',
}
export type GitWriteKind = keyof typeof gitRecoveryHints
export type GitInterruption = (kind: GitWriteKind) => void

/** 接收 scope（工作树身份字符串）、available（当前写权限布尔值）和 report（按操作类别提示核对的回调）。
 * 返回开始跟踪单次写入的函数。只读预览不登记。切页、撤权或断线时立即报告，不能等可能丢失的回包。
 */
export function useGitReceipts(scope: string, available: boolean, report: GitInterruption) {
  const pending = useRef(new Set<() => void>())
  /** 无参数、返回值和预期异常。每次写入自行移除登记，重复的隐藏通知不会重复提示。 */
  function interrupt() {
    for (const lost of pending.current) lost()
  }
  useResourceSuspension(interrupt)
  useLayoutEffect(() => interrupt, [scope, available])

  /** 接收 kind（GitWriteKind 操作类别），返回本次请求专用的结束函数。并发同类请求分别等待回执。 */
  return function begin(kind: GitWriteKind) {
    /** 无参数和返回值。只消费一次登记，迟到的成功不能清除已展示的恢复提示。 */
    function lost() {
      if (pending.current.delete(lost)) report(kind)
    }
    pending.current.add(lost)
    /** 接收 verified（布尔值，已在原授权周期核对回执），无返回值或异常。失败只提示，不重放。 */
    return function finish(verified: boolean) {
      if (verified) pending.current.delete(lost)
      else lost()
    }
  }
}
