import { useEffect, useState } from 'react'
import { Check, CheckCircle2, AlertTriangle, Loader2 } from 'lucide-react'
import { Field } from './runtime'
import { emitSettingsChanged, moduleSettingsTab, useShell } from './runtime'
import { PaneSaveBar } from './runtime'
import { useFeatures } from './runtime'
import type { AssetsFrontendCapabilities, AssetSourceInfo as AssetSource } from '@workbench-modules/assets/contract'
import { getNotesContext } from './runtime'
import { settingsApi, revisionsApi, type ImageStore, type NotesSettings } from './api'
import { AssetCleanupBox } from './AssetCleanupBox'
import { CODE_THEMES, NOTE_THEMES, useCodeTheme } from './theme'
import { highlightCode } from './highlight'
import { AIStatusCard } from './runtime'

/** Provider presets: how the S3-compatible endpoint is formed and which options apply. */
interface Preset {
  id: string
  label: string
  endpoint?: (region: string, account: string) => string
  regionHint: string
  defaultRegion?: string
  pathStyle?: boolean
  publicACL?: boolean
  needsAccount?: boolean
  publicBaseHint: string
  note?: string
}

const PRESETS: Preset[] = [
  {
    id: 'cos',
    label: '腾讯云 COS',
    endpoint: (r) => `cos.${r}.myqcloud.com`,
    regionHint: '如 ap-shanghai、ap-guangzhou',
    defaultRegion: 'ap-shanghai',
    publicBaseHint: '可留空（使用存储桶默认域名），或填写绑定的 CDN 域名',
    note: 'Bucket 名称带 APPID，如 images-1250000000。存储桶需设为「公有读私有写」。',
  },
  {
    id: 'oss',
    label: '阿里云 OSS',
    endpoint: (r) => `oss-${r}.aliyuncs.com`,
    regionHint: '如 cn-hangzhou、cn-shanghai',
    defaultRegion: 'cn-hangzhou',
    publicBaseHint: '可留空，或填写绑定的自定义域名 / CDN 域名',
    note: 'Bucket 读写权限需为「公共读」。使用 RAM 子账号的 AccessKey。',
  },
  {
    id: 'kodo',
    label: '七牛云 Kodo',
    endpoint: (r) => `s3.${r}.qiniucs.com`,
    regionHint: '如 cn-east-1（华东）、cn-south-1（华南）',
    defaultRegion: 'cn-east-1',
    publicBaseHint: '必填：七牛空间绑定的 CDN 域名（测试域名也可）',
    note: '七牛默认不提供 S3 读地址，访问域名需填写空间绑定的域名。',
  },
  {
    id: 'r2',
    label: 'Cloudflare R2',
    endpoint: (_r, a) => (a ? `${a}.r2.cloudflarestorage.com` : ''),
    regionHint: '固定为 auto',
    defaultRegion: 'auto',
    pathStyle: true,
    needsAccount: true,
    publicBaseHint: '必填：r2.dev 公开地址或绑定的自定义域名',
    note: 'R2 的 S3 地址不能公开读取，请在存储桶设置里开启 r2.dev 或绑定域名，并填到「访问域名」。',
  },
  {
    id: 'aws',
    label: 'AWS S3',
    endpoint: (r) => `s3.${r}.amazonaws.com`,
    regionHint: '如 us-east-1、ap-northeast-1',
    defaultRegion: 'us-east-1',
    publicACL: false,
    publicBaseHint: '可留空，或填写 CloudFront 域名',
    note: '新建存储桶默认禁止 ACL，请通过存储桶策略开放 GetObject，或使用 CloudFront。',
  },
  {
    id: 'minio',
    label: 'MinIO / 自建',
    regionHint: '一般为 us-east-1',
    defaultRegion: 'us-east-1',
    pathStyle: true,
    publicBaseHint: '可留空（使用 Endpoint/Bucket 路径）',
    note: '自建服务通常使用路径风格（path-style）访问。',
  },
  {
    id: 'custom',
    label: '其他 S3 兼容',
    regionHint: '服务商要求的区域',
    defaultRegion: 'us-east-1',
    publicBaseHint: '可留空，或填写公开访问域名',
  },
]

