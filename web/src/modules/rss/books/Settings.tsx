import { useCallback, useEffect, useState } from 'react'
import { ChevronDown, ChevronRight, Cloud, CloudOff, Download, HardDrive, Loader2, RefreshCw } from 'lucide-react'
import { useShell } from '../../../shell/context'
import { Field, Switch } from '../../../ui/forms'
import { Card, Pill } from '../../../ui/kit'
import { booksApi, type BookFilesOverview, type BooksLocalSettings } from './api'

const mb = (n: number) => (n >= 1 << 30 ? `${(n / (1 << 30)).toFixed(2)} GB` : n >= 1048576 ? `${(n / 1048576).toFixed(1)} MB` : `${Math.max(1, Math.round(n / 1024))} KB`)

/** 设置中心 › 阅读 › 书架 (this device only: watched library folder, file upload). */
export function BooksSettingsCard() {
  const { notify } = useShell()
  const [s, setS] = useState<BooksLocalSettings | null>(null)
  const [busy, setBusy] = useState('')
  useEffect(() => {
    booksApi.settings().then(setS, () => {})
  }, [])
  if (!s) return null
  const save = async (next: BooksLocalSettings, msg = '已保存书架设置') => {
    setBusy('save')
    try {
      setS(await booksApi.saveSettings(next))
      notify(msg)
      return true
    } catch (e: any) {
      notify('保存失败：' + e.message, true)
      return false
    } finally {
      setBusy('')
    }
  }
  return (
    <Card title="书架（仅本机）">
      <div className="space-y-4">
        <Field
          label="本机书库目录"
          hint={
            s.watch_allowed === false
              ? '服务器模式下不能监听服务器上的目录。'
              : '目录里的 EPUB / PDF 会自动加入书架（原地读取，不复制；支持 ~/ 开头的路径）。目录路径只保存在本机，不会同步。'
          }
        >
          <div className="flex flex-wrap gap-2">
            <input
              className="ui-input min-w-[200px] flex-1 font-mono"
              placeholder="例如 ~/Books"
              disabled={s.watch_allowed === false}
              value={s.watch_dir}
              onChange={(e) => setS({ ...s, watch_dir: e.target.value })}
            />
            <button type="button" className="ui-btn" disabled={!!busy || s.watch_allowed === false} onClick={() => save(s)}>
              保存
            </button>
            <button
              type="button"
              className="ui-btn"
              disabled={!!busy || !s.watch_dir || s.watch_allowed === false}
              onClick={async () => {
                setBusy('scan')
                try {
                  const r = await booksApi.scan()
                  notify(r.added ? `新加入 ${r.added} 本书` : '没有发现新书')
                } catch (e: any) {
                  notify('扫描失败：' + e.message, true)
                } finally {
                  setBusy('')
                }
              }}
            >
              {busy === 'scan' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />} 立即扫描
            </button>
          </div>
        </Field>
        <div className="flex items-start justify-between gap-4">
          <div>
            <div className="text-[13px] text-ink">上传书籍文件到同步存储</div>
            <div className="mt-0.5 text-[12px] leading-relaxed text-muted">
              开启「书架」同步后，本机的书会加密上传到同步存储的独立目录，其他设备可以在「同步」设置里手动下载。超过单本上限、或会让存储用量超过配额 90% 的文件会跳过。
            </div>
          </div>
          <Switch label="上传书籍文件" checked={s.upload_files} busy={busy === 'save'} onChange={(v) => save({ ...s, upload_files: v }, v ? '已开启书籍文件上传' : '已关闭书籍文件上传')} />
        </div>
        <Field label="单本上传上限（MB）" hint="更大的书只在本机阅读，不上传。">
          <div className="flex gap-2">
            <input type="number" min={1} max={1024} className="ui-input w-32" value={s.max_upload_mb} onChange={(e) => setS({ ...s, max_upload_mb: Number(e.target.value) })} />
            <button type="button" className="ui-btn" disabled={!!busy} onClick={() => save(s)}>
              保存
            </button>
          </div>
        </Field>
      </div>
    </Card>
  )
}

