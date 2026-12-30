/** 专注制卡的加密恢复副本。只存手写问答、出处和提交身份，不复制选段正文、目录历史或账号密钥。
 * 草稿及待确认请求仅在本机恢复，不随下载清理、同步或备份。正式成果沿用学习模块的卡片和资料修订。
 */
import { seal, unseal } from './localCopy'
import type { CardFields } from './MaterialCard'
import type { Item, Source } from './materials'
import type { Reading } from './readingCopy'
import type { StudyIdentity } from './studyWorkspace'
import { newID } from './shared'

// 同一窗口切回列表时浏览器不会派发存储事件，异步保存完成后只通知重读，不广播任何卡面或身份。
export const cardDraftEvent = 'practice:reading-card-changed'
export type ReadingCard = CardFields & {
  id: string; material: string; parents: string[]; source: Source; title: string; line: number
  request?: string
}
export type CardCopy = { draft: ReadingCard; cipher: string | null }

/** startCard 接收本机书目 book、所选行 line 和可选同版目录项 live，返回空答案的独立草稿。不会读取或截取原文。 */
export function startCard(book: Reading, line: number, live?: Item): CardCopy {
  return { cipher: null, draft: {
    id: newID(), material: book.material, source: book.source, parents: live?.heads ?? book.parents,
    title: live?.value.title ?? book.title, line, deck: 'default', tags: '', back: '',
    front: '如何用自己的话解释第 ' + line + ' 行的内容？',
  } }
}

/** cardPrefix 接收解锁身份 owner，返回本用途专属的工作区前缀，无存储操作。 */
export function cardPrefix(owner: StudyIdentity) { return 'practice.reading-card.v1.' + owner.scope + '.' }

/** loadCards 接收工作区身份 owner，异步返回可编辑副本与损坏数。无法解锁的内容不覆盖或删除，存储不可读时抛错。 */
export async function loadCards(owner: StudyIdentity) {
  const prefix = cardPrefix(owner)
  const copies: CardCopy[] = []
  let broken = 0
  for (const name of Object.keys(localStorage)) {
    if (!name.startsWith(prefix)) continue
    const cipher = localStorage.getItem(name)
    if (!cipher) continue
    try {
      const draft = await unseal<ReadingCard>(owner.key, name, cipher)
      if (prefix + draft.id !== name || !draft.material || !draft.source || !draft.parents?.length ||
        !Number.isSafeInteger(draft.line) || draft.line < 1 || ![draft.front, draft.back, draft.deck, draft.tags, draft.title].every(v => typeof v === 'string')) {
        throw new Error('制卡草稿不完整')
      }
      copies.push({ draft, cipher })
    } catch { broken++ }
  }
  return { copies, broken }
}

/** writeCard 接收工作区 owner、当前版本 copy 和可选的新内容 draft，返回新密文或删除后的空值。
 * 短锁内比较上一次读取的原密文，避免旧标签覆盖更新、迟到的回执误删新稿。锁外加密，容量不足或并发冲突时保留已存内容并抛错。
 */
export async function writeCard(owner: StudyIdentity, copy: CardCopy, draft?: ReadingCard) {
  const name = cardPrefix(owner) + copy.draft.id
  if (draft && draft.id !== copy.draft.id) throw new Error('制卡草稿编号不匹配')
  const cipher = draft ? await seal(owner.key, name, draft) : null
  /** commit 无参数，同步检查基线再写入单条密文，无返回值。失败时不尝试清除其他草稿或下载。 */
  function commit() {
    if (localStorage.getItem(name) !== copy.cipher) throw new Error('其他页面已更改或处理此草稿，请先保留输入，再重新打开核对。')
    if (cipher === null) localStorage.removeItem(name)
    else localStorage.setItem(name, cipher)
  }
  if (navigator.locks) await navigator.locks.request(name, commit)
  else commit()
  window.dispatchEvent(new Event(cardDraftEvent))
  return cipher
}
