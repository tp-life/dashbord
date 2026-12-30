/** 空项目的首次仓库关联。地址只存在于当前表单，离开页面或关联成功即丢弃，禁止进入离线重放。 */
import { useRef, useState, type FormEvent } from 'react'
import { remoteApi, type HubProject, type ExistingRepository } from './api'

/**
 * 接收 project（HubProject，未绑定项目）、busy（boolean，本机绑定进行中）、reload（重读列表）
 * 和 openExisting（按项目标识打开设置）。返回关联表单，失败留在原项目，绝不自动切换或合并计划。
 */
export function RemoteBinding({ project, busy, reload, openExisting }: {
  project: HubProject
  busy: boolean
  reload: () => Promise<void>
  openExisting: (id: string) => void
}) {
  const [address, setAddress] = useState('')
  const [version, setVersion] = useState(project.updated_at)
  const [existing, setExisting] = useState<ExistingRepository>()
  const [message, setMessage] = useState('')
  const [saving, setSaving] = useState(false)
  const [saved, setSaved] = useState(false)
  const sending = useRef(false)
  const stale = !!address && version !== project.updated_at

  /** 接收 e（表单提交事件），返回 Promise<void>。同步锁拦截重复提交，响应丢失时只允许重新查询。 */
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (busy || sending.current || stale || saved || !address.trim()) return
    // 常见的凭据与签名误粘贴在浏览器内直接拦截。完整协议、路径和重复仓库仍由服务端统一判断。
    if (/[?#]/.test(address) || /^(?:https?|git):\/\/[^/]*@|^ssh:\/\/[^/]*:[^/]*@/i.test(address.trim())) {
      setMessage('请移除地址里的认证信息、查询参数和片段，克隆时可另选账号。')
      return
    }
    sending.current = true
    setSaving(true)
    setMessage('')
    setExisting(undefined)
    try {
      const result = await remoteApi.bindRemote(project.id, address.trim(), version)
      if (result.bound === false) {
        setExisting(result.existing)
        return
      }
      setSaved(true)
      setAddress('')
      await reload()
    } catch (error) {
      setMessage(error instanceof Error ? error.message : '无法确认关联结果，请刷新项目后核对。')
      // 宿主可能已经提交，只是登记回执或响应失败。重读不会执行第二次关联。
      await reload()
    } finally {
      sending.current = false
      setSaving(false)
    }
  }

  if (saved) return (
    <div role="status" className="mt-3 text-[13px]">
      已保存仓库关联。{saving ? '正在刷新…' : <button type="button" className="ui-btn" onClick={() => void reload()}>刷新项目</button>}
    </div>
  )
  return (
    <form className="mt-4 space-y-2 border-t border-line pt-3 text-[13px]" onSubmit={submit}>
      <label className="block space-y-1">
        <span className="font-medium">关联远端仓库</span>
        <input className="ui-input w-full font-mono" placeholder="https://github.com/team/repo.git"
          value={address} maxLength={4096} required disabled={saving} spellCheck={false} autoComplete="off" autoCapitalize="none"
          onChange={event => {
            // 从首个字符开始固定版本。后台刷新不会自动把未提交的地址应用到另一版项目。
            if (!address) setVersion(project.updated_at)
            setAddress(event.target.value)
            setExisting(undefined)
            setMessage('')
          }} />
      </label>
      <p className="text-muted">支持 HTTPS 和 SSH 地址。仅保存关联，保留原计划。需要本机代码时再克隆。</p>
      {message && <p role="alert" className="text-tone-error">{message}</p>}
      {stale ? (
        <div role="status" className="space-y-2">
          <p>项目资料已更新，请核对上方信息和仓库地址。</p>
          <button type="button" className="ui-btn" disabled={saving} onClick={() => {
            setVersion(project.updated_at)
            setMessage('')
            setExisting(undefined)
          }}>使用当前项目版本</button>
        </div>
      ) : existing ? (
        <div role="status" className="space-y-2">
          <p>仓库已关联到「{existing.name}」{existing.archived && '（已归档）'}。当前项目和任务均未改动。</p>
          <button type="button" className="ui-btn" onClick={() => openExisting(existing.id)}>打开已有项目设置</button>
        </div>
      ) : (
        <button type="submit" className="ui-btn ui-btn-primary" disabled={busy || saving || !address.trim()}>
          {saving ? '正在关联…' : '保存关联'}
        </button>
      )}
    </form>
  )
}
