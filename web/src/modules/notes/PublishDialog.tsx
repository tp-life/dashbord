import { useEffect, useState } from 'react'
import { CheckCircle2, ExternalLink, Loader2, Lock, Plus, Send, Trash2, XCircle } from 'lucide-react'
import { api } from '../../api'
import { Dialog, Field } from '../../ui/forms'
import { useShell } from '../../shell/context'
import { fmtAgo } from '../../workbench/shared'
import type { Host } from '../../types'
import { notesApi, noteTitle, type Note, type PublishFormat, type PublishResult, type PublishTarget } from './api'

const FORMAT_LABEL: Record<PublishFormat, string> = {
  md: 'Markdown (.md)',
  html: '网页 (.html)',
}

/** Publish a note to deploy hosts over SFTP; targets are remembered for one-click re-publishing. */
export function PublishDialog({ note, onClose, beforePublish }: { note: Note; onClose: () => void; beforePublish: () => Promise<void> }) {
  const { notify, confirm } = useShell()
  const [targets, setTargets] = useState<PublishTarget[] | null>(null)
  const [hosts, setHosts] = useState<Host[] | null>(null)
  const [selected, setSelected] = useState<Record<string, boolean>>({})
  const [results, setResults] = useState<Record<string, PublishResult>>({})
  const [busy, setBusy] = useState(false)
  const [adding, setAdding] = useState(false)
  const [form, setForm] = useState<{
    host_id: string
    remote_path: string
    format: PublishFormat
  }>({ host_id: '', remote_path: '~/notes/', format: note.locked ? 'html' : 'md' })
  const [formErr, setFormErr] = useState('')

  const loadTargets = async () => {
    try {
      const list = await notesApi.targets(note.id)
      setTargets(list)
      setSelected((s) => {
        const next: Record<string, boolean> = {}
        for (const t of list) next[t.id] = s[t.id] ?? !(note.locked && t.format === 'md')
        return next
      })
      if (list.length === 0) setAdding(true)
    } catch (e: any) {
      notify('读取发布目标失败：' + e.message, true)
      setTargets([])
    }
  }
  useEffect(() => {
    loadTargets()
    api<Host[]>('/api/hosts').then(
      (h) => {
        setHosts(h)
        setForm((f) => (f.host_id || !h.length ? f : { ...f, host_id: h[0].id }))
      },
      () => setHosts([]),
    )
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [note.id])

  const addTarget = async () => {
    if (!form.host_id) return setFormErr('请选择机器')
    if (!form.remote_path.trim()) return setFormErr('请填写远端路径')
    setFormErr('')
    try {
      const t = await notesApi.addTarget(note.id, form)
      setSelected((s) => ({ ...s, [t.id]: true }))
      setAdding(false)
      await loadTargets()
    } catch (e: any) {
      setFormErr(e.message)
    }
  }

  const removeTarget = (t: PublishTarget) =>
    confirm({
      title: '移除这个发布目标？',
      description: `只是不再发布到 ${t.host_name}:${t.remote_path}，已经写入远端的文件不会删除。`,
      confirmLabel: '移除',
      onConfirm: async () => {
        await notesApi.removeTarget(note.id, t.id)
        await loadTargets()
      },
    })

  const ids = (targets || []).filter((t) => selected[t.id]).map((t) => t.id)
  const publish = async () => {
    if (!ids.length) return
    setBusy(true)
    setResults({})
    try {
      await beforePublish() // flush unsaved edits so the published copy is current
      let mermaidSvgs: Record<string, string> | undefined
      if (/^```[ \t]*mermaid\b/m.test(note.content || '')) {
        const { prerenderMermaidBlocks } = await import('./diagram/mermaidEngine')
        mermaidSvgs = await prerenderMermaidBlocks(note.content || '', false)
      }
      const res = await notesApi.publish(note.id, ids, mermaidSvgs)
      setResults(Object.fromEntries(res.map((r) => [r.target_id, r])))
      const ok = res.filter((r) => r.ok).length
      if (ok === res.length) notify(`已发布「${noteTitle(note)}」到 ${ok} 个位置`)
      else notify(`发布完成：${ok} 成功，${res.length - ok} 失败`, ok === 0)
      await loadTargets()
    } catch (e: any) {
      notify('发布失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog
      title={`发布「${noteTitle(note)}」`}
      description="通过 SFTP 以登录用户身份写入「项目 · 机器」中的机器；路径以 / 结尾时自动用笔记标题作文件名。"
      onClose={onClose}
      wide
      footer={
        <>
          <button type="button" className="ui-btn mr-auto" onClick={() => notesApi.openRendered(note.id).catch((e) => notify('预览失败：' + e.message, true))}>
            <ExternalLink className="h-3.5 w-3.5" /> 预览网页版
          </button>
          <button type="button" onClick={onClose} className="ui-btn">
            关闭
          </button>
          <button type="button" onClick={publish} disabled={busy || !ids.length} className="ui-btn ui-btn-primary">
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Send className="h-3.5 w-3.5" />}
            发布到 {ids.length} 个位置
          </button>
        </>
      }
    >
      {note.locked && (
        <div className="mb-3 flex items-start gap-2 rounded-md bg-surface px-3 py-2 text-[12px] leading-relaxed text-body">
          <Lock className="mt-0.5 h-3.5 w-3.5 shrink-0 text-primary" />
          <span>这篇笔记已加密：网页版会发布成加密页面，打开时需输入同一密码，图片也一起加密嵌入；不会发布 Markdown 明文。标题在页面上仍可见。</span>
        </div>
      )}
      {targets === null ? (
        <div className="space-y-2" aria-busy="true">
          <div className="ui-skeleton h-10" />
          <div className="ui-skeleton h-10" />
        </div>
      ) : (
        targets.length > 0 && (
          <div className="overflow-hidden rounded-md border border-hairline">
            {targets.map((t, i) => {
              const r = results[t.id]
              const err = r ? r.error : t.last_error
              return (
                <label key={t.id} className={`flex cursor-pointer items-start gap-3 px-3 py-2.5 hover:bg-surface ${i ? 'border-t border-hairline-soft' : ''}`}>
                  <input type="checkbox" className="mt-1" checked={!!selected[t.id]} onChange={(e) => setSelected((s) => ({ ...s, [t.id]: e.target.checked }))} />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2 text-[13px]">
                      <span className="font-medium text-ink">{t.host_name}</span>
                      <span className="truncate font-mono text-[12px] text-body">{r?.path || t.remote_path}</span>
                      <span className="shrink-0 rounded-sm border border-hairline px-1 text-[11px] text-muted">{t.format === 'html' ? 'HTML' : 'MD'}</span>
                    </div>
                    <div className="mt-0.5 text-[12px]">
                      {r?.ok ? (
                        <span className="inline-flex items-center gap-1 text-tone-ok">
                          <CheckCircle2 className="h-3 w-3" /> 刚刚发布成功
                        </span>
                      ) : err ? (
                        <span className="inline-flex items-start gap-1 break-all text-tone-error">
                          <XCircle className="mt-0.5 h-3 w-3 shrink-0" /> {err}
                        </span>
                      ) : t.last_published_at ? (
                        <span className="text-muted">上次发布 {fmtAgo(t.last_published_at)}</span>
                      ) : (
                        <span className="text-muted-soft">还没有发布过</span>
                      )}
                    </div>
                  </div>
                  <button
                    type="button"
                    aria-label="移除发布目标"
                    className="ui-icon-btn h-7 w-7 shrink-0"
                    onClick={(e) => {
                      e.preventDefault()
                      removeTarget(t)
                    }}
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </label>
              )
            })}
          </div>
        )
      )}

      {adding ? (
        <div className="space-y-3 rounded-md border border-hairline bg-surface p-3">
          {hosts && hosts.length === 0 ? (
            <div className="text-[13px] text-muted">还没有机器。请先在「项目 · 机器」中添加一台服务器。</div>
          ) : (
            <>
              <div className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_1.4fr_auto]">
                <Field label="机器">
                  <select value={form.host_id} onChange={(e) => setForm({ ...form, host_id: e.target.value })} className="ui-select" disabled={!hosts}>
                    {!hosts && <option>加载中…</option>}
                    {hosts?.map((h) => (
                      <option key={h.id} value={h.id}>
                        {h.name}（{h.host}）
                      </option>
                    ))}
                  </select>
                </Field>
                <Field label="远端路径">
                  <input value={form.remote_path} onChange={(e) => setForm({ ...form, remote_path: e.target.value })} className="ui-input font-mono" placeholder="~/notes/ 或 /srv/www/index.html" />
                </Field>
                <Field label="格式">
                  <select
                    value={form.format}
                    onChange={(e) =>
                      setForm({
                        ...form,
                        format: e.target.value as PublishFormat,
                      })
                    }
                    className="ui-select"
                  >
                    {(Object.keys(FORMAT_LABEL) as PublishFormat[]).map((f) => (
                      <option key={f} value={f} disabled={note.locked && f === 'md'}>
                        {FORMAT_LABEL[f]}
                        {note.locked && f === 'md' ? '（加密笔记不可用）' : ''}
                      </option>
                    ))}
                  </select>
                </Field>
              </div>
              <p className="text-[12px] text-muted">「网页」会渲染成带样式的独立 HTML，可直接放到 Caddy 等静态站点目录下访问。只写入登录用户有权限的路径，不使用 sudo。</p>
              {formErr && <div className="text-[12px] text-tone-error">{formErr}</div>}
              <div className="flex justify-end gap-2">
                {targets && targets.length > 0 && (
                  <button type="button" className="ui-btn" onClick={() => setAdding(false)}>
                    取消
                  </button>
                )}
                <button type="button" className="ui-btn" onClick={addTarget} disabled={!hosts?.length}>
                  <Plus className="h-3.5 w-3.5" /> 添加目标
                </button>
              </div>
            </>
          )}
        </div>
      ) : (
        <button type="button" className="ui-btn ui-btn-ghost" onClick={() => setAdding(true)}>
          <Plus className="h-3.5 w-3.5" /> 添加发布目标
        </button>
      )}
    </Dialog>
  )
}
