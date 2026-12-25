import { useEffect, useState } from 'react'
import { CheckCircle2, Cloud, HardDrive, Loader2, Plus, Trash2 } from 'lucide-react'
import { Dialog, Field, SettingRow, Switch } from './runtime'
import { PathPickButton } from './runtime'
import { IgnoredKeysBox } from './IgnoredKeysBox'
import { assetsApi, S3_PROVIDERS, type AssetCDNPreset, type AssetSource } from './api'

interface Props {
  open: boolean
  initial?: AssetSource | null
  localAllowed: boolean
  onClose: () => void
  onSaved: (src: AssetSource) => void
  onDelete: (src: AssetSource) => void
  onNotify: (msg: string, isError?: boolean) => void
}

const QUICK_CDN_PRESETS: Record<string, AssetCDNPreset[]> = {
  oss: [
    { id: 'oss-webp', name: 'WebP 优化', suffix: '?x-oss-process=image/format,webp', kind_filter: 'image' },
    { id: 'oss-thumb', name: '480px 缩略图', suffix: '?x-oss-process=image/resize,w_480/format,webp', kind_filter: 'image', is_thumb: true },
  ],
  cos: [
    { id: 'cos-webp', name: 'WebP 优化', suffix: '?imageMogr2/format/webp', kind_filter: 'image' },
    { id: 'cos-thumb', name: '480px 缩略图', suffix: '?imageMogr2/thumbnail/480x/format/webp', kind_filter: 'image', is_thumb: true },
  ],
}

