import { useState } from 'react'
import { Loader2, Upload } from 'lucide-react'
import { useShell } from '../../shell/context'
import { Dialog, Field } from '../../ui/forms'
import { Notice, Segmented } from '../../ui/kit'
import { devtoolsApi, errText, type DevtoolsCollection, type DevtoolsFolder, type DevtoolsRequest, type DevtoolsVar, type ImportSummary } from './api'
import { AuthEditor, KVTable, useText } from './shared'

/** Dialog with one action; errors are shown inside and keep it open. */
function ActionDialog({ title, description, action, disabled, wide, onClose, onSubmit, children }: {
  title: string
  description?: string
  action: string
  disabled?: boolean
  wide?: boolean
  onClose: () => void
  onSubmit: () => Promise<unknown>
  children: React.ReactNode
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const submit = async () => {
    if (busy || disabled) return
    setBusy(true)
    setError('')
    try {
      await onSubmit()
      onClose()
    } catch (e) {
      setError(errText(e, '操作失败'))
      setBusy(false)
    }
  }
  return (
    <Dialog
      title={title}
      description={description}
      wide={wide}
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button type="button" disabled={busy || disabled} onClick={submit} className="ui-btn ui-btn-primary">
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} {action}
          </button>
        </>
      }
    >
      {error && <Notice tone="error">{error}</Notice>}
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          void submit()
        }}
      >
        {children}
        <button type="submit" hidden />
      </form>
    </Dialog>
  )
}

/** One name: new collection, folder or environment, and every 重命名. */
export function NameDialog({ title, description, label = '名称', initial = '', action = '保存', placeholder, onClose, onSubmit }: {
  title: string
  description?: string
  label?: string
  initial?: string
  action?: string
  placeholder?: string
  onClose: () => void
  onSubmit: (name: string) => Promise<unknown>
}) {
  const name = useText(initial)
  return (
    <ActionDialog title={title} description={description} action={action} disabled={!name.value.trim()} onClose={onClose} onSubmit={() => onSubmit(name.value.trim())}>
      <Field label={label}>
        <input autoFocus {...name.bind} placeholder={placeholder} className="ui-input" />
      </Field>
    </ActionDialog>
  )
}

/** Name and place of a request: first save (with name) and 移动. */
export function PlaceDialog({ title, action, request, askName, collections, folders, onClose, onSubmit }: {
  title: string
  action: string
  request: DevtoolsRequest
  askName?: boolean
  collections: DevtoolsCollection[]
  folders: DevtoolsFolder[]
  onClose: () => void
  onSubmit: (place: { name: string; collection_id: string; folder_id: string }) => Promise<unknown>
}) {
  const name = useText(request.name || request.url.replace(/^\w+:\/\/[^/]*/, '').split('?')[0] || (request.kind === 'ws' ? '新 WebSocket' : '新请求'))
  const [col, setCol] = useState(collections.some((c) => c.id === request.collection_id) ? request.collection_id : collections[0]?.id || '')
  const [folder, setFolder] = useState(request.folder_id)
  const newCol = useText('默认集合')
  const sub = folders.filter((f) => f.collection_id === col)
  return (
    <ActionDialog
      title={title}
      action={action}
      disabled={!name.value.trim() || (!col && !newCol.value.trim())}
      onClose={onClose}
      onSubmit={async () => {
        const collection_id = col || (await devtoolsApi.saveCollection({ name: newCol.value.trim() })).id
        await onSubmit({ name: name.value.trim(), collection_id, folder_id: sub.some((f) => f.id === folder) ? folder : '' })
      }}
    >
      {askName && (
        <Field label="名称">
          <input autoFocus {...name.bind} className="ui-input" />
        </Field>
      )}
      <Field label="集合">
        <select value={col} onChange={(e) => setCol(e.target.value)} className="ui-select">
          {collections.map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
            </option>
          ))}
          <option value="">新建集合…</option>
        </select>
      </Field>
      {!col && (
        <Field label="新集合名称">
          <input {...newCol.bind} className="ui-input" />
        </Field>
      )}
      {sub.length > 0 && (
        <Field label="文件夹">
          <select value={sub.some((f) => f.id === folder) ? folder : ''} onChange={(e) => setFolder(e.target.value)} className="ui-select">
            <option value="">集合根目录</option>
            {sub.map((f) => (
              <option key={f.id} value={f.id}>
                {f.name}
              </option>
            ))}
          </select>
        </Field>
      )}
    </ActionDialog>
  )
}

export function CollectionDialog({ collection, onClose, onDone }: { collection: DevtoolsCollection; onClose: () => void; onDone: () => void }) {
  const name = useText(collection.name)
  const [headers, setHeaders] = useState(collection.default_headers || [])
  const [auth, setAuth] = useState({ ...collection.auth, type: collection.auth?.type || ('none' as const) })
  return (
    <ActionDialog
      title="集合设置"
      action="保存"
      wide
      disabled={!name.value.trim()}
      onClose={onClose}
      onSubmit={async () => {
        await devtoolsApi.saveCollection({ ...collection, name: name.value.trim(), default_headers: headers.filter((h) => h.key.trim()), auth })
        onDone()
      }}
    >
      <Field label="名称">
        <input {...name.bind} className="ui-input" />
      </Field>
      <div>
        <div className="ui-label">默认请求头</div>
        <KVTable rows={headers} onChange={setHeaders} />
        <p className="mt-1.5 text-[12px] text-muted">集合内的请求都会带上，请求里的同名请求头优先。</p>
      </div>
      <div>
        <AuthEditor auth={auth} onChange={setAuth} stored={!!collection.auth?.has_secret} />
        <p className="mt-1.5 text-[12px] text-muted">对认证方式为「继承集合认证」的请求生效。</p>
      </div>
    </ActionDialog>
  )
}

