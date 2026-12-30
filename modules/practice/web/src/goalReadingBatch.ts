/** 目标离线资料与资料库共用每本书的加密副本。批次只在当前页面内预览，不上传原文、文件名或下载选择。
 * 现有待交行号与正文共用一个键。预览和写入都核对原密文，不能让下载替换用户刚保存的停点。
 */
import { seal } from './localCopy'
import { newReading, readingBytes, readingPrefix, type LocalReading } from './readingCopy'
import type { Item, Shelf } from './materials'
import type { StudyIdentity } from './studyWorkspace'

export type Selection = { loading?: boolean; item: Item; original?: LocalReading; lines: string[]; from: number; to: number }
type Replacement = { name: string; cipher: string; before: string | null }
export type Preview = { files: Replacement[]; total: number; count: number }

/** excerpt 接收当前输入及原始行号范围，返回待保存纯文本。空白行仍占原行号，非法范围返回空字符串。 */
export function excerpt({ lines, from, to }: Selection): string {
  if (!Number.isInteger(from) || !Number.isInteger(to) || from < 1 || from > to || to > lines.length) return ''
  return lines.slice(from - 1, to).join('\n')
}

/** verifyMaterials 接收当前目标号、服务端目录和预览使用的资料，确认全部仍在目标范围且版本未变化。失效时拒绝整批写入。 */
export function verifyMaterials(goal: string, shelf: Shelf, rows: Selection[]) {
  const live = new Map(shelf.items.map(item => [item.material,item]))
  const nodes = new Set(shelf.targets.filter(target => target.goal === goal).map(target => target.node || ''))
  for (const { item } of rows) {
    const current = live.get(item.material)
    if (!current || current.status !== 'active' || current.heads.join() !== item.heads.join() ||
      !current.value.links.some(link => link.goal === goal && nodes.has(link.node || ''))) {
      throw new Error('「' + item.value.title + '」的版本或目标关联已变化，请核对书目后重新选择。')
    }
  }
}

/** projectedBytes 接收当前工作区键前缀和预览中的替换项，返回写后阅读副本总字节数。存储禁用、重复项或旧版变化时抛错。 */
function projectedBytes(prefix: string, files: Replacement[]) {
  const names = new Set<string>()
  let bytes = 0
  for (const file of files) {
    if (!file.name.startsWith(prefix) || names.has(file.name) || localStorage.getItem(file.name) !== file.before) {
      throw new Error('本机选段或待交位置已变化，请取消勾选后重新核对。')
    }
    names.add(file.name)
    bytes += readingBytes(file)
  }
  // 限额覆盖本工作区全部阅读副本。多个目标引用同一本资料只占一份，无法解密的记录也占空间。
  for (const name of Object.keys(localStorage)) {
    if (name.startsWith(prefix) && !names.has(name)) bytes += readingBytes({ name, cipher: localStorage.getItem(name) ?? '' })
  }
  return bytes
}

/** prepareReadings 接收已解锁身份及用户勾选的范围，异步生成实际密文和空间预览。无写入，无法加密或存在未交停点时整批停止。 */
export async function prepareReadings(owner: StudyIdentity, rows: Selection[]): Promise<Preview> {
  const prefix = readingPrefix(owner)
  const files: Replacement[] = []
  for (const row of rows) {
    const text = excerpt(row)
    if (row.loading || !text.trim() || row.original?.book.pending.length) throw new Error('请检查选段范围并先处理待交阅读位置。')
    const name = prefix + row.item.material
    const book = newReading(row.item, { text, from: row.from, at: Date.now() })
    files.push({ name, cipher: await seal(owner.key, name, book), before: row.original?.cipher ?? null })
  }
  return { files, total: projectedBytes(prefix, files), count: files.length }
}

/** commitReadings 接收身份、预览密文、总上限（KiB）及有效性回调，异步确认选段。身份、配额或旧版变化时拒绝写入。
 * localStorage 无跨键事务。锁内同步写入，先缩小再扩容，失败后逆序恢复仍为本次密文的键，绝不覆盖别页新写入的停点。
 */
export async function commitReadings(owner: StudyIdentity, preview: Preview, limit: number, active: () => boolean) {
  const prefix = readingPrefix(owner)
  /** apply 无参数，锁内复查全部基线再落盘，无返回值。空间不足时报告是否成功恢复，保留预览供本人核对。 */
  function apply() {
    if (!active()) throw new Error('工作区或下载范围已变化。')
    const total = projectedBytes(prefix, preview.files)
    if (total > limit * 1024) throw new Error('阅读资料总占用超过上限，请重新预览或调整范围。')
    const completed: Replacement[] = []
    const ordered = [...preview.files].sort((a,b) => (a.cipher.length - (a.before?.length ?? 0)) - (b.cipher.length - (b.before?.length ?? 0)))
    try {
      for (const file of ordered) {
        if (localStorage.getItem(file.name) !== file.before) throw new Error('资料已变化')
        localStorage.setItem(file.name, file.cipher)
        completed.push(file)
      }
    } catch {
      let restored = true
      for (const file of completed.reverse()) {
        try {
          if (localStorage.getItem(file.name) !== file.cipher) { restored = false; continue }
          if (file.before === null) localStorage.removeItem(file.name)
          else localStorage.setItem(file.name, file.before)
        } catch { restored = false }
      }
      throw new Error(restored ? '本机写入失败，本次更改已撤销。请检查剩余空间及选段版本。' : '部分副本已变化，未能全部回退。请核对本机选段和待交位置。')
    }
  }
  // 与单份选段和停点提交共用锁。未实现 Web Locks 的浏览器仍执行逐键密文比较，无法保证跨窗口互斥。
  return navigator.locks ? navigator.locks.request(prefix, apply) : apply()
}
