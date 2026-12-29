/** 编辑器快捷键按平台作为一份完整偏好同步，原生编辑指令和宿主命令保留各自的上下文。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { api, IS_MAC, useLiveEvent } from './runtime'

export const platform = IS_MAC ? 'mac' : /Win/i.test(navigator.platform) ? 'windows' : 'linux'
const url = '/api/notes/settings/shortcuts?platform=' + platform
export const defaults = { save:'Mod+S', find:'Mod+F', replace:'Mod+Alt+F', search:'Mod+Shift+F', create:'Mod+Alt+N', today:'Mod+Alt+D', help:'Mod+/' }
export type KeyMap = typeof defaults
export type Action = keyof KeyMap
export const labels: Record<Action, string> = {
  save:'立即保存当前笔记', find:'篇内查找', replace:'篇内替换', search:'全库检索与替换', create:'新建笔记', today:'打开每日笔记', help:'笔记快捷键速查',
}
export const actions = Object.keys(defaults) as Action[]
const reserved = new Set(['Mod+J','Mod+K','Mod+Shift+D','Mod+Shift+E','Mod+Shift+K','Mod+Shift+S',
  ...Array.from('ABCEIUVXYZ', key => 'Mod+'+key), ...Array.from('0123', key => 'Mod+Alt+'+key)])

/** 将 chord（string，通用按键组合）转为平台显示标签，返回 string，无异常。 */
export function formatChord(chord:string):string {
  return IS_MAC ? chord.replace('Mod+','⌘').replace('Alt+','⌥').replace('Shift+','⇧') : chord.replace('Mod+','Ctrl+')
}

/** 由 e（KeyboardEvent，原生按键）得到可绑定组合或空串，避开中文组词和 AltGr，物理键位避免 Option 变为特殊字符。 */
export function chordOf(e:KeyboardEvent):string {
  if (e.isComposing || e.keyCode === 229 || e.getModifierState('AltGraph') || !(e.ctrlKey || (IS_MAC && e.metaKey))) return ''
  const key = e.code === 'Slash' ? '/' : /^(Key[A-Z]|Digit[0-9])$/.test(e.code) ? e.code.slice(-1) : e.key.toUpperCase()
  return /^[A-Z0-9/]$/.test(key) ? 'Mod+' + (e.altKey ? 'Alt+' : '') + (e.shiftKey ? 'Shift+' : '') + key : ''
}

/** 检查 map（KeyMap，待保存完整映射）是否冲突，返回中文错误或空串，不产生持久化或异常。 */
export function shortcutError(map:KeyMap):string {
  for (const action of actions) {
    const chord = map[action]
    if (reserved.has(chord)) return formatChord(chord)+' 已由工作台或编辑器占用'
    const other = actions.find(k => k !== action && map[k] === chord)
    if (other) return labels[action]+' 与 '+labels[other]+' 快捷键冲突'
  }
  return ''
}

let cachedKeys: KeyMap | null = null
let inflightKeys: Promise<KeyMap> | null = null
const keyListeners = new Set<(k: KeyMap) => void>()

function fetchSharedShortcuts(force = false): Promise<KeyMap> {
  if (inflightKeys) return inflightKeys
  if (!force && cachedKeys) return Promise.resolve(cachedKeys)
  const p = api<KeyMap>(url)
    .then((next) => {
      cachedKeys = next
      keyListeners.forEach((cb) => cb(next))
      return next
    })
    .finally(() => {
      if (inflightKeys === p) inflightKeys = null
    })
  inflightKeys = p
  return p
}

/** 无参数，返回当前映射与异步保存函数。同步刷新遇到网络错误保留当前值，用户保存错误交由弹窗显示。 */
export function useNoteShortcuts() {
  const [keys, setKeys] = useState<KeyMap>(() => cachedKeys || defaults)
  const generation = useRef(0)
  /** 无参数，无返回值。只接受最后一次发起的请求，避免同步推送反序覆盖刚修改的按键。 */
  const reload = useCallback((force = false) => {
    const gen = ++generation.current
    void fetchSharedShortcuts(force).then((next) => {
      if (generation.current === gen) setKeys(next)
    }).catch(() => {})
  }, [])
  useEffect(() => {
    keyListeners.add(setKeys)
    reload(false)
    return () => {
      keyListeners.delete(setKeys)
    }
  }, [reload])
  useLiveEvent((message) => {
    if (message.type === 'notes.changed' || message.type === 'reset') reload(true)
  })
  /** 写入 next（KeyMap 或 null，后者恢复默认），返回 Promise<void>，服务器校验及网络错误向上传递。 */
  async function save(next: KeyMap | null) {
    const result = await api<KeyMap>(url, { method: 'PUT', body: JSON.stringify(next ?? {}) })
    generation.current++
    cachedKeys = result
    keyListeners.forEach((cb) => cb(result))
    setKeys(result)
  }
  return { keys, save }
}
