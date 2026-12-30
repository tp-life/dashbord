/** 浏览器仅缓存尚未确认的解题草稿。密钥由当前工作区提供，密文按编辑会话分开，避免多个标签页覆盖。 */
import { useEffect, useRef, useState } from 'react'
import { localKey, seal, unseal } from './localCopy'
import { practiceApi } from './api'

type Access = { scope: string; key: string }
type Copy = { code: string; version: string; at: number }
type Saved = Copy & { name: string; sealed: string }
type Remote = { code: string; version: string }
/** readCopies 接收当前身份的密钥和题目作用域，异步返回可恢复副本及损坏数，单条坏数据不会遮蔽其他副本。 */
async function readCopies(key: CryptoKey, prefix: string) {
  const copies: Saved[] = []
  let broken = 0
  for (const name of Object.keys(localStorage).filter(k => k.startsWith(prefix))) {
    const sealed = localStorage.getItem(name)
    if (!sealed) continue
    try {
      const copy = await unseal<Copy>(key, name, sealed)
      if (typeof copy.code !== 'string' || !copy.version || !Number.isFinite(copy.at)) throw new Error('草稿格式损坏')
      copies.push({ ...copy, name, sealed })
    } catch { broken++ }
  }
  return { copies: copies.sort((a, b) => b.at - a.at), broken }
}

/** useSolutionDraft 接收题目标识 slug 和代码显示回调，返回编辑、补交与冲突处理接口。
 * 离开编辑器时尝试补交，保留尚未确认的本机副本。存储、身份或网络异常均留在状态栏。
 */
