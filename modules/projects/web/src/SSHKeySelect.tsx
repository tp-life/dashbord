/** 项目克隆的托管密钥候选仅在弹窗内存中使用。偏好同步携带的标识可能悬空，不能自动替换为其他身份。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { remoteApi, type SSHKeyChoiceV1 } from './api'
import { projectAccessDenied } from './projectPages'
import { CAP, useCapability, useLiveEvent, useSettingsChanged } from './runtime'

/** 空候选只代表一次成功的空结果，撤权和读取失败各有独立提示。 */
type Choices = { state: 'loading' | 'ready' | 'denied' | 'failed'; items: SSHKeyChoiceV1[] }

/** 接收 active（boolean，当前是否需要 SSH 克隆），返回候选、刷新函数及选择校验函数。
 * 不为本地导入、HTTPS 或只登记引用读取密钥。关闭、切换协议或撤权时清空候选并忽略旧响应，错误不自动重放。 */
export function useSSHKeyChoices(active: boolean) {
  const files = useCapability(CAP.fileBrowser)
  const enabled = active && files.available
  const [choices, setChoices] = useState<Choices>({ state: 'loading', items: [] })
  const request = useRef<AbortController | null>(null)

  /** 无参数，返回本轮读取的 Promise。权限失效时清除名称，普通故障仍允许未绑定账号的本机默认认证。 */
  const refresh = useCallback(async () => {
    request.current?.abort()
    if (!enabled) return
    const control = new AbortController()
    request.current = control
    setChoices({ state: 'loading', items: [] })
    try {
      const items = await remoteApi.sshKeyChoices(control.signal)
      if (!control.signal.aborted) setChoices({ state: 'ready', items })
    } catch (error) {
      if (!control.signal.aborted) setChoices({ state: projectAccessDenied(error) ? 'denied' : 'failed', items: [] })
    }
  }, [enabled])

  useEffect(() => {
    if (!enabled) {
      setChoices({ state: 'loading', items: [] })
      return
    }
    void refresh()
    // 跨窗口改名、删除可能发生在标签失焦期间，返回后重新核对。只刷新候选，不代用户重新选择。
    window.addEventListener('focus', refresh)
    return () => {
      request.current?.abort()
      window.removeEventListener('focus', refresh)
    }
  }, [enabled, refresh])
  useSettingsChanged(['ssh-keys'], refresh)
  useLiveEvent(event => {
    if (event.type === 'preferences.changed' || event.type === 'reset') void refresh()
  })

  const { state, items }: Choices = enabled ? choices : { state: 'denied', items: [] }
  /** 接收 id（string，空串表示未绑定托管密钥），返回是否允许按原选择继续。未知或失效的标识必须手动处理。 */
  function blocked(id: string) {
    return state === 'denied' || state === 'loading' || (!!id && !items.some(item => item.id === id))
  }
  return { state, items, refresh, blocked }
}

/** 接收 model（候选控制器）、value（当前标识）、onChange（标识回调）和 accountKey（可选账号默认标识）。
 * 返回选择器或授权提示。账号已有托管绑定时，服务端空值会沿用账号，不能将其展示为本机默认。 */
export function SSHKeySelect({ model, value, onChange, accountKey }: {
  model: ReturnType<typeof useSSHKeyChoices>
  value: string
  onChange: (id: string) => void
  accountKey?: string
}) {
  const { state, items } = model
  const missing = !!value && !items.some(item => item.id === value)
  const retry = <button type="button" className="ui-btn ui-btn-sm" onClick={() => void model.refresh()}>重试读取</button>
  if (state === 'denied') return <span role="alert" className="text-tone-warn">没有读取 SSH 密钥候选的权限。{retry}</span>
  return <>
    <select aria-label="托管 SSH 密钥" className="ui-select" disabled={state === 'loading'} value={value}
      onChange={event => onChange(event.target.value)}>
      {missing && <option disabled value={value}>{state === 'loading' ? '正在核对密钥…' : '原密钥不可用'}</option>}
      {!accountKey && <option value="">本机默认 ~/.ssh</option>}
      {items.map(key => <option key={key.id} value={key.id}>托管密钥：{key.name}{key.id === accountKey ? '（账号默认）' : ''}</option>)}
    </select>
    {state === 'failed' && <span role="alert" className="text-tone-warn">无法读取托管密钥。{retry}</span>}
    {state === 'ready' && missing && <span role="alert" className="text-tone-warn">原密钥在本机不可用，请重新选择或检查密钥设置。{retry}</span>}
  </>
}
