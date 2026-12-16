import { useEffect, useState } from 'react'
import { useShell } from '../../shell/context'
import { useLiveEvent } from '../../shell/live'
import {
  collectApi,
  collectLookup,
  EDIT_COLLECT_EVENT,
  matchHotkey,
  parseNewHash,
  takeSharedFiles,
  QUICK_COLLECT_EVENT,
  type QuickCollectRequest,
} from './api'
import { ItemDrawer, QuickCollectDialog } from './CollectUI'

/**
 * Global collect host: hotkey, quick collect dialog, item drawer and the
 * "#collect/new?…" handoff used by the bookmarklet and the PWA share target.
 */
export function CollectHost() {
  const [quick, setQuick] = useState<QuickCollectRequest | null>(null)
  const [editing, setEditing] = useState<string | null>(null)
  const [hotkey, setHotkey] = useState('mod+shift+s')
  const { notify } = useShell()

  useEffect(() => {
    const load = () => collectApi.settings().then((r) => setHotkey(r.settings.hotkey || ''), () => {})
    load()
    window.addEventListener('dashbord:collect-settings', load)
    return () => window.removeEventListener('dashbord:collect-settings', load)
  }, [])

  useEffect(() => {
    const onQuick = (e: Event) => setQuick((e as CustomEvent<QuickCollectRequest>).detail || {})
    const onEdit = (e: Event) => setEditing((e as CustomEvent<string>).detail)
    window.addEventListener(QUICK_COLLECT_EVENT, onQuick)
    window.addEventListener(EDIT_COLLECT_EVENT, onEdit)
    return () => {
      window.removeEventListener(QUICK_COLLECT_EVENT, onQuick)
      window.removeEventListener(EDIT_COLLECT_EVENT, onEdit)
    }
  }, [])

  useEffect(() => {
    if (!hotkey) return
    const onKey = (e: KeyboardEvent) => {
      if (!matchHotkey(e, hotkey)) return
      // Text fields keep their own shortcut (e.g. strikethrough in the notes source editor).
      const t = e.target as HTMLElement | null
      if (t?.closest('textarea,[contenteditable="true"],.ProseMirror')) return
      e.preventDefault()
      const sel = String(window.getSelection?.() || '').trim()
      setQuick(sel ? { text: sel } : {})
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [hotkey])

  // Bookmarklet / share target handoff.
  useEffect(() => {
    const check = () => {
      const req = parseNewHash(window.location.hash)
      if (!req) return
      history.replaceState(null, '', window.location.pathname + window.location.search + '#collect')
      if (!req.shareStamp) {
        setQuick(req)
        return
      }
      takeSharedFiles(req.shareStamp).then(async (files) => {
        if (files.length <= 1) {
          setQuick({ ...req, files })
          return
        }
        // Several shared files: collect each directly, then open the list.
        let ok = 0
        for (const f of files) {
          try {
            const r = await collectApi.upload(f)
            const note = req.text && !/^https?:\/\/\S+$/.test(req.text.trim()) ? [...req.text].slice(0, 500).join('') : ''
            await collectApi.create({ kind: r.kind, file_sha256: r.blob.sha256, title: f.name, url: req.url, note, source: 'share', allow_dup: true })
            ok++
          } catch (e: any) {
            notify(`${f.name}：${e.message}`, true)
          }
        }
        if (ok) notify(`已收藏 ${ok} 个文件`)
      }, () => setQuick(req))
    }
    check()
    window.addEventListener('hashchange', check)
    return () => window.removeEventListener('hashchange', check)
  }, [])

  useLiveEvent((m) => {
    if (m.type === 'collect.changed' || m.type === 'reset') collectLookup.invalidate()
  })

  return (
    <>
      {quick && (
        <QuickCollectDialog
          req={quick}
          onClose={(saved) => {
            const popup = quick.popup
            setQuick(null)
            if (popup && saved) setTimeout(() => window.close(), 600)
          }}
        />
      )}
      {editing && <ItemDrawer key={editing} id={editing} onClose={() => setEditing(null)} />}
    </>
  )
}


export { CollectButton, CollectedMark } from './Button'
