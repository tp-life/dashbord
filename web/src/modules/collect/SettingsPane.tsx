import { useCallback, useEffect, useRef, useState } from 'react'
import { Bookmark, Download, Loader2, Puzzle, Upload } from 'lucide-react'
import { formatBytes } from '../../api'
import { emitSettingsChanged, moduleSettingsTab, useShell } from '../../shell/context'
import { Dialog, SettingRow, Switch } from '../../ui/forms'
import { Card, Notice } from '../../ui/kit'
import { copyText, COPY_FAILED } from '../../ui/clipboard'
import { bookmarkletCode, collectApi, hotkeyLabel, type CollectImportResult, type CollectLocalSettings } from './api'
import { reloadTags } from './CollectUI'

/** 设置中心 › 收藏: this device's collect settings (none of them sync). Tags stay in the module. */
export function CollectSettingsPane() {
  const { notify, openPanelSettings } = useShell()
  const [cfg, setCfg] = useState<CollectLocalSettings | null>(null)
  const [avail, setAvail] = useState<{ ok: boolean; reason: string }>({ ok: false, reason: '' })
  const [status, setStatus] = useState<{ local: number; local_bytes: number; remote: number; metadata_only: number } | null>(null)
  const [hotkey, setHotkey] = useState('')
  const load = useCallback(() => {
    collectApi.settings().then((r) => {
      setCfg(r.settings)
      setHotkey(r.settings.hotkey)
      setAvail({ ok: r.sync_available, reason: r.sync_unavailable_reason })
    }, () => {})
    collectApi.filesStatus().then(setStatus, () => {})
  }, [])
  useEffect(load, [load])
  const save = async (p: Partial<CollectLocalSettings>) => {
    if (!cfg) return
    try {
      const r = await collectApi.saveSettings({ ...cfg, ...p })
      setCfg(r.settings)
      setAvail({ ok: r.sync_available, reason: r.sync_unavailable_reason })
      window.dispatchEvent(new Event('dashbord:collect-settings'))
      emitSettingsChanged(moduleSettingsTab('collect'))
    } catch (e: any) {
      notify(e.message, true)
    }
  }
  const bm = bookmarkletCode(window.location.origin)
  if (!cfg) return <div className="ui-skeleton h-48 rounded-xl" />
  return (
    <div className="space-y-4">
      <Card title="快速收藏" description="在任意页面按快捷键打开快速收藏，会读取剪贴板里的链接或文字。">
        <SettingRow title="快捷键" description={`当前：${hotkeyLabel(cfg.hotkey)}。在笔记编辑器等输入框中按下时，该输入框自身的快捷键优先（例如删除线）。`}>
          <input className="ui-input ui-input-sm w-36" value={hotkey} onChange={(e) => setHotkey(e.target.value)} onBlur={() => hotkey !== cfg.hotkey && save({ hotkey })} placeholder="mod+shift+s" />
        </SettingRow>
        <SettingRow
          title="书签小工具"
          description="把右侧按钮拖到浏览器书签栏。在任意网页点击它即可收藏当前页面；先选中文字再点，会保存为带出处的文字摘抄。"
        >
          <a
            href={bm}
            onClick={(e) => {
              e.preventDefault()
              notify('请把这个按钮拖到书签栏')
            }}
            className="ui-btn ui-btn-primary cursor-grab"
          >
            <Bookmark className="h-3.5 w-3.5" /> 收藏到 Dashbord
          </a>
          <button type="button" className="ui-btn" onClick={() => copyText(decodeURIComponent(bm)).then((ok) => notify(ok ? '已复制书签代码' : COPY_FAILED, !ok))}>
            复制代码
          </button>
        </SettingRow>
        <SettingRow title="浏览器扩展" description="在 Chrome / Edge 里一键收藏网页、选中文字和链接。扩展下载与令牌在「接入令牌」。">
          <button type="button" className="ui-btn" onClick={() => openPanelSettings('tokens')}>
            <Puzzle className="h-3.5 w-3.5" /> 安装与令牌
          </button>
        </SettingRow>
        <SettingRow title="工作台随机回顾" description="每天在工作台展示一条较早的收藏。">
          <Switch label="随机回顾" checked={cfg.daily_review} onChange={(v) => save({ daily_review: v })} />
        </SettingRow>
      </Card>


      <Card title="文件" description="文件元数据（名称、大小、类型）始终随收藏同步；文件内容默认只在上传它的设备上。本页设置仅对本机生效。">
        {status && (
          <div className="mb-2 text-[12.5px] text-muted">
            本机文件 {status.local} 个（{formatBytes(status.local_bytes)}）· 已同步到云端 {status.remote} 个 · 仅元数据 {status.metadata_only} 个
          </div>
        )}
        {!avail.ok && (
          <Notice tone="info" action={<button type="button" className="ui-btn ui-btn-sm" onClick={() => openPanelSettings('sync')}>同步设置</button>}>
            文件内容同步需要先配置多端同步并勾选「收藏」：{avail.reason}
          </Notice>
        )}
        <SettingRow title="同步文件内容" description="打开后把本机文件加密上传到同步存储（与其他同步数据使用同一把密钥），其他设备打开时按需下载。">
          <Switch label="同步文件内容" checked={cfg.sync_files} disabled={!avail.ok && !cfg.sync_files} onChange={(v) => save({ sync_files: v })} />
        </SettingRow>
        <SettingRow
          title="快照保存图片"
          description="保存网页快照时把正文图片下载到本机（单张不超过 5 MB、每篇不超过 30 MB），原站删图或防盗链也不影响阅读。开启文件同步后图片会随之同步，否则其他设备显示原图地址。"
        >
          <Switch label="快照保存图片" checked={cfg.snapshot_images} onChange={(v) => save({ snapshot_images: v })} />
        </SettingRow>
        <SettingRow title="单文件同步上限" description="超过上限的文件只同步元数据。">
          <input
            type="number"
            min={1}
            className="ui-input ui-input-sm w-24"
            defaultValue={cfg.sync_file_max_mb}
            onBlur={(e) => Number(e.target.value) !== cfg.sync_file_max_mb && save({ sync_file_max_mb: Number(e.target.value) })}
          />
          <span className="text-[12px] text-muted">MB</span>
        </SettingRow>
        <SettingRow title="自动下载小文件" description="其他设备收藏的文件不超过此大小时自动下载到本机；0 表示只在打开时下载。">
          <input
            type="number"
            min={0}
            className="ui-input ui-input-sm w-24"
            defaultValue={cfg.auto_download_max_mb}
            onBlur={(e) => Number(e.target.value) !== cfg.auto_download_max_mb && save({ auto_download_max_mb: Number(e.target.value) })}
          />
          <span className="text-[12px] text-muted">MB</span>
        </SettingRow>
        <SettingRow title="单文件上传上限" description="本机能接收的最大文件。">
          <input
            type="number"
            min={1}
            className="ui-input ui-input-sm w-24"
            defaultValue={cfg.upload_max_mb}
            onBlur={(e) => Number(e.target.value) !== cfg.upload_max_mb && save({ upload_max_mb: Number(e.target.value) })}
          />
          <span className="text-[12px] text-muted">MB</span>
        </SettingRow>
      </Card>
      <TransferCard />
    </div>
  )
}

