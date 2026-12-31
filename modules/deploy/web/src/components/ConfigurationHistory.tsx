/** 配置历史只传递本机回执索引和脱敏差异。复制动作要求二次确认，保存的草稿仍需独立预览并确认发布。 */
import { copyResult, remainingPermit, startReading } from '../operationEvidence'
import { usePendingConfirmation } from '../usePendingConfirmation'
import { useEffect, useRef, useState } from 'react'
import { api, formatTime } from '../runtime'
import { deploymentPendingNotice } from '../deploymentVersion'

type Version = {
  id: string
  version: string
  action: 'deploy' | 'config_sync'
  applied_at: string
  available: boolean
}
type Change = { group: string; name?: string; kind: string }
type History = {
  deployment_id: string
  sampled_at: string
  latest?: Version
  versions: Version[]
  more: boolean
  selected?: string
  note?: string
  draft: string
  changes: Change[] | null
  overrides: Change[]
  copyable: boolean
  confirmation?: string
  expires_at?: string
}
type Props = {
  id: string
  expected: string
  blocked: boolean
  busy: (value: boolean) => void
  saved: (version: string) => void
}

/** 接收 items（分组变更数组），返回只含变更类型与合法变量名的列表，无异常或外部读取。 */
function Changes({ items }: { items: Change[] }) {
  return items.length ? (
    <ul className="max-h-36 space-y-1 overflow-auto py-1">
      {items.map((item, index) => (
        <li key={index} className="break-all">
          <span className="mr-2 text-muted">{item.group}</span>
          {item.name && <code className="mr-2">{item.name}</code>}
          <span className="text-tone-warn">{item.kind}</span>
        </li>
      ))}
    </ul>
  ) : <p className="text-muted">没有差异</p>
}