export function useSolutionDraft(slug: string, display: (code: string) => void) {
  const [status, setStatus] = useState('')
  const [warning, setWarning] = useState('')
  const [copies, setCopies] = useState<Saved[]>([])
  const [remote, setRemote] = useState<Remote | null>(null)
  const state = useRef({
    version: '', scope: '', name: '', key: null as CryptoKey | null, sequence: 0,
    code: '', dirty: false, failed: false, saving: false, protected: true, disposed: false,
    timer: 0, conflict: false, last: '', generation: 0, recovered: null as Saved | null,
  }).current

  /** initialize 接收题目响应中的代码、版本及可选密钥，返回异步加载结果。无密钥时保留在线保存并告知风险。 */
  async function initialize(code: string, version: string, access?: Access) {
    const generation = ++state.generation
    state.code = code
    state.version = version
    state.scope = access?.scope || ''
    display(code)
    if (!access || !crypto.subtle) {
      setWarning('当前环境无法加密本机草稿，离开前请确认已保存到服务端。')
      return
    }
    try {
      const key = await localKey(access.key)
      const prefix = 'practice.unsent.v1.' + access.scope + '.' + encodeURIComponent(slug) + '.'
      const result = await readCopies(key, prefix)
      if (generation !== state.generation || state.disposed) return
      state.key = key
      state.name = prefix + crypto.randomUUID()
      if (result.broken) setWarning('有本机草稿无法解密，已保留原副本。')
      const pending = result.copies.filter(c => c.code !== code)
      setCopies(pending)
      // 不自动提交其他标签页尚在编辑的内容。只将最新副本带回编辑器，由用户决定继续或保留服务端版本。
      if (pending.length) {
        const latest = pending[0]
        state.recovered = latest
        state.code = latest.code
        display(latest.code)
        state.conflict = true
        setRemote({ code, version })
        setStatus('已找回本机草稿，请比较后选择要保留的版本。')
      }
    } catch { setWarning('无法读取本机草稿，请检查浏览器存储权限。在线保存仍可用。') }
  }

  /** protect 接收当前递增序号，异步保存本机密文。仅最新序号可落盘，迟到的加密结果不能复活已确认内容。 */
  async function protect(sequence: number) {
    if (!state.key) return
    try {
      const sealed = await seal(state.key, state.name, { code: state.code, version: state.version, at: Date.now() })
      if (sequence !== state.sequence || !state.dirty) return
      localStorage.setItem(state.name, sealed)
      state.last = sealed
      state.protected = true
    } catch { setWarning('本机保存失败，离开前请手动复制代码或等待服务端确认。') }
  }

  /** flush 接收是否本人主动重试 explicit（布尔值），异步串行提交当前快照。失败保留密文，冲突等待选择，旧回执只推进基线。 */
  async function flush(explicit = false) {
    // 浏览器关闭离线标签时可能先恢复网络。上次没有回执，不能把网络事件或卸载视为用户重新确认。
    if (!state.dirty || state.saving || state.conflict || state.failed && !explicit) return
    state.failed = false
    const sequence = state.sequence
    state.saving = true
    setStatus('正在保存草稿…')
    try {
      const reply = await practiceApi.saveDraft(slug, state.code, state.version, state.scope)
      if (reply.conflict) {
        state.conflict = true
        setRemote({ code: reply.code ?? '', version: reply.version })
        setStatus('草稿已在其他页面或设备更新，请先比较。')
        return
      }
      state.version = reply.version
      if (sequence !== state.sequence) return
      state.dirty = false
      state.protected = true
      setStatus('草稿已保存到服务端')
      // 仅在回执成功后清理本次提交所依据的原副本。其他标签页修改过的密文和独立分支继续保留。
      try {
        if (state.last && localStorage.getItem(state.name) === state.last) localStorage.removeItem(state.name)
        if (state.recovered) {
          remove(state.recovered)
          state.recovered = null
        }
      } catch { setWarning('已保存到服务端，本机旧副本清理失败。') }
    } catch (e) {
      if (sequence === state.sequence) {
        state.failed = true
        setStatus('草稿尚未提交，请联网后点「立即保存」重试。' + (e instanceof Error ? e.message : ''))
      }
    } finally {
      state.saving = false
      if (sequence !== state.sequence) void flush()
    }
  }

  /** edit 接收完整代码字符串，无返回值。立即启动本机保护，网络提交短暂防抖以减少连续击键的写入。 */
  function edit(code: string) {
    state.code = code
    state.dirty = true
    // 主动继续编辑产生新版本，重新开始防抖。若已发现服务端冲突，仍须先选择两版之一。
    state.failed = false
    state.protected = false
    display(code)
    void protect(++state.sequence)
    window.clearTimeout(state.timer)
    setStatus('有未提交的草稿')
    if (state.key) state.timer = window.setTimeout(() => void flush(), 600)
    else void flush()
  }

  /** choose 接收比较后的文本和目标版本。用户明确选择后再覆盖该版本，期间发生新编辑仍会被服务端拦截。 */
  function choose(code: string, version: string) {
    state.version = version
    state.conflict = false
    state.failed = false
    setRemote(null)
    edit(code)
    void flush()
  }

  /** remove 接收用户明确删除的旧副本，核对密文没有变化后移除。其他标签页已续写时保留并提示。 */
  function remove(copy: Saved) {
    try {
      if (localStorage.getItem(copy.name) !== copy.sealed) { setWarning('该副本已变化，请重新打开题目再核对。'); return }
      localStorage.removeItem(copy.name)
      setCopies(prev => prev.filter(c => c.name !== copy.name))
    } catch { setWarning('无法删除本机草稿，请检查存储权限。') }
  }

  useEffect(() => {
    state.disposed = false
    /** beforeLeave 接收退出事件，无返回值。密文尚未写入且服务端没有确认时请求浏览器显示离开提醒。 */
    function beforeLeave(event: BeforeUnloadEvent) {
      if (state.dirty && !state.protected) { event.preventDefault(); event.returnValue = true }
    }
    window.addEventListener('beforeunload', beforeLeave)
    /** reconnect 无参数，无返回值。仅补交尚未尝试的版本，保存失败留在原页等待本人重试。 */
    function reconnect() { void flush() }
    window.addEventListener('online', reconnect)
    return () => {
      // 站内路由切换不会触发退出事件，离开时立即提交，失败仍可从已加密的副本找回。
      void flush()
      state.disposed = true
      window.clearTimeout(state.timer)
      window.removeEventListener('beforeunload', beforeLeave)
      window.removeEventListener('online', reconnect)
    }
  }, [state])
  return { initialize, edit, flush, choose, remove, status, warning, copies, remote }
}
