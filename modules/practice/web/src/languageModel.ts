/** 英语练习只同步确认后的文字。对照、句型提示与试听均在页面生成，识别差异不能当作发音分数。 */
import { useEffect, useRef, useState } from 'react'
import { api } from './runtime'
import { newID, errText } from './shared'
import { lockEvent } from './studyWorkspace'

export const languagePath = '/api/practice/language'
export const modes = { dictation: '听写', shadow: '跟读', writing: '换语境造句', dialogue: '场景对话' }
export type Mode = keyof typeof modes
export type Word = { word: string; sentence: string; source: string; meaning: string; structure?: string }
export type Draft = { kind: 'word' } & Word | { kind: Mode | 'archive'; root: string; answer?: string; review?: string; scene?: string; assisted?: boolean }
export type Entry = Draft & { id: string; root: string; at: number }
export type Term = Entry & Word & { kind: 'word' }
export type Book = { scope: string; rows: Entry[] | null }

/** useLanguageSave 接收工作区与确认回调，返回写入、等待和错误状态。重试复用操作号，切换词条或卸载时忽略旧回包。 */
export function useLanguageSave(scope: string, saved: (e: Entry) => void) {
  const pending = useRef<{ key: string; id: string } | undefined>(undefined)
  const active = useRef<AbortController | undefined>(undefined)
  const [busy, wait] = useState(false)
  const [error, warn] = useState('')
  useEffect(() => () => active.current?.abort(), [scope])
  /** save 接收当前词条或一次作答，返回异步提交任务。身份过期立即锁定，其他失败保留草稿供本人核对。 */
  async function save(d: Draft) {
    if (active.current || !scope) return
    const key = JSON.stringify([scope,d])
    if (pending.current?.key !== key) pending.current = { key, id: newID() }
    const { id } = pending.current
    const controller = active.current = new AbortController()
    wait(true); warn('')
    try {
      const entry = await api<Entry>(languagePath, { method: 'POST', signal: controller.signal, headers: { 'X-Practice-Scope': scope },
        body: JSON.stringify({ ...d, id, root: d.kind === 'word' ? id : d.root }) })
      if (controller.signal.aborted) return
      pending.current = undefined
      saved(entry)
    } catch (e) {
      if (controller.signal.aborted) return
      if ([401,403].includes((e as {status:number}).status)) window.dispatchEvent(new Event(lockEvent))
      else warn(errText(e,'保存未确认，请保留内容重试。'))
    } finally { if (active.current === controller) { active.current = undefined; wait(false) } }
  }
  return { busy, error, save }
}

/** tokens 接收文本，返回保留连字符和撇号的英文词序列。与服务端取词边界保持一致，无匹配返回空数组。 */
export function tokens(text: string): string[] {
  return text.match(/[A-Za-z]+(?:['’-][A-Za-z]+)*/g) || []
}

/** compareLine 接收原句和手填或校对后的文字，返回最先需要核对的词位。保留数字，不把漏词后的全部内容判错。 */
export function compareLine(sentence: string, answer: string) {
  const words = (text: string) => text.toLowerCase().replaceAll('’',"'").match(/[a-z0-9]+(?:['-][a-z0-9]+)*/g) || []
  const a = words(sentence), b = words(answer)
  let i = 0
  while (i < a.length && a[i] === b[i]) i++
  return i === a.length && i === b.length ? '单词和数字顺序一致，大小写及句末标点另行核对。'
    : '先核对第 ' + (i+1) + ' 词 · 原句 ' + (a[i] || '已结束') + '，你的文字 ' + (b[i] || '缺词')
}

/** writingHints 接收练习文本，返回可逐项核实的基础语法提示。不自动改写专业名词，不推断表达合格。 */
export function writingHints(text: string): string[] {
  const notes: string[] = []
  if (/^[a-z]/.test(text)) notes.push('句首通常大写，请核对是否为专有名称。')
  if (!/[.?!]["']?$/.test(text.trim())) notes.push('完整陈述或问题需要句末标点。')
  if (/\b(\w+)\s+\1\b/i.test(text)) notes.push('发现连续重复的词，请检查是否需要删去一次。')
  if (/\b(he|she|it) (are|have|do)\b|\b(we|they|you) (is|has|does)\b|\bi (is|are|has)\b/i.test(text)) notes.push('请核对主谓一致，例如 it has、they have、I am。')
  if (/\b(can|should|must|will) (to |is\b|has\b|does\b)/i.test(text)) notes.push('情态动词后通常用动词原形，例如 can be、must have。')
  return notes
}

/** gloss 为随附技术短文提供双语释义、构词或读音提示。未收录的词留给本人填写，不从外站查询原句。 */
export const gloss: Record<string,[string,string]> = {
  cache: ['缓存 · a fast store for frequently used data', '与 cash 同音。注意词尾的 /ʃ/。'],
  reusable: ['可复用的 · able to be used again', 're- 再次 + use 使用 + -able 可以……的'],
  unreliable: ['不可靠的 · not consistently dependable', 'un- 否定 + rely 依靠 + -able，重音在第二音节。'],
  carefully: ['仔细地 · with close attention', 'care + -ful + -ly，从名词变为形容词再变为副词。'],
  failures: ['故障 · instances of something not working', 'fail + -ure + -s，注意复数词尾。'],
  frequently: ['频繁地 · often', 'frequent + -ly，副词修饰动作。'],
  temporary: ['临时的 · lasting for a limited time', '常见搭配 temporary storage，重读首音节。'],
}
