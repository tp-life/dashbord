/** 项目助手统一预览入口。输入和短期确认只保留在当前组件，关闭后丢弃，不写入偏好、同步或备份。 */
import { useCallback, useEffect, useRef, useState, type ButtonHTMLAttributes } from 'react'
import { matchesSelection, type Evidence } from './assistantSession'
import { useResourceSuspension } from './useResourceVisibility'
import { api, Dialog, Notice, streamSSE, useLiveEvent } from './runtime'

/** 确认标识与选择必须一起提交。服务端会重新读取来源、验证模型与正文。 */
export type AIApproval = { confirmation: string; files: string[] }

/** 接收 url（项目模型接口字符串）、body（已确认请求）、preview（临时正文回调）和 signal（AbortSignal，中止信号）。
 * 返回完整正文的 Promise<string>。通道异常、撤权、空回答或缺失完成事件时拒绝，调用者必须丢弃预览。
 * 内核只在收到 done 事件时返回模型名，单纯读到连接末尾也可能是网络中断，不能据此放行保存。
 */
export async function streamProjectAI(url: string, body: unknown, preview: (text: string) => void, signal: AbortSignal): Promise<string> {
  let text = ''
  /** 接收 delta（string，模型增量），仅更新当前窗口的临时预览，无返回值。已取消的回调静默丢弃。 */
  const receive = (delta: string) => {
    if (signal.aborted) return
    text += delta
    preview(text)
  }
  const result = await streamSSE(url, body, receive, signal)
  if (signal.aborted || !result.model?.trim() || !text.trim()) throw new Error('未收到完整的生成结果，请重新预览')
  return text
}

type Preview = { evidence?: Evidence; confirmation: string; content: string; system: string; model: string; versions?: string[]; files?: string[] }
type ReviewProps = Omit<ButtonHTMLAttributes<HTMLButtonElement>, 'onClick'> & {
  url: string
  input: object
  onSend: (approval: AIApproval, evidence?: Evidence) => void
}

/** 接收 invalidate（无参清理回调）与 includeNotes（是否包含笔记来源），无返回值。事件未必带项目标识，无法确认当前授权时立即中断临时请求。 */
export function useAIInvalidation(invalidate: () => void, includeNotes = false) {
  useLiveEvent(event => {
    if (['projects.changed', 'reset', 'features.changed'].includes(event.type) || (includeNotes && event.type === 'notes.changed')) invalidate()
  })
}

/** 接收 approval（已展示的确认对象）与 discard（稳定的清理回调），无返回值。
 * 五分钟后清除本机可见的临时内容。浏览器休眠可能延迟定时器，实际有效期始终由服务端验证。
 */
export function useAIReviewExpiry(approval: object | undefined, discard: () => void) {
  useEffect(() => {
    if (!approval) return
    const timer = window.setTimeout(discard, 5 * 60 * 1000)
    return () => window.clearTimeout(timer)
  }, [approval, discard])
}

/** 根据 url（接口路径）、input（本次参数）、onSend（确认及可选问答来源回调）和按钮属性返回操作入口。
 * 变化时卸载旧预览，必须再次点击才允许读取新范围。失败仅显示错误，不触发旧版接口。
 */
export function AIReviewButton({ url, input, onSend, ...button }: ReviewProps) {
  const [opened, setOpened] = useState<{ url: string; source: string }>()
  const source = JSON.stringify(input)
  const unchanged = opened?.url === url && opened.source === source && !button.disabled
  /** 无参数与返回值。保持回调稳定，以免父组件重绘延长已展示确认的期限。 */
  const close = useCallback(() => setOpened(undefined), [])
  useEffect(() => {
    if (opened && !unchanged) close()
  }, [opened, unchanged, close])
  return <>
    <button {...button} type="button" onClick={() => setOpened({ url, source })} />
    {unchanged && <Review url={url} source={source} onClose={close} onSend={onSend} />}
  </>
}

/**
 * 按 url 和序列化的 source（string）获取服务端外发预览，返回确认弹窗。
 * onClose 负责卸载，onSend 分开接收一次性授权与可选的本机来源，防止把正文混入请求。取消请求不报错，网络失败时只允许重试或关闭。
 */
