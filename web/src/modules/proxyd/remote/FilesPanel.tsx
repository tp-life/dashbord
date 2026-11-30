import { useEffect, useRef, useState } from 'react'
import { ArrowUp, ChevronRight, Download, File, Folder, FolderOpen, KeyRound, Loader2, RefreshCw, Upload, X } from 'lucide-react'
import { api, formatBytes } from '../../../api'
import { useShell } from '../../../shell/context'
import { Card, EmptyState, Notice } from '../../../ui/kit'
import { BASE } from '../shared'
import type { RemoteCtx } from './RemoteAccessPage'
import { formatTime, type FileEntry } from './types'

const join = (dir: string, name: string) => (!dir || dir === '.' ? name : dir === '/' ? `/${name}` : `${dir.replace(/\/$/, '')}/${name}`)
const parent = (dir: string) => {
  const v = (dir || '.').replace(/\/+$/, '')
  if (!v || v === '/') return '/'
  const i = v.lastIndexOf('/')
  return i < 0 ? '.' : i === 0 ? '/' : v.slice(0, i)
}

/** SFTP over the tunnel. Credentials live only in this page's memory and go with each request. */
export function FilesPanel({ ctx }: { ctx: RemoteCtx }) {
  const { remotes, st, go } = ctx
  const { notify } = useShell()
  const [remote, setRemote] = useState(remotes[0]?.name || '')
  const [user, setUser] = useState('proxyd')
  const [key, setKey] = useState<{ name: string; text: string } | null>(null)
  const [pass, setPass] = useState('')
  const [dir, setDir] = useState('.')
  const [entries, setEntries] = useState<FileEntry[] | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [upload, setUpload] = useState<{ name: string; pct: number; xhr: XMLHttpRequest } | null>(null)
  const [downloading, setDownloading] = useState('')
  const seq = useRef(0)
  const fileInput = useRef<HTMLInputElement | null>(null)

  useEffect(() => {
    if (!remotes.some((r) => r.name === remote)) setRemote(remotes[0]?.name || '')
  }, [remotes, remote])

  const creds = () => ({ remote, username: user || 'proxyd', private_key: key?.text || '', passphrase: pass })

  const list = async (path = dir) => {
    if (!remote) return
    const n = ++seq.current
    setLoading(true)
    setError('')
    try {
      const r = await api<{ path: string; entries: FileEntry[] }>(`${BASE}/remote/files/list`, { method: 'POST', body: JSON.stringify({ ...creds(), path: path || '.' }) })
      if (n !== seq.current) return
      setDir(r.path || path)
      setEntries([...(r.entries || [])].sort((a, b) => Number(b.is_dir) - Number(a.is_dir) || a.name.localeCompare(b.name)))
    } catch (e: any) {
      if (n === seq.current) setError(e.message)
    } finally {
      if (n === seq.current) setLoading(false)
    }
  }

  const switchRemote = (name: string) => {
    seq.current++
    setRemote(name)
    setDir('.')
    setEntries(null)
    setKey(null)
    setPass('')
    setError('')
  }

  const download = async (e: FileEntry) => {
    setDownloading(e.path)
    try {
      const res = await fetch(`${BASE}/remote/files/download`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ...creds(), path: e.path }) })
      if (!res.ok) {
        let msg = `HTTP ${res.status}`
        try {
          msg = (await res.json()).error || msg
        } catch {
          // keep status
        }
        throw new Error(msg)
      }
      const url = URL.createObjectURL(await res.blob())
      const a = document.createElement('a')
      a.href = url
      a.download = e.name
      document.body.appendChild(a)
      a.click()
      a.remove()
      setTimeout(() => URL.revokeObjectURL(url), 0)
      notify(`${e.name} 已下载`)
    } catch (err: any) {
      notify(`下载失败：${err.message}`, true)
    } finally {
      setDownloading('')
    }
  }

  const startUpload = (file: File) => {
    const form = new FormData()
    const c = creds()
    form.append('remote', c.remote)
    form.append('path', join(dir, file.name))
    form.append('username', c.username)
    form.append('private_key', c.private_key)
    form.append('passphrase', c.passphrase)
    form.append('file', file, file.name)
    const xhr = new XMLHttpRequest()
    xhr.open('POST', `${BASE}/remote/files/upload`)
    xhr.upload.onprogress = (ev) => ev.lengthComputable && setUpload((u) => u && { ...u, pct: Math.round((ev.loaded / ev.total) * 100) })
    const done = (err?: string) => {
      setUpload(null)
      if (fileInput.current) fileInput.current.value = ''
      if (err) notify(`上传失败：${err}`, true)
      else {
        notify(`${file.name} 已上传`)
        list(dir)
      }
    }
    xhr.onerror = () => done('网络连接中断')
    xhr.onabort = () => done('已取消')
    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) return done()
      let msg = `HTTP ${xhr.status}`
      try {
        msg = JSON.parse(xhr.responseText).error || msg
      } catch {
        msg = xhr.responseText.trim() || msg
      }
      done(msg)
    }
    setUpload({ name: file.name, pct: 0, xhr })
    xhr.send(form)
  }

  if (remotes.length === 0) {
    return (
      <EmptyState
        icon={FolderOpen}
        title="先添加一台远程设备"
        description="文件传输通过隧道里的 SFTP 进行，需要先在「设备」里保存对端 token。"
        action={
          <button type="button" onClick={() => go('devices')} className="ui-btn">
            前往设备
          </button>
        }
      />
    )
  }

  const crumbs = dir === '.' ? [] : dir.split('/').filter(Boolean)

  return (
    <div className="space-y-4">
      {!st.api_loopback && (
        <Notice tone="info">proxyd 的管理接口允许非本机访问；上传下载的数据会经过 dashbord 和 proxyd 两跳，大文件请优先用 scp。</Notice>
      )}
      <Card title="连接" description="对端需开启内嵌 SSH。私钥只保存在本页内存中，随每次请求发送，不会写入磁盘。">
        <div className="grid gap-4 md:grid-cols-[1.2fr_1fr_1.4fr_1fr_auto] md:items-end">
          <label className="block">
            <span className="ui-label">远程设备</span>
            <select className="ui-select" value={remote} onChange={(e) => switchRemote(e.target.value)}>
              {remotes.map((r) => (
                <option key={r.name} value={r.name}>
                  {r.name}
                </option>
              ))}
            </select>
          </label>
          <label className="block">
            <span className="ui-label">登录用户</span>
            <input className="ui-input" value={user} onChange={(e) => setUser(e.target.value)} />
          </label>
          <div>
            <span className="ui-label">SSH 私钥（可选）</span>
            {key ? (
              <div className="flex h-9 items-center justify-between gap-2 rounded-md border border-hairline bg-surface px-3 text-[13px]">
                <span className="flex min-w-0 items-center gap-1.5 truncate text-ink">
                  <KeyRound className="h-3.5 w-3.5 shrink-0 text-muted" /> {key.name}
                </span>
                <button type="button" aria-label="移除私钥" onClick={() => setKey(null)} className="ui-icon-btn h-6 w-6">
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            ) : (
              <label className="ui-btn h-9 w-full cursor-pointer">
                <KeyRound className="h-3.5 w-3.5" /> 选择私钥文件
                <input
                  type="file"
                  className="hidden"
                  onChange={async (e) => {
                    const f = e.target.files?.[0]
                    if (f) setKey({ name: f.name, text: await f.text() })
                    e.target.value = ''
                  }}
                />
              </label>
            )}
          </div>
          <label className="block">
            <span className="ui-label">私钥口令</span>
            <input className="ui-input" type="password" value={pass} onChange={(e) => setPass(e.target.value)} disabled={!key} />
          </label>
          <button type="button" disabled={loading} onClick={() => list(entries ? dir : '.')} className="ui-btn ui-btn-primary h-9">
            {loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FolderOpen className="h-4 w-4" />} {entries ? '刷新' : '打开'}
          </button>
        </div>
      </Card>

      {error && <Notice tone="error">读取目录失败：{error}</Notice>}

      {entries && (
        <Card
          flush
          title={
            <span className="flex min-w-0 flex-wrap items-center gap-0.5 font-mono text-[13px] font-medium">
              <button type="button" onClick={() => list('/')} className="rounded px-1 text-muted hover:bg-surface-strong hover:text-ink">
                /
              </button>
              {crumbs.map((c, i) => (
                <span key={i} className="flex items-center">
                  <ChevronRight className="h-3.5 w-3.5 text-muted-soft" />
                  <button type="button" onClick={() => list('/' + crumbs.slice(0, i + 1).join('/'))} className={`rounded px-1 hover:bg-surface-strong ${i === crumbs.length - 1 ? 'text-ink' : 'text-muted hover:text-ink'}`}>
                    {c}
                  </button>
                </span>
              ))}
            </span>
          }
          actions={
            <>
              <button type="button" disabled={loading || dir === '/'} onClick={() => list(parent(dir))} className="ui-btn">
                <ArrowUp className="h-3.5 w-3.5" /> 上级
              </button>
              <button type="button" disabled={loading} onClick={() => list(dir)} className="ui-icon-btn" aria-label="刷新目录">
                <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} />
              </button>
              <label className={`ui-btn ui-btn-primary cursor-pointer ${upload ? 'pointer-events-none opacity-60' : ''}`}>
                <Upload className="h-3.5 w-3.5" /> 上传到此处
                <input ref={fileInput} type="file" className="hidden" onChange={(e) => e.target.files?.[0] && startUpload(e.target.files[0])} />
              </label>
            </>
          }
        >
          {upload && (
            <div className="flex items-center gap-3 border-b border-hairline-soft bg-surface px-5 py-2.5 text-[12px]">
              <span className="min-w-0 truncate text-body">正在上传 {upload.name}</span>
              <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-sunken">
                <div className="h-full rounded-full bg-primary transition-[width] duration-200" style={{ width: `${upload.pct}%` }} />
              </div>
              <span className="w-10 text-right font-mono tabular-nums text-muted">{upload.pct}%</span>
              <button type="button" onClick={() => upload.xhr.abort()} className="text-primary hover:underline">
                取消
              </button>
            </div>
          )}
          <div className={`overflow-x-auto transition-opacity ${loading ? 'opacity-60' : ''}`}>
            <table className="ui-table min-w-[680px]">
              <thead>
                <tr>
                  <th>名称</th>
                  <th className="w-28 text-right">大小</th>
                  <th className="w-44">修改时间</th>
                  <th className="w-28">权限</th>
                  <th className="w-px" />
                </tr>
              </thead>
              <tbody>
                {entries.length === 0 ? (
                  <tr>
                    <td colSpan={5} className="py-10 text-center text-muted">
                      空目录
                    </td>
                  </tr>
                ) : (
                  entries.map((e) => (
                    <tr key={e.path} className={e.is_dir ? 'cursor-pointer' : ''} onClick={() => e.is_dir && list(e.path)}>
                      <td>
                        <span className="flex min-w-0 items-center gap-2.5">
                          {e.is_dir ? <Folder className="h-4 w-4 shrink-0 text-primary" strokeWidth={1.8} /> : <File className="h-4 w-4 shrink-0 text-muted" strokeWidth={1.8} />}
                          <span className={`truncate ${e.is_dir ? 'font-medium text-ink' : 'text-body'}`}>{e.name}</span>
                        </span>
                      </td>
                      <td className="text-right font-mono text-[12px] tabular-nums text-muted">{e.is_dir ? '—' : formatBytes(e.size)}</td>
                      <td className="whitespace-nowrap text-[12px] text-muted">{formatTime(e.mod_time)}</td>
                      <td className="font-mono text-[12px] text-muted">{e.mode}</td>
                      <td>
                        {!e.is_dir && (
                          <button
                            type="button"
                            aria-label={`下载 ${e.name}`}
                            disabled={downloading === e.path}
                            onClick={(ev) => {
                              ev.stopPropagation()
                              download(e)
                            }}
                            className="ui-icon-btn"
                          >
                            {downloading === e.path ? <Loader2 className="h-4 w-4 animate-spin" /> : <Download className="h-4 w-4" />}
                          </button>
                        )}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </Card>
      )}
    </div>
  )
}