export function SourceModal({ open, initial, localAllowed, onClose, onSaved, onDelete, onNotify }: Props) {
  const isEdit = Boolean(initial?.id)
  const [kind, setKind] = useState<'s3' | 'local'>('s3')
  const [name, setName] = useState('')
  const [provider, setProvider] = useState('oss')
  const [endpoint, setEndpoint] = useState('')
  const [region, setRegion] = useState('cn-hangzhou')
  const [bucket, setBucket] = useState('')
  const [accessKey, setAccessKey] = useState('')
  const [secretKey, setSecretKey] = useState('')
  const [pathStyle, setPathStyle] = useState(false)
  const [publicACL, setPublicACL] = useState(false)
  const [publicBase, setPublicBase] = useState('')
  const [prefixesText, setPrefixesText] = useState('')
  const [uploadPrefix, setUploadPrefix] = useState('assets/{yyyy}/{mm}/')
  const [readOnly, setReadOnly] = useState(false)
  const [isDefault, setIsDefault] = useState(false)
  const [cdnPresets, setCdnPresets] = useState<AssetCDNPreset[]>([])
  const [localRootPath, setLocalRootPath] = useState('')
  const [autoScanMinutes, setAutoScanMinutes] = useState(0)
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)

  useEffect(() => {
    if (!open) return
    if (initial) {
      setKind(initial.kind)
      setName(initial.name)
      setProvider(initial.provider || 'oss')
      setEndpoint(initial.endpoint || '')
      setRegion(initial.region || 'cn-hangzhou')
      setBucket(initial.bucket || '')
      setAccessKey(initial.access_key || '')
      setSecretKey('')
      setPathStyle(Boolean(initial.path_style))
      setPublicACL(Boolean(initial.public_acl))
      setPublicBase(initial.public_base || '')
      setPrefixesText((initial.allowed_prefixes || []).join('\n'))
      setUploadPrefix(initial.upload_prefix || 'assets/{yyyy}/{mm}/')
      setReadOnly(Boolean(initial.read_only))
      setIsDefault(Boolean(initial.is_default))
      setCdnPresets(initial.cdn_presets || [])
      setLocalRootPath(initial.local_root_path || '')
      setAutoScanMinutes(initial.auto_scan_minutes || 0)
    } else {
      setKind('s3')
      setName('')
      setProvider('oss')
      setEndpoint('')
      setRegion('cn-hangzhou')
      setBucket('')
      setAccessKey('')
      setSecretKey('')
      setPathStyle(false)
      setPublicACL(false)
      setPublicBase('')
      setPrefixesText('')
      setUploadPrefix('assets/{yyyy}/{mm}/')
      setReadOnly(false)
      setIsDefault(false)
      setCdnPresets([])
      setLocalRootPath('')
      setAutoScanMinutes(0)
    }
  }, [open, initial])

  const applyProvider = (pid: string) => {
    setProvider(pid)
    const meta = S3_PROVIDERS.find((p) => p.id === pid)
    if (meta) {
      setRegion(meta.region)
      setPathStyle(meta.pathStyle)
    }
  }

  const handleSave = async () => {
    if (!name.trim()) {
      onNotify('请填写存储源名称', true)
      return
    }
    setSaving(true)
    try {
      const allowed_prefixes = prefixesText
        .split(/[\n,]/)
        .map((s) => s.trim())
        .filter(Boolean)
      const payload: Partial<AssetSource> = {
        name: name.trim(),
        kind,
        provider: kind === 'local' ? 'local' : provider,
        endpoint: endpoint.trim(),
        region: region.trim(),
        bucket: bucket.trim(),
        access_key: accessKey.trim(),
        secret_key: secretKey.trim() || undefined,
        path_style: pathStyle,
        public_acl: publicACL,
        public_base: publicBase.trim(),
        allowed_prefixes,
        upload_prefix: uploadPrefix.trim(),
        read_only: readOnly,
        cdn_presets: cdnPresets.filter((p) => p.name.trim() && p.suffix.trim()),
        is_default: isDefault,
        local_root_path: localRootPath.trim(),
        auto_scan_minutes: autoScanMinutes,
      }
      const saved = isEdit && initial ? await assetsApi.updateSource(initial.id, payload) : await assetsApi.createSource(payload)
      onNotify(isEdit ? '存储源已更新' : '存储源已创建')
      onSaved(saved)
      onClose()
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    } finally {
      setSaving(false)
    }
  }

  const handleTest = async () => {
    if (!initial?.id) return
    setTesting(true)
    try {
      const res = await assetsApi.testSource(initial.id, !readOnly)
      onNotify(res.message || '连接正常')
    } catch (e) {
      onNotify(e instanceof Error ? e.message : String(e), true)
    } finally {
      setTesting(false)
    }
  }

  const providerMeta = S3_PROVIDERS.find((p) => p.id === provider)

  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={isEdit ? '编辑存储源' : '新增存储源'}
      description="配置多个 S3 兼容 OSS 桶或挂载本机大素材目录"
      wide
      footer={
        <div className="flex w-full items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            {isEdit && initial && (
              <>
                <button type="button" className="ui-btn" disabled={testing} onClick={() => void handleTest()}>
                  {testing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <CheckCircle2 className="h-3.5 w-3.5" />}
                  测试连通性
                </button>
                <button type="button" className="ui-btn text-rose-500" onClick={() => onDelete(initial)}>
                  <Trash2 className="h-3.5 w-3.5" /> 删除
                </button>
              </>
            )}
          </div>
          <div className="flex items-center gap-2">
            <button type="button" className="ui-btn" onClick={onClose}>
              取消
            </button>
            <button type="button" className="ui-btn ui-btn-primary" disabled={saving} onClick={() => void handleSave()}>
              {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {isEdit ? '保存更改' : '创建存储源'}
            </button>
          </div>
        </div>
      }
    >
      <div className="space-y-4">
        {!isEdit && (
          <div className="grid grid-cols-2 gap-2">
            <button
              type="button"
              onClick={() => setKind('s3')}
              className={`flex items-center gap-2.5 rounded-lg border px-3 py-2.5 text-left transition ${
                kind === 's3' ? 'border-primary bg-primary-soft text-primary' : 'border-hairline-soft bg-surface hover:bg-surface-strong'
              }`}
            >
              <Cloud className="h-4 w-4 shrink-0" />
              <div>
                <div className="text-sm font-medium">S3 / OSS 对象存储</div>
                <div className="text-xs text-muted">阿里云 OSS、腾讯 COS、R2、七牛、MinIO</div>
              </div>
            </button>
            <button
              type="button"
              disabled={!localAllowed}
              onClick={() => setKind('local')}
              className={`flex items-center gap-2.5 rounded-lg border px-3 py-2.5 text-left transition ${
                kind === 'local' ? 'border-primary bg-primary-soft text-primary' : 'border-hairline-soft bg-surface hover:bg-surface-strong'
              } ${!localAllowed ? 'cursor-not-allowed opacity-50' : ''}`}
            >
              <HardDrive className="h-4 w-4 shrink-0" />
              <div>
                <div className="text-sm font-medium">本机素材卷</div>
                <div className="text-xs text-muted">大视频原片/NAS 盘仅建索引，各机独立绑定路径</div>
              </div>
            </button>
          </div>
        )}

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="显示名称 *">
            <input className="ui-input" value={name} onChange={(e) => setName(e.target.value)} placeholder="如：阿里云封面库 / R2 视频库 / NAS 剪辑盘" />
          </Field>
          {kind === 's3' ? (
            <Field label="服务商预设">
              <select className="ui-input" value={provider} onChange={(e) => applyProvider(e.target.value)}>
                {S3_PROVIDERS.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.label}
                  </option>
                ))}
              </select>
            </Field>
          ) : (
            <Field label="本机根目录路径（仅本机保存，不同步）">
              <div className="flex gap-1.5">
                <input
                  className="ui-input"
                  value={localRootPath}
                  onChange={(e) => setLocalRootPath(e.target.value)}
                  placeholder="如：~/Videos/素材库 或 /mnt/nas/footage"
                />
                <PathPickButton directory current={localRootPath} onPick={setLocalRootPath} />
              </div>
            </Field>
          )}
        </div>

        {kind === 's3' && (
          <>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <Field label="Endpoint *" hint={providerMeta?.hint} className="sm:col-span-2">
                <input className="ui-input" value={endpoint} onChange={(e) => setEndpoint(e.target.value)} placeholder={providerMeta?.hint} />
              </Field>
              <Field label="Region">
                <input className="ui-input" value={region} onChange={(e) => setRegion(e.target.value)} placeholder="auto / cn-hangzhou" />
              </Field>
            </div>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <Field label="Bucket 名称 *">
                <input className="ui-input" value={bucket} onChange={(e) => setBucket(e.target.value)} placeholder="my-media-bucket" />
              </Field>
              <Field label="Access Key *">
                <input className="ui-input" value={accessKey} onChange={(e) => setAccessKey(e.target.value)} placeholder="AKIA..." />
              </Field>
              <Field label={initial?.has_secret ? 'Secret Key（留空保留已有密钥）' : 'Secret Key *'}>
                <input
                  type="password"
                  className="ui-input"
                  value={secretKey}
                  onChange={(e) => setSecretKey(e.target.value)}
                  placeholder={initial?.has_secret ? '••••••••（已加密保存）' : '填写 SecretKey'}
                />
              </Field>
            </div>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <Field label="自定义访问域名 / CDN（可选）" hint="公开读的桶请填访问域名，也可以填桶的默认域名。留空且未开启 public-read 时按私有桶处理，复制和插入笔记的链接只在 Dashbord 内有效">
                <input className="ui-input" value={publicBase} onChange={(e) => setPublicBase(e.target.value)} placeholder="https://cdn.example.com" />
              </Field>
              <Field label="上传路径前缀" hint="支持 {yyyy} {mm} {dd} 占位符">
                <input className="ui-input" value={uploadPrefix} onChange={(e) => setUploadPrefix(e.target.value)} placeholder="assets/{yyyy}/{mm}/" />
              </Field>
            </div>
          </>
        )}

        <Field label="允许纳管的前缀白名单（每行一个，留空表示全桶/全卷）" hint="强烈建议为混用业务的 OSS 桶设置白名单，防止误扫或误删无关文件">
          <textarea
            className="ui-input min-h-[60px] font-mono text-xs"
            value={prefixesText}
            onChange={(e) => setPrefixesText(e.target.value)}
            placeholder={'assets/\ncovers/\nb-roll/'}
          />
        </Field>

        <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft bg-surface px-3">
          <SettingRow title="设为只读存储源" description="只读模式下禁止从素材中心上传与删除远端对象，但可自由打标签与打点">
            <Switch label="设为只读存储源" checked={readOnly} onChange={setReadOnly} />
          </SettingRow>
          <SettingRow title="设为默认上传源" description="点击上传或剪贴板粘贴图片时默认选中的存储源">
            <Switch label="设为默认上传源" checked={isDefault} onChange={setIsDefault} />
          </SettingRow>
          <SettingRow title="自动增量扫描（仅本机生效）" description="定期在后台扫描本存储源的新增与变动文件；目录不可用时跳过并显示错误">
            <select
              className="ui-input w-auto text-xs"
              value={autoScanMinutes}
              onChange={(e) => setAutoScanMinutes(Number(e.target.value) || 0)}
            >
              <option value={0}>关闭</option>
              <option value={15}>每 15 分钟</option>
              <option value={60}>每 1 小时</option>
              <option value={360}>每 6 小时</option>
              <option value={1440}>每天</option>
            </select>
          </SettingRow>
          {kind === 's3' && (
            <>
              <SettingRow title="Path-Style 路径风格" description="Cloudflare R2、MinIO 通常需要开启">
                <Switch label="Path-Style 路径风格" checked={pathStyle} onChange={setPathStyle} />
              </SettingRow>
              <SettingRow title="上传附带 public-read ACL" description="公开图床桶可开启；私有素材桶保持关闭">
                <Switch label="上传附带 public-read ACL" checked={publicACL} onChange={setPublicACL} />
              </SettingRow>
            </>
          )}
        </div>

        {kind === 's3' && (
          <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3">
            <div className="flex items-center justify-between">
              <div>
                <div className="text-xs font-medium text-ink">CDN / 图片处理预设</div>
                <div className="text-[11px] text-muted">复制链接时可一键带出处理参数；标为「缩略图」将在列表优先用于图片加载</div>
              </div>
              <div className="flex items-center gap-1.5">
                {QUICK_CDN_PRESETS[provider] && (
                  <button
                    type="button"
                    className="ui-btn text-xs"
                    onClick={() => setCdnPresets(QUICK_CDN_PRESETS[provider])}
                  >
                    填入 {provider.toUpperCase()} 常用预设
                  </button>
                )}
                <button
                  type="button"
                  className="ui-btn text-xs"
                  onClick={() =>
                    setCdnPresets((prev) => [
                      ...prev,
                      { id: `p-${Date.now()}`, name: 'WebP 压缩', suffix: '?x-oss-process=image/format,webp', kind_filter: 'image' },
                    ])
                  }
                >
                  <Plus className="h-3 w-3" /> 添加
                </button>
              </div>
            </div>
            {cdnPresets.map((p, i) => (
              <div key={p.id} className="grid grid-cols-12 items-center gap-1.5">
                <input
                  className="ui-input col-span-3 text-xs"
                  value={p.name}
                  placeholder="名称"
                  onChange={(e) => setCdnPresets((arr) => arr.map((x, idx) => (idx === i ? { ...x, name: e.target.value } : x)))}
                />
                <input
                  className="ui-input col-span-6 font-mono text-xs"
                  value={p.suffix}
                  placeholder="?x-oss-process=... 或含 {key} 模板"
                  onChange={(e) => setCdnPresets((arr) => arr.map((x, idx) => (idx === i ? { ...x, suffix: e.target.value } : x)))}
                />
                <label className="col-span-2 flex items-center gap-1 text-[11px] text-muted">
                  <input
                    type="checkbox"
                    checked={Boolean(p.is_thumb)}
                    onChange={(e) => setCdnPresets((arr) => arr.map((x, idx) => (idx === i ? { ...x, is_thumb: e.target.checked } : x)))}
                  />
                  缩略图
                </label>
                <button
                  type="button"
                  className="ui-btn col-span-1 justify-center p-1 text-rose-500"
                  onClick={() => setCdnPresets((arr) => arr.filter((_, idx) => idx !== i))}
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            ))}
          </div>
        )}

        {open && initial?.id && <IgnoredKeysBox sourceId={initial.id} onNotify={onNotify} />}
      </div>
    </Dialog>
  )
}