function Review({ url, source, onClose, onSend }: {
  url: string
  source: string
  onClose: () => void
  onSend: (approval: AIApproval, evidence?: Evidence) => void
}) {
  const [files, setFiles] = useState<string[]>([])
  const [choices, setChoices] = useState<string[]>([])
  const [preview, setPreview] = useState<Preview>()
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)
  const sent = useRef(false)
  const pending = useRef<AbortController | null>(null)
  /** 无参数或返回值。同步中断预览并阻止排队中的确认点击，重复通知不再发送授权。 */
  const discard = useCallback(() => {
    sent.current = true
    pending.current?.abort()
    onClose()
  }, [onClose])
  useAIReviewExpiry(preview, discard)
  useAIInvalidation(discard, url.endsWith('/ask'))
  useResourceSuspension(discard)

  // 独立路由保证旧服务端无法把预览解释为生成。快速切换时，旧请求即使晚返回也不更新当前确认。
  useEffect(() => {
    if (sent.current) return
    const ctrl = new AbortController()
    pending.current = ctrl
    const selection = JSON.parse(source)
    const body = JSON.stringify({ ...selection, files })
    api<Preview>(url + '/preview', { method: 'POST', body, signal: ctrl.signal }).then((value) => {
      if (ctrl.signal.aborted) return
      // 缺少接收模型、系统指令或本轮勾选文件时，用户无法核实外发范围。旧服务返回部分预览也不放行。
      if (!value?.confirmation?.trim() || !value.content?.trim() || !value.system?.trim() || !value.model?.trim() ||
          (value.files != null && (!Array.isArray(value.files) || value.files.some(file => typeof file !== 'string' || !file))) ||
          (value.versions != null && (!Array.isArray(value.versions) || value.versions.some(version => typeof version !== 'string'))) ||
          files.some(file => !value.files?.includes(file))) {
        throw new Error('无法核对模型或发送范围，请重新预览并检查服务端版本')
      }
      // 问答的引用序号直接用于窗口导航，展示前须确认资料与勾选顺序一致。其他动作沿用原预览格式。
      if (url.endsWith('/ask') && !matchesSelection(selection, value.evidence)) {
        throw new Error('资料与本轮选择不符，请关闭助手后重新核对')
      }
      setChoices(value.files ?? [])
      setPreview(value)
    }).catch((err: unknown) => {
      if (ctrl.signal.aborted) return
      // 版本冲突时再次提交同一范围仍会失败，提醒用户从入口重新载入，不自动重放上一轮请求。
      if (url.endsWith('/ask') && (err as { status?: number })?.status === 409) {
        setError('会话或资料已变化，请关闭助手后重新打开并选择资料')
      } else {
        setError(err instanceof Error ? err.message : '无法获取预览')
      }
    })
    return () => ctrl.abort()
  }, [url, source, files, retry])

  /** 接收仓库相对路径（string），无返回值。同步作废上一版确认，再重新请求，防止旧预览跨选择提交。 */
  const toggle = (file: string) => {
    pending.current?.abort()
    setPreview(undefined)
    setError('')
    setFiles(files.includes(file) ? files.filter((name) => name !== file) : [...files, file])
  }

  /** 无参数、无返回值。双击仅交付一次授权，后续生成错误由使用该入口的面板展示。 */
  const confirm = () => {
    if (!preview || sent.current) return
    if (document.hidden || !navigator.onLine) {
      discard()
      return
    }
    sent.current = true
    onClose()
    onSend({ confirmation: preview.confirmation, files }, preview.evidence)
  }

  return (
    <Dialog title="核对发送给 AI 的内容" wide="xl" onClose={discard}
      description="仅本次有效。自动过滤可能遗漏敏感信息，请先核对全文。"
      footer={<>
        <button type="button" className="ui-btn" onClick={discard}>取消</button>
        {error && <button type="button" className="ui-btn" onClick={() => { setError(''); setRetry(retry + 1) }}>重新预览</button>}
        <button type="button" className="ui-btn ui-btn-primary" disabled={!preview} onClick={confirm}>确认发送</button>
      </>}>
      <div className="space-y-3 text-[13px]">
        {choices.length > 0 && <fieldset>
          <legend>附带所选文件的差异（默认只发文件名，最多选 8 个）</legend>
          <div className="mt-2 max-h-32 overflow-auto">
            {choices.map((file) => <label key={file} className="flex gap-2 break-all font-mono">
              <input type="checkbox" checked={files.includes(file)} disabled={files.length >= 8 && !files.includes(file)} onChange={() => toggle(file)} />
              {file}
            </label>)}
          </div>
        </fieldset>}
        {error ? <Notice tone="error">{error}</Notice> : preview ? <>
          <p className="font-medium">接收模型 · {preview.model}</p>
          {!!preview.versions?.length && <p className="break-words">本机版本（仅供核对） · {preview.versions.join('，')}</p>}
          <details><summary>系统指令</summary><p className="whitespace-pre-wrap">{preview.system}</p></details>
          <pre className="max-h-[40vh] overflow-auto whitespace-pre-wrap break-all rounded-lg bg-surface-sunken p-3">{preview.content}</pre>
        </> : <p role="status">正在准备预览…</p>}
      </div>
    </Dialog>
  )
}