const SAMPLE = `# deploy.sh
for host in web-1 web-2; do
  ssh "$host" 'systemctl restart app' && echo "ok: $host"
done`

function ThemeCard({ id, label, hint, swatch, active, onPick }: (typeof NOTE_THEMES)[number] & { active: boolean; onPick: () => void }) {
  return (
    <button
      type="button"
      onClick={onPick}
      aria-pressed={active}
      className={`relative overflow-hidden rounded-lg border text-left transition-shadow ${active ? 'border-primary ring-2 ring-primary/25' : 'border-hairline hover:border-hairline-strong'}`}
    >
      <div data-theme={id} className="note-sheet border-0 px-3 py-2.5" style={{ borderBottom: '1px solid var(--np-line)' }}>
        <div className="note-prose" style={{ fontSize: 12, lineHeight: 1.5 }}>
          <div style={{ fontWeight: 600, fontSize: 13 }}>标题 Aa</div>
          <div style={{ color: 'var(--np-muted)' }}>
            正文示例，<span style={{ color: 'var(--np-link)' }}>链接</span>
          </div>
        </div>
      </div>
      <div className="flex items-center justify-between gap-2 bg-canvas px-3 py-1.5">
        <div className="min-w-0">
          <div className="text-[12px] font-medium text-ink">{label}</div>
          <div className="truncate text-[11px] text-muted">{hint}</div>
        </div>
        {active && <Check className="h-3.5 w-3.5 shrink-0 text-primary" />}
        <span className="sr-only">{swatch.join(' ')}</span>
      </div>
    </button>
  )
}

/** Notebook appearance (page theme, code theme, width) and image hosting. */
function RevisionStatsBox() {
  const { notify, confirm } = useShell()
  const [stats, setStats] = useState<{ count: number; bytes: number } | null>(null)
  const [busy, setBusy] = useState(false)
  const load = () => revisionsApi.stats().then(setStats, () => {})
  useEffect(() => {
    load()
  }, [])
  const fmtBytes = (b: number) => (b < 1024 ? `${b} B` : b < 1024 * 1024 ? `${(b / 1024).toFixed(1)} KB` : `${(b / 1024 / 1024).toFixed(2)} MB`)
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-surface p-3 text-[12px]">
      <div>
        <div className="font-medium text-ink">本机历史版本占用</div>
        <div className="mt-0.5 text-muted">
          {stats ? `${stats.count} 个快照 · ${fmtBytes(stats.bytes)}（只保存在本机，不同步）` : '统计中…'}
        </div>
      </div>
      <button
        type="button"
        disabled={busy || !stats?.count}
        onClick={() =>
          confirm({
            title: '清理自动保存的历史版本？',
            description: '将删除所有自动记录的历史版本，手动命名的版本会保留。',
            confirmLabel: '清理历史版本',
            danger: true,
            onConfirm: async () => {
              setBusy(true)
              try {
                const r = await revisionsApi.clear(false)
                notify(`已清理 ${r.deleted} 个历史版本`)
                load()
              } catch (e: any) {
                notify(`清理失败：${e.message}`, true)
              } finally {
                setBusy(false)
              }
            },
          })
        }
        className="ui-btn ui-btn-sm"
      >
        清理历史版本
      </button>
    </div>
  )
}

/** 设置中心 › 笔记: appearance syncs with 笔记; the image store with 全局偏好 (keys behind the credentials switch). */
export function NotesSettingsPane() {
  const { notify } = useShell()
  const [initial, setInitial] = useState<NotesSettings | null>(null)
  useEffect(() => {
    settingsApi.get().then(setInitial, (e) => notify('读取笔记设置失败：' + e.message, true))
  }, [notify])
  if (!initial) return <div className="ui-skeleton h-48 rounded-xl" />
  return <NotesSettingsForm initial={initial} />
}