/** 同步设置 › 书架 row: what is in the books folder of the sync store, with manual downloads. */
export function BookFilesOverviewPanel() {
  const { notify } = useShell()
  const [open, setOpen] = useState(false)
  const [o, setO] = useState<BookFilesOverview | null>(null)
  const [picked, setPicked] = useState<Set<string>>(new Set())
  const [busy, setBusy] = useState(false)
  const [progress, setProgress] = useState('')
  const load = useCallback(() => booksApi.files().then(setO, () => {}), [])
  useEffect(() => {
    void load()
  }, [load])
  if (!o) return null
  const remote = o.files.filter((f) => f.state === 'remote')
  const download = async () => {
    const ids = remote.filter((f) => picked.has(f.id))
    setBusy(true)
    let ok = 0
    for (const [i, f] of ids.entries()) {
      setProgress(`${i + 1}/${ids.length} ${f.title}`)
      try {
        await booksApi.download(f.id)
        ok++
      } catch (e: any) {
        notify(`《${f.title}》下载失败：${e.message}`, true)
      }
    }
    setBusy(false)
    setProgress('')
    setPicked(new Set())
    if (ok) notify(`已下载 ${ok} 本书到本机`)
    void load()
  }
  return (
    <div className="mt-2 rounded-md border border-hairline bg-surface/60 px-3 py-2 text-[12px]">
      <button type="button" className="flex w-full items-center gap-2 text-left" onClick={() => setOpen((x) => !x)}>
        {open ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
        <span className="font-medium text-ink">书籍文件</span>
        <span className="text-muted">
          本机 {o.local} 本（{mb(o.local_bytes)}） · 同步存储 {o.uploaded} 本（{mb(o.remote_bytes)}）
          {o.remote_only ? ` · 可下载 ${o.remote_only} 本` : ''}
          {o.missing ? ` · ${o.missing} 本只在其他设备` : ''}
        </span>
        {!o.upload_enabled && <Pill tone="neutral">本机未开启上传</Pill>}
        {o.channel_error && <Pill tone="warn">{o.channel_error}</Pill>}
      </button>
      {open && (
        <div className="mt-2 space-y-2">
          {o.files.length === 0 ? (
            <p className="text-muted">书架上还没有书。</p>
          ) : (
            <ul className="max-h-64 divide-y divide-hairline-soft overflow-y-auto rounded border border-hairline-soft bg-canvas">
              {o.files.map((f) => (
                <li key={f.id} className="flex items-center gap-2 px-2 py-1.5">
                  <input
                    type="checkbox"
                    aria-label={`选择《${f.title}》`}
                    disabled={f.state !== 'remote' || busy}
                    checked={picked.has(f.id)}
                    onChange={(e) =>
                      setPicked((p) => {
                        const n = new Set(p)
                        if (e.target.checked) n.add(f.id)
                        else n.delete(f.id)
                        return n
                      })
                    }
                  />
                  {f.state === 'local' ? <HardDrive className="h-3.5 w-3.5 text-tone-success" /> : f.state === 'remote' ? <Cloud className="h-3.5 w-3.5 text-tone-info" /> : <CloudOff className="h-3.5 w-3.5 text-muted-soft" />}
                  <span className="min-w-0 flex-1 truncate text-body" title={f.title}>
                    {f.title}
                  </span>
                  <span className="shrink-0 text-muted-soft">
                    {f.format.toUpperCase()} · {mb(f.size)}
                  </span>
                  <span className="w-28 shrink-0 text-right text-muted">
                    {f.state === 'local' ? (f.uploaded ? '本机 · 已上传' : f.quota_skipped ? '本机 · 超配额未传' : '仅本机') : f.state === 'remote' ? '仅云端' : `在 ${f.origin_device || '其他设备'}`}
                  </span>
                </li>
              ))}
            </ul>
          )}
          {remote.length > 0 && (
            <div className="flex flex-wrap items-center gap-2">
              <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => setPicked(picked.size === remote.length ? new Set() : new Set(remote.map((f) => f.id)))}>
                {picked.size === remote.length ? '取消全选' : '全选云端'}
              </button>
              <button type="button" className="ui-btn ui-btn-sm ui-btn-primary" disabled={busy || picked.size === 0} onClick={download}>
                {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />} 下载所选到本机
              </button>
              {progress && <span className="truncate text-muted">{progress}</span>}
            </div>
          )}
          <p className="text-[11px] text-muted-soft">书籍文件不会自动下载；进度、划线和笔记不依赖文件，打开书前下载即可。</p>
        </div>
      )}
    </div>
  )
}
