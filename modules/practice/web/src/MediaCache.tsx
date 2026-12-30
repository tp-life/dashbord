// 离线媒体是用户提供的原件副本，只保留在本浏览器的站点文件系统中。每块独立认证，密钥沿用本机工作区，不同步或备份。
import { useEffect, useRef, useState } from 'react'
import { seal, unseal } from './localCopy'
import { fileVersion } from './mediaTimeline'
import { errText } from './shared'
import type { StudyIdentity } from './studyWorkspace'

const stride = 4 * 1024 * 1024
type Manifest = { version: string; bytes: number; type: string; count: number; done: number }
type Props = { owner: StudyIdentity; material: string; file?: { input: File; version: string }; open: (input: File) => Promise<void> }

/** cacheRoot 接收工作区与资料的组合名称，异步返回站点根目录及不可逆的目录编号。无安全存储时抛错，不降级明文。 */
async function cacheRoot(name: string) {
  const hash = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(name))
  const id = 'practice-media-' + Array.from(new Uint8Array(hash), n => n.toString(16).padStart(2, '0')).join('')
  return { id, root: await navigator.storage.getDirectory() }
}

/** put 接收目录、块名与待写密文，异步原子替换单个文件。写入或空间不足时中止临时文件，旧检查点仍可恢复。 */
async function put(dir: FileSystemDirectoryHandle, name: string, data: Blob | string) {
  const stream = await (await dir.getFileHandle(name, { create: true })).createWritable()
  try { await stream.write(data); await stream.close() }
  catch (e) { await stream.abort().catch(() => undefined); throw e }
}

/** manifest 接收目录、本机身份及存储键，返回认证后的续存位置或空值。损坏、身份不符与权限错误向上传递，不覆盖旧副本。 */
async function manifest(dir: FileSystemDirectoryHandle, owner: StudyIdentity, name: string) {
  try {
    const file = await (await dir.getFileHandle('index')).getFile()
    const data = await unseal<Manifest>(owner.key, name, await file.text())
    if (data.count !== Math.ceil(data.bytes / stride) || data.done < 0 || data.done > data.count) throw new Error('附件目录数据损坏')
    return data
  } catch (e) {
    if (e instanceof DOMException && e.name === 'NotFoundError') return undefined
    throw e
  }
}

/** MediaCache 接收工作区、书目、可选原件和重新核验回调，返回按块续存与清理控件。浏览器无站点存储或跨标签锁时保留普通文件选择。 */
export function MediaCache({ owner, material, file, open }: Props) {
  const name = 'practice-media-v1/' + owner.scope + '/' + material
  const [index, update] = useState<Manifest>()
  const [error, warn] = useState('')
  const [working, wait] = useState(false)
  const [missing, mark] = useState(false)
  const active = useRef<AbortController | null>(null)
  useEffect(() => {
    let live = true
    if (navigator.locks && typeof navigator.storage?.getDirectory === 'function') {
      cacheRoot(name).then(async ({ root, id }) => manifest(await root.getDirectoryHandle(id), owner, name))
        .then(data => { if (live) update(data) }).catch(e => {
          if (live && e.name !== 'NotFoundError') { mark(true); warn('无法校验本机附件，可清理后重新保存。') }
        })
    }
    return () => { live = false; active.current?.abort() }
  }, [name, owner])
  if (!navigator.locks || !navigator.storage?.getDirectory) return null

  /** change 接收保存、读取或清理动作，异步持有当前材料专用的浏览器锁。每块写完再更新清单，暂停或崩溃只需重做最后一个未登记块。 */
  async function change(action: 'save' | 'read' | 'clear') {
    if (active.current) return
    const ctl = new AbortController()
    active.current = ctl
    wait(true); warn('')
    try {
      await navigator.locks.request(name, { ifAvailable: true }, async lock => {
        if (!lock) throw new Error('其他标签页正在处理该附件')
        const { root, id } = await cacheRoot(name)
        ctl.signal.throwIfAborted()
        if (action === 'clear') {
          await root.removeEntry(id, { recursive: true })
          update(undefined); mark(false); return
        }
        const dir = await root.getDirectoryHandle(id, { create: action === 'save' })
        const saved = await manifest(dir, owner, name)
        if (action === 'save' && file) {
          if (saved && saved.version !== file.version) throw new Error('本机副本版本不同，请先核对后清理旧版。')
          const info = saved ?? { version: file.version, type: file.input.type, bytes: file.input.size, count: Math.ceil(file.input.size / stride), done: 0 }
          if (!saved) { await put(dir, 'index', await seal(owner.key, name, info)); update(info) }
          for (let i = info.done; i < info.count; i++) {
            ctl.signal.throwIfAborted()
            const bytes = await file.input.slice(i * stride, (i + 1) * stride).arrayBuffer()
            // 每次尝试使用新随机数。版本、工作区及块序号为认证数据，防止错拼其他原件或不同位置的密文。
            const iv = crypto.getRandomValues(new Uint8Array(12))
            const additionalData = new TextEncoder().encode(name + '/' + info.version + '/' + i)
            const cipher = await crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData }, owner.key, bytes)
            ctl.signal.throwIfAborted()
            await put(dir, String(i), new Blob([iv, cipher]))
            const next = { ...info, done: i + 1 }
            await put(dir, 'index', await seal(owner.key, name, next))
            update(next)
          }
        } else if (saved && saved.done === saved.count) {
          const parts: Blob[] = []
          for (let i = 0; i < saved.count; i++) {
            ctl.signal.throwIfAborted()
            const bytes = await (await (await dir.getFileHandle(String(i))).getFile()).arrayBuffer()
            const additionalData = new TextEncoder().encode(name + '/' + saved.version + '/' + i)
            const plain = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: bytes.slice(0, 12), additionalData }, owner.key, bytes.slice(12))
            parts.push(new Blob([plain]))
          }
          const source = new File(parts, 'media', { type: saved.type })
          if (source.size !== saved.bytes || await fileVersion(source, ctl.signal) !== saved.version) throw new Error('附件不完整，请清理后重新保存。')
          ctl.signal.throwIfAborted()
          await open(source)
        } else throw new Error('请重新选择原件以继续保存。')
      })
    } catch (e) { if (!ctl.signal.aborted) warn(errText(e, '附件处理失败，请检查空间和文件权限。')) }
    finally { active.current = null; wait(false) }
  }
  return <div className="space-y-1 text-xs">
    <p>可选本机加密附件 · 不同步、不备份。{index && ('已保存 ' + index.done + '/' + index.count + ' 块 · ' + index.version.slice(0, 10))}</p>
    {error && <p role="alert">{error}</p>}
    {working ? <button className="ui-btn ui-btn-sm" onClick={() => active.current?.abort()}>停止并保留已保存块</button> : <>
      {file && (!index || index.done < index.count) && <button className="ui-btn ui-btn-sm" onClick={() => change('save')}>{index ? '从断点续存' : '加密保存本机副本'}</button>}
      {index && index.done === index.count && <button className="ui-btn ui-btn-sm" onClick={() => change('read')}>核验并打开附件</button>}
      {(index || missing) && <button className="ui-btn ui-btn-sm" onClick={() => change('clear')}>清理本机副本</button>}
    </>}
  </div>
}
