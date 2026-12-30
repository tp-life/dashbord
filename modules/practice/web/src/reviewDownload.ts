/** 用户主动下载的一批复习卡。卡面和答案只作为此设备的加密缓存，不进同步、快照或备份；评分沿用独立回执队列。 */
import { practiceApi, type CardUnit } from './api'
import { seal, unseal } from './localCopy'
import type { StudyIdentity } from './studyWorkspace'

export type DownloadUnit = Pick<CardUnit, 'cloze'> & { version: string; card: Pick<CardUnit['card'], 'id' | 'front' | 'back'> }
export type DeckCopy = { units: DownloadUnit[]; offset: number; downloaded: number }

/** deckName 接收工作区标识，返回仅包含用途和范围的缓存键。与评分、撤销、重练的操作号完全分离。 */
export function deckName(scope: string) {
  return 'practice.deck.v1.' + scope
}

/** loadDeck 接收当前设备身份，返回已下载的独立卡片单元。校验失败留存原密文，由下载页提供清理。 */
export async function loadDeck(owner: StudyIdentity) {
  const name = deckName(owner.scope)
  const value = localStorage.getItem(name)
  if (!value) return
  const deck = await unseal<DeckCopy>(owner.key, name, value)
  if (!Number.isSafeInteger(deck.offset) || !deck.units.every(u => u.version && u.card.id && typeof u.card.front === 'string')) {
    throw new Error('卡片副本无法识别，请联网重新下载')
  }
  return deck
}

/** downloadDeck 接收本机身份、单元数和有效性检查，异步返回下载数量。只允许已经派发且有版本的卡，排除面试、原文链接和排期。 */
export async function downloadDeck(owner: StudyIdentity, count: number, active: () => boolean) {
  const name = deckName(owner.scope)
  const before = localStorage.getItem(name)
  const response = await practiceApi.reviewQueue()
  if (response.access?.scope !== owner.scope) throw new Error('请重新核对原工作区')
  if (response.progress.window.paused) throw new Error('复习休假中，暂不下载新卡')
  const units: DownloadUnit[] = []
  for (const { card, version, cloze } of response.cards) {
    if (!version || card.source_kind === 'interview' || card.status !== 'active') continue
    units.push({ version, cloze, card: { id: card.id, front: card.front, back: card.back } })
    if (units.length >= count) break
  }
  if (!units.length) throw new Error('当前没有可下载的复习卡，原下载保持不变。')
  const downloaded = Date.now()
  const value = await seal(owner.key, name, { units, downloaded, offset: response.server_time * 1000 - downloaded })
  // 为待交评分保留空间。单次写入替换整批，版本核对和写入间不再等待其他异步任务。
  if (value.length * 2 > 512 * 1024) throw new Error('卡片超过 512 KiB，请减少下载数量')
  if (!active() || localStorage.getItem(name) !== before) throw new Error('页面或下载内容已发生变化，请重新核对')
  localStorage.setItem(name, value)
  return units.length
}

/** acknowledgeCard 接收已确认的卡号、挖空序号及版本，从原设备下载中移除对应单元。重发时重复执行安全，不能删除后来下载的新卡面。 */
export async function acknowledgeCard(owner: StudyIdentity, card: string, cloze: number, version: string) {
  const name = deckName(owner.scope)
  /** prune 无参数，在标签间串行核对密文，仅修改收到回执时的版本。返回异步完成信号，存储错误交给调用方。 */
  async function prune() {
    const before = localStorage.getItem(name)
    if (!before) return
    const deck = await unseal<DeckCopy>(owner.key, name, before)
    const units = deck.units.filter(u => u.card.id !== card || u.cloze !== cloze || u.version !== version)
    if (units.length === deck.units.length) return
    const value = units.length ? await seal(owner.key, name, { ...deck, units }) : ''
    if (localStorage.getItem(name) !== before) return
    if (value) localStorage.setItem(name, value)
    else localStorage.removeItem(name)
  }
  return navigator.locks ? navigator.locks.request(name, prune) : prune()
}