/** 接收 Props（目标、草稿版本、禁用状态及写入回调），返回配置历史与复制确认面板。读取或写入失败均在当前面板提示。 */
export function ConfigurationHistory({ id, expected, blocked, busy, saved }: Props) {
  const [offset, setOffset] = useState(0)
  const [revision, setRevision] = useState('')
  const [generation, setGeneration] = useState(0)
  const [history, setHistory] = useState<History & { started: ReturnType<typeof startReading> }>()
  const [confirmed, setConfirmed] = usePendingConfirmation()
  // 同号回执重新读取后会收到新的确认号，前一轮点击不能用来提交新的历史内容。
  const confirming = !!confirmed && confirmed === history?.confirmation
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const copying = useRef(false)
  const endpoint = '/api/deployments/' + encodeURIComponent(id) + '/config-history'

  // 开始预览或交付时作废上一轮确认，退出后用户必须重新核对覆盖范围。
  useEffect(() => {
    if (blocked) setConfirmed('')
  }, [blocked, setConfirmed])

  // 到期仅清除本页的复制入口，历史仍可阅读。服务端领取时独立核对有效期，浏览器计时不参与授权。
  useEffect(() => {
    if (!history?.confirmation || !history.expires_at) return
    const remaining = remainingPermit(history.sampled_at, history.expires_at, history.started)
    /** 无参数、无返回值。只使对应确认号过期，延迟到达的定时器不得清除下一页签发的新许可。 */
    const expire = () => {
      /** 接收 current（History 或空值，当前页面），返回当前历史或撤销复制后的副本，不产生异常。 */
      setHistory(current => current?.confirmation === history.confirmation
        ? { ...history, copyable: false, confirmation: undefined, note: '复制确认已过期，请刷新历史后重新核对。' }
        : current)
    }
    const timer = window.setTimeout(expire, remaining)
    /** 无参数和返回值，切换历史或卸载时取消旧定时器。 */
    return () => window.clearTimeout(timer)
  }, [history])

  // 页码、选中回执或外部版本改变都会撤销复制确认。迟到的旧查询不得覆盖新的选择。
  useEffect(() => {
    const ctl = new AbortController()
    const started = startReading()
    setHistory(undefined)
    setError('')
    setConfirmed('')
    const query = new URLSearchParams({ offset: String(offset), revision })
    api<History>(endpoint + '?' + query, { cache: 'no-store', signal: ctl.signal })
      .then(result => {
        if (ctl.signal.aborted) return
        // 首次进入和翻页默认对照本页首项。列表被替换或跨页串项时，不能沿用旧选择或展示复制按钮。
        const selected = revision || result.versions[0]?.id
        if (result.deployment_id !== id || result.selected !== selected || !Array.isArray(result.overrides) ||
            (result.copyable && !result.versions.some(item => item.id === selected && item.available))) {
          throw new Error('配置历史与所选实例或版本不符')
        }
        setHistory({ ...result, started })
      })
      .catch(() => { if (!ctl.signal.aborted) setError('无法核对本机配置历史，请刷新后重新选择。') })
    return () => ctl.abort()
  }, [id, endpoint, offset, revision, generation, expected, setConfirmed])

  /** 接收 next（number，历史列表偏移量），无返回值和错误。翻页时重新读取当页首个版本，防止复制上一页内容。 */
  function page(next: number) {
    setHistory(undefined)
    setConfirmed('')
    setRevision('')
    setOffset(next)
    setGeneration(value => value + 1)
  }

  /** 无参数，返回 Promise<void>。只传回执、草稿版本与一次性确认号，密钥始终由服务端解密。发生冲突或响应不明时不自动重发。 */
  async function copy() {
    if (!history?.selected || !history.confirmation || !history.copyable || history.draft !== expected || blocked || !confirming || copying.current) return
    if (document.hidden || !navigator.onLine || !remainingPermit(history.sampled_at, history.expires_at, history.started) || (revision && history.selected !== revision)) {
      setConfirmed('')
      setError('确认已失效，请刷新历史后重新核对。')
      return
    }
    copying.current = true
    busy(true)
    setError('')
    setNotice('')
    setConfirmed('')
    try {
      const raw = await api<unknown>(endpoint + '/copy', {
        method: 'POST', body: JSON.stringify({ draft: history.draft, revision: history.selected, confirmation: history.confirmation, confirm: true }),
      })
      const result = copyResult(raw, id, history.draft, history.selected)
      setNotice(result.sync_pending ? deploymentPendingNotice : '变量和内联文件已复制到草稿，尚未发布。')
      saved(result.updated_at)
    } catch {
      setHistory(undefined)
      setError('无法确认复制结果，请重新打开实例核对草稿，勿重复提交。')
    } finally {
      copying.current = false
      busy(false)
    }
  }

  return (
    <section aria-label="配置版本" className="mb-3 space-y-2 rounded-lg border border-hairline bg-surface p-3 text-xs">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <strong className="text-ink">配置草稿与本机发布历史</strong>
        <button type="button" className="ui-btn ui-btn-sm" disabled={blocked} onClick={() => page(0)}>刷新历史</button>
      </div>
      {notice && <p role="status">{notice}</p>}
      {error && <p role="alert" className="text-tone-error">{error}</p>}
      {!history && !error && <p className="text-muted">正在读取本机回执…</p>}
      {history && <>
        <p>草稿 · {formatTime(history.draft)}</p>
        <p>本机最近成功回执 · {history.latest ? formatTime(history.latest.applied_at) + ' · ' + (history.latest.version || '仅配置') : '暂无成功发布记录'}</p>
        <p className="text-muted">本机回执记录上次发布时使用的配置。当前环境变量和代理配置请通过“预演配置变更”核对。</p>
        {history.note && <p className="text-tone-warn">{history.note}</p>}
        {history.draft !== expected && <p className="text-tone-warn">草稿已变化，请重新打开实例再操作。</p>}
        <details>
          <summary className="cursor-pointer">草稿相对项目默认变量的覆盖（{history.overrides.length}）</summary>
          <Changes items={history.overrides} />
        </details>
        <div className="flex flex-wrap items-center gap-2">
          {history.versions.length > 0 && <select className="ui-select min-w-0 flex-1" aria-label="对照的发布版本"
            disabled={blocked} value={history.selected} onChange={event => {
              // 切换回执的同一轮渲染就撤销覆盖确认，不能等下一页请求完成才隐藏旧按钮。
              setHistory(undefined)
              setConfirmed('')
              setRevision(event.target.value)
            }}>
            {history.versions.map(item => (
              <option key={item.id} value={item.id}>
                {formatTime(item.applied_at)} · {item.action === 'config_sync' ? '配置' : '发布'} · {item.version || item.id.slice(0, 8)}{item.available ? '' : ' · 无快照'}
              </option>
            ))}
          </select>}
          {offset > 0 && <button className="ui-btn ui-btn-sm" type="button" disabled={blocked} onClick={() => page(offset - 20)}>上一页</button>}
          {history.more && <button className="ui-btn ui-btn-sm" type="button" disabled={blocked} onClick={() => page(offset + 20)}>下一页</button>}
        </div>
        {history.changes && <>
          <p>所选版本 → 当前草稿 · 已隐藏配置值及文件名</p>
          <Changes items={history.changes} />
        </>}
        {history.copyable && (!history.confirmation || !history.expires_at) && (
          <p className="text-tone-warn">缺少有效的复制确认，请刷新历史。</p>
        )}
        {history.copyable && history.selected && history.confirmation && history.expires_at && history.draft === expected && (confirming ? (
          <div className="space-y-2">
            <p>本次确认有效至 {formatTime(history.expires_at)}，过期后请刷新历史。</p>
            <p className="text-tone-warn">将覆盖草稿的全部实例变量和内联文件，包括密钥。项目默认值、共享路径、代理和进程设置保持不变。保存后按现有同步设置处理。</p>
            <div className="flex gap-2">
              <button type="button" className="ui-btn ui-btn-sm" disabled={blocked} onClick={() => setConfirmed('')}>取消</button>
              <button type="button" className="ui-btn ui-btn-sm ui-btn-primary" disabled={blocked} onClick={() => void copy()}>确认覆盖草稿</button>
            </div>
          </div>
        ) : <button type="button" className="ui-btn ui-btn-sm" disabled={blocked} onClick={() => setConfirmed(history.confirmation || '')}>复制历史变量和文件到草稿</button>)}
      </>}
    </section>
  )
}
