/** 浏览器仅缓存尚未确认的解题草稿。密钥由当前工作区提供，密文按编辑会话分开，避免多个标签页覆盖。 */
import { useEffect, useRef, useState } from 'react'
import { practiceApi } from './api'

type Access = { scope: string; key: string }
type Copy = { code: string; version: string; at: number }
type Saved = Copy & { name: string; sealed: string }
type Remote = { code: string; version: string }
const utf8 = new TextEncoder()

/** decode 接收 Base64 字符串，返回字节数组，损坏数据由浏览器抛出解码错误。 */
function decode(value: string) {
  return Uint8Array.from(atob(value), c => c.charCodeAt(0))
}

/** seal 接收临时密钥、存储键和未确认的代码版本，异步返回密文。加密失败向页面报错，不降级写明文。 */
async function seal(key: CryptoKey, name: string, copy: Copy) {
  const iv = crypto.getRandomValues(new Uint8Array(12))
  const body = await crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData: utf8.encode(name) }, key, utf8.encode(JSON.stringify(copy)))
  const bytes = new Uint8Array(iv.length + body.byteLength)
  bytes.set(iv)
  bytes.set(new Uint8Array(body), iv.length)
  let text = ''
  for (let i = 0; i < bytes.length; i += 4096) text += String.fromCharCode(...bytes.subarray(i, i + 4096))
  return btoa(text)
}

/** readCopies 接收当前身份的密钥和题目作用域，异步返回可恢复副本及损坏数，单条坏数据不会遮蔽其他副本。 */
async function readCopies(key: CryptoKey, prefix: string) {
  const copies: Saved[] = []
  let broken = 0
  for (const name of Object.keys(localStorage).filter(k => k.startsWith(prefix))) {
    const sealed = localStorage.getItem(name)
    if (!sealed) continue
    try {
      const bytes = decode(sealed)
      const raw = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: bytes.slice(0, 12), additionalData: utf8.encode(name) }, key, bytes.slice(12))
      const copy: Copy = JSON.parse(new TextDecoder().decode(raw))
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
    code: '', dirty: false, saving: false, protected: true, disposed: false,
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
      const key = await crypto.subtle.importKey('raw', decode(access.key), 'AES-GCM', false, ['encrypt', 'decrypt'])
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

  /** flush 无参数，串行提交当前快照。请求失败保留副本，冲突时暂停补交，旧回执只推进基线。 */
  async function flush() {
    if (!state.dirty || state.saving || state.conflict) return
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
      setStatus(e instanceof Error ? '草稿尚未提交，' + e.message : '草稿尚未提交，请重试')
    } finally {
      state.saving = false
      if (sequence !== state.sequence) void flush()
    }
  }

  /** edit 接收完整代码字符串，无返回值。立即启动本机保护，网络提交短暂防抖以减少连续击键的写入。 */
  function edit(code: string) {
    state.code = code
    state.dirty = true
    state.protected = false
    display(code)
    void protect(++state.sequence)
    window.clearTimeout(state.timer)
    setStatus('有未提交的草稿')
    if (state.key) state.timer = window.setTimeout(flush, 600)
    else void flush()
  }

  /** choose 接收比较后的文本和目标版本。用户明确选择后再覆盖该版本，期间发生新编辑仍会被服务端拦截。 */
  function choose(code: string, version: string) {
    state.version = version
    state.conflict = false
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
    window.addEventListener('online', flush)
    return () => {
      // 站内路由切换不会触发退出事件，离开时立即提交，失败仍可从已加密的副本找回。
      void flush()
      state.disposed = true
      window.clearTimeout(state.timer)
      window.removeEventListener('beforeunload', beforeLeave)
      window.removeEventListener('online', flush)
    }
  }, [state])
  return { initialize, edit, flush, choose, remove, status, warning, copies, remote }
}