/** Bookmark import (with a preview) and export. */
function TransferCard() {
  const { notify } = useShell()
  const inputRef = useRef<HTMLInputElement | null>(null)
  const [busy, setBusy] = useState(false)
  const [plan, setPlan] = useState<{ file: File; result: CollectImportResult; folders: { name: string; count: number }[] } | null>(null)
  const [useFolders, setUseFolders] = useState(true)
  const run = async (fn: () => Promise<void>) => {
    setBusy(true)
    try {
      await fn()
    } catch (e: any) {
      notify(`导入失败：${e.message}`, true)
    } finally {
      setBusy(false)
    }
  }
  const preview = (file: File) => run(async () => setPlan({ file, ...(await collectApi.importBookmarks(file, { preview: true })) }))
  const commit = () =>
    plan &&
    run(async () => {
      const r = await collectApi.importBookmarks(plan.file, { folders: useFolders })
      setPlan(null)
      reloadTags()
      notify(`已导入 ${r.result.imported} 条书签`)
    })
  const skipped = plan
    ? ([
        ['已收藏或文件内重复', plan.result.duplicates],
        ['在回收站中', plan.result.trashed],
        ['不是网页链接', plan.result.invalid],
      ] as const).filter(([, n]) => n > 0)
    : []
  return (
    <Card title="导入与导出" description="与浏览器或其他书签工具互相搬运收藏。">
      <SettingRow title="导入书签" description="选择浏览器导出的书签 HTML 文件。已收藏的链接会跳过，不会被覆盖；标题以文件为准，不联网获取。">
        <button type="button" className="ui-btn" disabled={busy} onClick={() => inputRef.current?.click()}>
          {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Upload className="h-3.5 w-3.5" />} 选择文件
        </button>
        <input
          ref={inputRef}
          type="file"
          accept=".html,.htm,text/html"
          hidden
          onChange={(e) => {
            const f = e.target.files?.[0]
            e.target.value = ''
            if (f) preview(f)
          }}
        />
      </SettingRow>
      <SettingRow title="导出" description="书签 HTML 只含带链接的收藏；JSON 含全部字段。两者都不含回收站、网页快照和文件内容，完整恢复请用多端同步里的整机备份。">
        <a className="ui-btn" href="/api/collect/export?format=html">
          <Download className="h-3.5 w-3.5" /> 书签 HTML
        </a>
        <a className="ui-btn" href="/api/collect/export?format=json">
          <Download className="h-3.5 w-3.5" /> JSON
        </a>
      </SettingRow>
      {plan && (
        <Dialog
          title="导入书签"
          description={plan.file.name}
          onClose={() => setPlan(null)}
          footer={
            <>
              <button type="button" className="ui-btn" onClick={() => setPlan(null)}>
                取消
              </button>
              <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !plan.result.imported} onClick={commit}>
                {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 导入 {plan.result.imported} 条
              </button>
            </>
          }
        >
          <div className="space-y-3 text-[13px] text-body">
            <div>
              共 {plan.result.total} 条书签，将新增 {plan.result.imported} 条。
              {skipped.length > 0 && <div className="mt-1 text-muted">跳过：{skipped.map(([label, n]) => `${label} ${n} 条`).join('，')}。</div>}
            </div>
            {plan.folders.length > 0 && (
              <>
                <label className="flex items-center gap-2">
                  <input type="checkbox" checked={useFolders} onChange={(e) => setUseFolders(e.target.checked)} />
                  把 {plan.folders.length} 个文件夹名转为标签
                </label>
                <div className="max-h-40 overflow-y-auto text-[12.5px] text-muted">{plan.folders.map((f) => `${f.name}（${f.count}）`).join('、')}</div>
              </>
            )}
          </div>
        </Dialog>
      )}
    </Card>
  )
}