export function VarDialog({ value, onClose, onDone }: { value: Partial<DevtoolsVar> & Pick<DevtoolsVar, 'scope' | 'scope_id'>; onClose: () => void; onDone: () => void }) {
  const key = useText(value.key || '')
  const val = useText(value.value || '')
  const [secret, setSecret] = useState(!!value.secret)
  const stored = !!value.secret && !!value.has_secret
  return (
    <ActionDialog
      title={value.id ? '编辑变量' : '新建变量'}
      action="保存"
      disabled={!key.value.trim() || (stored && !secret && !val.value)}
      onClose={onClose}
      onSubmit={async () => {
        await devtoolsApi.saveVar({ enabled: true, ...value, key: key.value.trim(), value: val.value, secret, has_secret: secret && (stored || !!val.value) })
        onDone()
      }}
    >
      <Field label="变量名" hint="在地址、参数、请求头、请求体和消息中写成 {{变量名}}。">
        <input autoFocus {...key.bind} placeholder="base_url" className="ui-input font-mono" />
      </Field>
      <Field label="值" hint={stored && !secret ? '改为普通变量需要重新填写值。' : undefined}>
        <input {...val.bind} type={secret ? 'password' : 'text'} autoComplete="new-password" placeholder={stored && secret ? '已保存，留空则不变' : ''} className="ui-input font-mono" />
      </Field>
      <label className="flex cursor-pointer items-center gap-2 text-[13px] text-body">
        <input type="checkbox" checked={secret} onChange={(e) => setSecret(e.target.checked)} /> 敏感变量（加密保存，界面上不显示）
      </label>
    </ActionDialog>
  )
}

/** 导入: a curl command opens in a tab; a Postman / OpenAPI file is previewed and becomes a collection. */
export function ImportDialog({ onClose, onCurl, onImported }: { onClose: () => void; onCurl: (r: DevtoolsRequest) => void; onImported: (collectionId: string) => void }) {
  const { notify } = useShell()
  const [mode, setMode] = useState<'curl' | 'file'>('curl')
  const curl = useText()
  const [file, setFile] = useState<{ name: string; content: string } | null>(null)
  const [preview, setPreview] = useState<ImportSummary | null>(null)
  const [error, setError] = useState('')

  const pick = async (f?: File | null) => {
    if (!f) return
    setPreview(null)
    setFile(null)
    setError('')
    if (f.size > 10 << 20) return setError('文件不能超过 10 MB')
    try {
      const content = await f.text()
      setPreview(await devtoolsApi.importFile(content, false))
      setFile({ name: f.name, content })
    } catch (e) {
      setError(errText(e, '无法读取文件'))
    }
  }

  return (
    <ActionDialog
      title="导入"
      action={mode === 'curl' ? '解析' : '导入为新集合'}
      wide
      disabled={mode === 'curl' ? !curl.value.trim() : !file}
      onClose={onClose}
      onSubmit={async () => {
        if (mode === 'curl') return onCurl(await devtoolsApi.importCurl(curl.value))
        const r = await devtoolsApi.importFile(file!.content, true)
        notify(`已导入「${r.name}」：${r.requests} 个请求`)
        onImported(r.collection_id || '')
      }}
    >
      <Segmented
        value={mode}
        onChange={setMode}
        options={[
          { value: 'curl', label: 'curl 命令' },
          { value: 'file', label: 'Postman / OpenAPI 文件' },
        ]}
      />
      {mode === 'curl' ? (
        <Field label="curl 命令">
          <textarea autoFocus rows={7} {...curl.bind} placeholder="curl https://api.example.com -H 'Authorization: Bearer …'" className="ui-textarea font-mono text-[13px]" />
        </Field>
      ) : (
        <>
          <label
            onDragOver={(e) => e.preventDefault()}
            onDrop={(e) => {
              e.preventDefault()
              void pick(e.dataTransfer.files[0])
            }}
            className="flex cursor-pointer flex-col items-center gap-2 rounded-xl border border-dashed border-hairline-strong px-4 py-8 text-center text-[13px] text-muted hover:border-primary"
          >
            <Upload className="h-5 w-5" />
            <span>{file ? file.name : '选择文件，或拖到这里'}</span>
            <span className="text-[12px]">Postman Collection v2.1，或 OpenAPI 3.x（JSON / YAML），最大 10 MB</span>
            <input
              type="file"
              accept=".json,.yaml,.yml"
              className="sr-only"
              onChange={(e) => {
                void pick(e.target.files?.[0])
                e.target.value = ''
              }}
            />
          </label>
          {error && <Notice tone="error">{error}</Notice>}
          {preview && (
            <div className="space-y-2 text-[13px] text-body">
              <div>
                <span className="font-medium text-ink">{preview.name}</span>（{preview.format}）：{preview.requests} 个请求、{preview.folders} 个文件夹、{preview.vars} 个变量
              </div>
              <div className="rounded-lg border border-hairline-soft bg-surface p-3 font-mono text-[12px] text-muted">
                {preview.sample.map((s, i) => (
                  <div key={i} className="truncate">
                    {s}
                  </div>
                ))}
                {preview.requests > preview.sample.length && <div>……</div>}
              </div>
              {!!preview.warnings?.length && (
                <Notice tone="warn">
                  {preview.warnings.map((w) => (
                    <span key={w} className="block">
                      {w}
                    </span>
                  ))}
                </Notice>
              )}
            </div>
          )}
        </>
      )}
    </ActionDialog>
  )
}
