/** 检出预览和执行回执只在当前页面使用。目标由平台列表与用户输入共同确定，不能从回执自行推断。 */
import type { GitStatus, HubProject } from './api'

export type CheckoutTarget = { source_key: string; head_sha: string; new_branch: string }
export type CheckoutPreview = CheckoutTarget & {
  project_id: string; number: number; from_branch: string; from_head: string; token: string
}
export type CheckoutReceipt = { ok: boolean; token: string; branch: string; status: GitStatus; project: HubProject }

/** 接收 id（string，项目）、num（number，评审号）、target（CheckoutTarget，本次选择）及 view（CheckoutPreview）。
 * 无返回值。完整提交、来源或预览版本缺失时抛错，避免将同号评审或旧服务端的响应当作可执行确认。 */
export function verifyCheckoutPreview(id: string, num: number, target: CheckoutTarget, view: CheckoutPreview) {
  if (!target.source_key || !target.new_branch || !/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(target.head_sha) ||
    view?.project_id !== id || view.number !== num || view.source_key !== target.source_key ||
    view.head_sha !== target.head_sha || view.new_branch !== target.new_branch || typeof view.from_branch !== 'string' ||
    !/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(view.from_head) || !/^[a-f0-9]{64}$/.test(view.token)) {
    throw new Error('检出预览不完整或来源已变化，请刷新列表')
  }
}

/** 接收 view（CheckoutPreview，批准的切换）和 result（CheckoutReceipt，实际状态），无返回值。
 * 项目、分支、完整提交或确认版本不符时抛错。命令可能已改变仓库，调用方不得自动重试。 */
export function verifyCheckoutReceipt(view: CheckoutPreview, result: CheckoutReceipt) {
  if (result?.ok !== true || result.token !== view.token || result.project?.id !== view.project_id ||
    result.branch !== view.new_branch || result.status?.branch !== view.new_branch ||
    result.status.detached || result.status.head_sha !== view.head_sha) {
    throw new Error('未确认检出结果，请先核对本机分支和当前提交，勿重复执行')
  }
}