function NotesSettingsForm({ initial }: { initial: NotesSettings }) {
  const { notify } = useShell()
  const assetsEnabled = useFeatures().enabled('assets')
  const [tab, setTab] = useState<'look' | 'images'>('look')
  const [s, setS] = useState<NotesSettings>(initial)
  const [assetSources, setAssetSources] = useState<AssetSource[]>([])
  const [account, setAccount] = useState(() => /^([a-z0-9]+)\.r2\.cloudflarestorage\.com$/.exec(initial.image_store.endpoint.replace(/^https?:\/\//, ''))?.[1] || '')
  const [busy, setBusy] = useState(false)
  const [test, setTest] = useState<{
    busy?: boolean
    ok?: boolean
    msg?: string
    url?: string
  } | null>(null)
  useCodeTheme(s.code_theme)

  useEffect(() => {
    if (!assetsEnabled && s.image_store.type !== 'asset_source') return
    // 素材's asset sources through its frontend capability (absent when 素材 is off or not installed).
    type ListSources = AssetsFrontendCapabilities['assets.list_sources.v1']
    const ctx = getNotesContext()
    if (!ctx || !ctx.capabilities.isAvailable('assets.list_sources.v1')) {
      setAssetSources([])
      return
    }
    ctx.capabilities
      .call<ListSources['req'], ListSources['res']>('assets.list_sources.v1', {})
      .then((list) => setAssetSources((list || []).filter((src) => src.kind === 's3' && !src.read_only)))
      .catch(() => setAssetSources([]))
  }, [assetsEnabled, s.image_store.type])

  const is = s.image_store
  const preset = PRESETS.find((p) => p.id === is.provider) || PRESETS[PRESETS.length - 1]
  const setIS = (p: Partial<ImageStore>) => {
    setTest(null)
    setS((cur) => ({ ...cur, image_store: { ...cur.image_store, ...p } }))
  }
  const applyPreset = (id: string, region = is.region, acct = account) => {
    const p = PRESETS.find((x) => x.id === id)!
    const r = region || p.defaultRegion || ''
    setIS({
      provider: id,
      region: id === 'r2' ? 'auto' : r,
      endpoint: p.endpoint ? p.endpoint(r, acct) : is.provider === id ? is.endpoint : '',
      path_style: !!p.pathStyle,
      public_acl: p.publicACL ?? (id === 'cos' || id === 'oss' ? false : is.public_acl),
    })
  }

  const save = async () => {
    setBusy(true)
    try {
      setS(await settingsApi.save(s))
      emitSettingsChanged(moduleSettingsTab('notes'))
      notify('笔记设置已保存')
    } catch (e: any) {
      notify('保存失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  const runTest = async () => {
    setTest({ busy: true })
    try {
      const r = await settingsApi.testStore(is)
      setTest({
        ok: !r.warning,
        msg: r.warning || '上传、读取、删除均正常',
        url: r.url,
      })
    } catch (e: any) {
      setTest({ ok: false, msg: e.message })
    }
  }

  const sampleHtml = highlightCode(SAMPLE, 'bash')

  return (
    <div>
      <p className="mb-3 text-[12px] text-muted">外观对所有笔记生效，发布成网页时也会使用同样的主题。</p>
      <div className="mb-4 flex gap-1 border-b border-hairline" role="tablist">
        {(
          [
            ['look', '外观'],
            ['images', '图片与附件存储'],
          ] as const
        ).map(([id, label]) => (
          <button
            key={id}
            type="button"
            role="tab"
            aria-selected={tab === id}
            onClick={() => setTab(id)}
            className={`-mb-px border-b-2 px-3 pb-2 text-[13px] ${tab === id ? 'border-primary font-medium text-ink' : 'border-transparent text-muted hover:text-body'}`}
          >
            {label}
          </button>
        ))}
      </div>

      {tab === 'look' ? (
        <div className="space-y-5">
          <div>
            <div className="ui-label">页面主题</div>
            <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
              {NOTE_THEMES.map((t) => (
                <ThemeCard key={t.id} {...t} active={s.theme === t.id} onPick={() => setS({ ...s, theme: t.id })} />
              ))}
            </div>
          </div>
          <div>
            <div className="ui-label">代码高亮</div>
            <div className="flex flex-wrap gap-1.5">
              {CODE_THEMES.map((t) => (
                <button
                  key={t.id}
                  type="button"
                  aria-pressed={s.code_theme === t.id}
                  onClick={() => setS({ ...s, code_theme: t.id })}
                  className={`rounded-md border px-2.5 py-1 text-[12px] ${s.code_theme === t.id ? 'border-primary bg-primary/10 text-ink' : 'border-hairline text-body hover:border-hairline-strong'}`}
                >
                  {t.label}
                  {t.dark && <span className="ml-1 text-muted">· 深色</span>}
                </button>
              ))}
            </div>
            <div data-theme={s.theme} className="note-sheet mt-2 rounded-lg border p-2">
              <div className="note-prose">
                <pre>
                  <code className="hljs language-bash" dangerouslySetInnerHTML={{ __html: sampleHtml }} />
                </pre>
              </div>
            </div>
          </div>
          <div>
            <div className="ui-label">页面宽度</div>
            <div className="flex gap-1.5">
              {(
                [
                  ['normal', '标准'],
                  ['wide', '加宽'],
                ] as const
              ).map(([id, label]) => (
                <button
                  key={id}
                  type="button"
                  aria-pressed={s.width === id}
                  onClick={() => setS({ ...s, width: id })}
                  className={`rounded-md border px-3 py-1 text-[12px] ${s.width === id ? 'border-primary bg-primary/10 text-ink' : 'border-hairline text-body hover:border-hairline-strong'}`}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>
          <div className="space-y-3">
            <div className="ui-label">每日笔记</div>
            <Field label="目录名" hint="按日期自动创建的笔记放在这个页面下；留空为「每日笔记」">
              <input
                className="ui-input"
                maxLength={60}
                placeholder="每日笔记"
                value={s.daily_folder_title || ''}
                onChange={(e) => setS({ ...s, daily_folder_title: e.target.value })}
              />
            </Field>
            <Field
              label="闪记模板"
              hint="浏览器扩展「闪记」追加到今日笔记时使用。可用变量：{{time}} {{date}} {{title}} {{url}} {{site}} {{quote}}（选中文字，自动变为引用）{{note}}；留空用内置模板"
            >
              <textarea
                className="ui-input resize-y py-2 font-mono text-[12px]"
                rows={4}
                maxLength={2000}
                placeholder={'### {{time}} · [{{title}}]({{url}})\n{{quote}}\n{{note}}'}
                value={s.clip_template || ''}
                onChange={(e) => setS({ ...s, clip_template: e.target.value })}
              />
            </Field>
          </div>
          <RevisionStatsBox />
          <AssetCleanupBox />
          <AIStatusCard />
        </div>
      ) : (
        <div className="space-y-4">
          <div className={`grid grid-cols-1 gap-2 ${assetsEnabled || is.type === 'asset_source' ? 'sm:grid-cols-3' : 'sm:grid-cols-2'}`}>
            {(
              [
                ['local', '保存在面板', '图片、语音与附件存在本机数据目录；发布笔记时随文件一起上传到 assets/ 目录'],
                ...(assetsEnabled || is.type === 'asset_source'
                  ? ([['asset_source', '复用素材中心 OSS', '直接上传至素材中心已配置的 OSS 桶并登记素材，多端同步后可直接播放/下载']] as const)
                  : []),
                ['s3', '独立对象存储 / 图床', '单独填写腾讯云、阿里云、七牛、R2、S3 等凭据，笔记引用公网地址并支持多端访问'],
              ] as const
            ).map(([id, label, hint]) => (
              <button
                key={id}
                type="button"
                aria-pressed={is.type === id}
                onClick={() => {
                  setIS({ type: id })
                  if (id === 's3' && !is.provider) applyPreset('cos')
                  if (id === 'asset_source' && !is.asset_source_id && assetSources.length > 0) {
                    setIS({ type: 'asset_source', asset_source_id: assetSources[0].id })
                  }
                }}
                className={`rounded-lg border p-3 text-left ${is.type === id ? 'border-primary ring-2 ring-primary/20' : 'border-hairline hover:border-hairline-strong'}`}
              >
                <div className="text-[13px] font-medium text-ink">{label}</div>
                <div className="mt-0.5 text-[12px] leading-relaxed text-muted">{hint}</div>
              </button>
            ))}
          </div>

          {is.type === 'asset_source' && (
            <div className="space-y-3 rounded-lg border border-hairline-soft bg-surface p-3.5">
              <Field label="选择素材中心 OSS 存储源 *">
                <select
                  className="ui-input"
                  value={is.asset_source_id || ''}
                  onChange={(e) => setIS({ asset_source_id: e.target.value })}
                >
                  <option value="">-- 请选择可写的 OSS 存储源 --</option>
                  {assetSources.map((src) => (
                    <option key={src.id} value={src.id}>
                      {src.name} ({src.bucket || src.provider})
                    </option>
                  ))}
                </select>
                {assetSources.length === 0 && (
                  <p className="mt-1 text-[11.5px] text-tone-warn">
                    素材中心中暂无可写的 OSS 存储源，请先前往「素材中心」添加一个非只读的 S3/OSS 桶。
                  </p>
                )}
              </Field>
              <Field label="存放路径前缀" hint="留空则沿用该存储源默认上传前缀；支持 {yyyy} {mm} {dd}（需位于桶前缀白名单内）">
                <input
                  className="ui-input font-mono text-[12px]"
                  value={is.prefix}
                  placeholder="notes/{yyyy}/{mm}/"
                  onChange={(e) => setIS({ prefix: e.target.value })}
                />
              </Field>
              <div className="flex flex-wrap items-center gap-3">
                <button type="button" className="ui-btn" disabled={test?.busy || !is.asset_source_id} onClick={runTest}>
                  {test?.busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 测试上传
                </button>
                {test && !test.busy && (
                  <span className={`flex min-w-0 items-start gap-1.5 text-[12px] ${test.ok ? 'text-tone-ok' : 'text-tone-warn'}`}>
                    {test.ok ? <CheckCircle2 className="mt-px h-3.5 w-3.5 shrink-0" /> : <AlertTriangle className="mt-px h-3.5 w-3.5 shrink-0" />}
                    <span className="break-all">{test.msg}</span>
                  </span>
                )}
              </div>
            </div>
          )}

          {is.type === 's3' && (
            <>
              <Field label="服务商">
                <div className="flex flex-wrap gap-1.5">
                  {PRESETS.map((p) => (
                    <button
                      key={p.id}
                      type="button"
                      aria-pressed={is.provider === p.id}
                      onClick={() => applyPreset(p.id, p.id === is.provider ? is.region : '')}
                      className={`rounded-md border px-2.5 py-1 text-[12px] ${is.provider === p.id ? 'border-primary bg-primary/10 text-ink' : 'border-hairline text-body hover:border-hairline-strong'}`}
                    >
                      {p.label}
                    </button>
                  ))}
                </div>
              </Field>
              {preset.note && <p className="rounded-md bg-surface px-3 py-2 text-[12px] leading-relaxed text-body">{preset.note}</p>}
              <div className="grid gap-3 sm:grid-cols-2">
                {preset.needsAccount && (
                  <Field label="账户 ID" hint="Cloudflare 控制台 R2 页面右侧的 Account ID">
                    <input
                      className="ui-input"
                      value={account}
                      onChange={(e) => {
                        setAccount(e.target.value.trim())
                        applyPreset('r2', 'auto', e.target.value.trim())
                      }}
                    />
                  </Field>
                )}
                {preset.id !== 'r2' && (
                  <Field label="区域 Region" hint={preset.regionHint}>
                    <input className="ui-input" value={is.region} onChange={(e) => (preset.endpoint ? applyPreset(preset.id, e.target.value.trim()) : setIS({ region: e.target.value.trim() }))} />
                  </Field>
                )}
                <Field label="存储桶 Bucket">
                  <input className="ui-input" value={is.bucket} onChange={(e) => setIS({ bucket: e.target.value.trim() })} />
                </Field>
                <Field label="Endpoint" hint={preset.needsAccount ? '根据账户 ID 自动生成' : preset.endpoint ? '根据区域自动生成，可手动修改' : '如 https://minio.example.com:9000'} className="sm:col-span-2">
                  <input className="ui-input font-mono text-[12px]" value={is.endpoint} onChange={(e) => setIS({ endpoint: e.target.value.trim() })} />
                </Field>
                <Field label="AccessKey ID">
                  <input className="ui-input font-mono text-[12px]" value={is.access_key} autoComplete="off" onChange={(e) => setIS({ access_key: e.target.value.trim() })} />
                </Field>
                <Field label="SecretKey" hint={s.has_secret ? '已保存；留空表示不修改' : '加密保存在本机数据库'}>
                  <input
                    className="ui-input font-mono text-[12px]"
                    type="password"
                    autoComplete="new-password"
                    placeholder={s.has_secret ? '••••••••' : ''}
                    value={is.secret_key || ''}
                    onChange={(e) => setIS({ secret_key: e.target.value.trim() })}
                  />
                </Field>
                <Field label="访问域名" hint={preset.publicBaseHint} className="sm:col-span-2">
                  <input className="ui-input font-mono text-[12px]" placeholder="https://img.example.com" value={is.public_base} onChange={(e) => setIS({ public_base: e.target.value.trim() })} />
                </Field>
                <Field label="存放路径" hint="支持 {yyyy} {mm} {dd}；文件名按内容哈希生成，重复上传不占空间" className="sm:col-span-2">
                  <input className="ui-input font-mono text-[12px]" value={is.prefix} onChange={(e) => setIS({ prefix: e.target.value })} />
                </Field>
              </div>
              <div className="flex flex-wrap gap-x-5 gap-y-2 text-[12px] text-body">
                <label className="flex items-center gap-1.5">
                  <input type="checkbox" checked={is.path_style} onChange={(e) => setIS({ path_style: e.target.checked })} /> 路径风格访问（path-style）
                </label>
                <label className="flex items-center gap-1.5">
                  <input type="checkbox" checked={is.public_acl} onChange={(e) => setIS({ public_acl: e.target.checked })} /> 上传时设置 public-read
                </label>
              </div>
              <div className="flex flex-wrap items-center gap-3">
                <button type="button" className="ui-btn" disabled={test?.busy} onClick={runTest}>
                  {test?.busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 测试上传
                </button>
                {test && !test.busy && (
                  <span className={`flex min-w-0 items-start gap-1.5 text-[12px] ${test.ok ? 'text-tone-ok' : 'text-tone-warn'}`}>
                    {test.ok ? <CheckCircle2 className="mt-px h-3.5 w-3.5 shrink-0" /> : <AlertTriangle className="mt-px h-3.5 w-3.5 shrink-0" />}
                    <span className="break-all">{test.msg}</span>
                  </span>
                )}
              </div>
            </>
          )}
          {is.type === 'local' && (
            <p className="text-[12px] leading-relaxed text-muted">
              粘贴、拖入或用 <code className="rounded bg-surface px-1">/上传图片</code>、<code className="rounded bg-surface px-1">/录制语音</code>、<code className="rounded bg-surface px-1">/保存文件</code> 插入的图片、语音和文件（单文件最大 100 MB）都会保存到面板。切换到对象存储后，新上传内容自动上传到云端并支持多端访问，已有本地文件不受影响。
            </p>
          )}
        </div>
      )}
      <PaneSaveBar saving={busy} onSave={save} label="保存笔记设置" />
    </div>
  )
}
