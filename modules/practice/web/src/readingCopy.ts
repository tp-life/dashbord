/** 本机阅读副本只含用户主动提供并选择的输入范围。设备副本可重建，不随阅读进度上传、同步或备份。
 * 用户另行选择的正文按摘录、导师提问各自的许可提交，不能用本机下载授权替代。
 * 未确认停点与选段一起原子写入。清理正文时必须保留待交部分，确认后的行号沿用学习资料的正式修订。
 */
import type { Item, Source } from './materials'
import { seal, unseal } from './localCopy'
import type { StudyIdentity } from './studyWorkspace'
import { newID } from './shared'

export type TextRange = { from: number; text: string; at: number }
type Mark = { id: string; line: number }
export type Reading = {
  material: string; title: string; source: Source; parents: string[]; goals: string[]
  // 只用于断网时按目标查找本机选段。与停点父版本分开记录，更新书目关联不能替待交行号改写基线。
  linkHeads?: string[]
  // 下载选段时核对的修订只随本机加密副本保留。普通阅读行号更新会替换父版本，不能让已确认的专注位置随之失效。
  editionRevision?: string
  range?: TextRange; suspended?: boolean; confirmed?: number; prior?: string; pending: Mark[]; rejected?: string
}
export type LocalReading = { name: string; cipher: string; book: Reading }

/** readingPrefix 接收解锁的工作区，返回用途隔离的存储前缀，无持久化副作用。 */
export function readingPrefix(owner: StudyIdentity) { return 'practice.reading.v1.' + owner.scope + '.' }

/** sameEdition 接收本机副本和资料当前视图，按来源、版本与定位逐项核对，进度或标签变化不等同于换版，未知状态返回假。 */
export function sameEdition(book: Pick<Reading, 'material' | 'source'>, item?: Item) {
  return item?.material === book.material && item.status === 'active' &&
    (Object.keys({ ...book.source, ...item.value.source }) as (keyof Source)[]).every(k => book.source[k] === item.value.source[k])
}

/** savedLine 接收资料条目，返回阅读器可识别的行号。手填页码与媒体停点不推断为输入行号，无错误。 */
export function savedLine(item: Item) {
  const match = /^输入第 ([1-9][0-9]{0,5}) 行$/.exec(item.value.progress.resume)
  return match ? Number(match[1]) : undefined
}

/** newReading 接收有效资料和选定文本，生成无待交操作的本机副本。不会复制历史、卡片正文或未选中的行。 */
export function newReading(item: Item, range: TextRange): Reading {
  return { material: item.material, title: item.value.title, parents: item.heads, goals: [...new Set(item.value.links.map(l => l.goal))],
    source: item.value.source, range, confirmed: savedLine(item), prior: item.value.progress.resume, pending: [] }
}

/** appendLine 接收当前副本和行号，返回附加新操作后的副本。连续保存依据数组先后，不依赖本机时间；同一待交行不重复排队。 */
export function appendLine(book: Reading, line: number): Reading {
  const range = book.range
  if (!range || book.rejected || !Number.isSafeInteger(line) || line < range.from || line >= range.from + range.text.split('\n').length) {
    throw new Error('请核对下载范围和此前的待交位置。')
  }
  if (book.pending.at(-1)?.line === line) return book
  return { ...book, pending: [...book.pending, { id: newID(), line }] }
}

/** readLocal 接收当前身份，异步返回本工作区的副本与不可解密数量。损坏项可能包含未交位置，不能覆盖、展示或静默删除。 */
export async function readLocal(owner: StudyIdentity) {
  const prefix = readingPrefix(owner)
  const files: LocalReading[] = []
  let broken = 0
  for (const name of Object.keys(localStorage)) {
    if (!name.startsWith(prefix)) continue
    const cipher = localStorage.getItem(name)
    if (!cipher) continue
    try {
      const book = await unseal<Reading>(owner.key, name, cipher)
      if (!book.material || name !== prefix + book.material || !book.parents.length || !Array.isArray(book.pending) ||
        !book.source || !book.title || book.range && (!book.range.from || !book.range.text)) throw new Error('副本不完整')
      // 老副本在解密后沿用已确认的父修订，下一次正常保存时一并落盘，不额外抢占多标签页写入。
      book.editionRevision ??= book.parents[0]
      files.push({ name, cipher, book })
    } catch { broken++ }
  }
  files.sort((a,b) => (b.book.range?.at ?? 0) - (a.book.range?.at ?? 0))
  return { files, broken }
}

/** readingBytes 接收一个存储键及密文，按每字符两个字节估计当前占用，不假设浏览器配额。 */
export function readingBytes(file: Pick<LocalReading,'name' | 'cipher'>) {
  return (file.name.length + file.cipher.length) * 2
}

/** commitReading 接收工作区、原密文、下一版副本、有效性检查和可选总量上限，异步返回写入结果。
 * 同工作区共用短锁。加密在锁外执行，持锁时核对基线及总量，避免多个标签互相覆盖或分别占满额度。
 */
export async function commitReading(owner: StudyIdentity, previous: LocalReading | undefined, book: Reading, active: () => boolean, limit?: number) {
  const prefix = readingPrefix(owner)
  const name = prefix + book.material
  const cipher = book.range || book.pending.length ? await seal(owner.key, name, book) : ''
  /** apply 无参数，原子提交单条密文。身份撤销、并发变化、容量不足时抛错，不先删除旧副本。 */
  function apply() {
    if (!active() || localStorage.getItem(name) !== (previous?.cipher ?? null)) throw new Error('副本或身份已变化，请重新核对。')
    if (!cipher) { localStorage.removeItem(name); return }
    if (limit) {
      let bytes = readingBytes({ name, cipher })
      for (const key of Object.keys(localStorage)) {
        if (key.startsWith(prefix) && key !== name) bytes += readingBytes({ name: key, cipher: localStorage.getItem(key) ?? '' })
      }
      if (bytes > limit * 1024) throw new Error('预计共占用 ' + Math.ceil(bytes / 1024) + ' KiB，请减少行数或调高上限。')
    }
    try { localStorage.setItem(name, cipher) }
    catch { throw new Error('无法写入，请检查本机空间和存储权限。旧副本已保留。') }
  }
  return navigator.locks ? navigator.locks.request(prefix, apply) : apply()
}
