import { useEffect, useState } from 'react'
import { emitSettingsChanged, moduleSettingsTab, useShell } from '../../shell/context'
import { Field } from '../../ui/forms'
import { Card } from '../../ui/kit'
import { AIStatusCard } from '../../components/settings/AIStatusCard'
import { PaneSaveBar } from '../../components/settings/PaneSaveBar'
import { NOTE_THEMES } from '@workbench-modules/notes/theme'
import { rssApi, type RSSSettings } from './api'
import { YtDlpSettingsSection } from './VideoReader'
import { BooksSettingsCard } from './books/Settings'

/** 设置中心 › 阅读. Reading settings sync with the 阅读 module; the yt-dlp path is per device. */
export function RSSSettingsPane() {
  const { notify } = useShell()
  const [s, setS] = useState<RSSSettings | null>(null)
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    rssApi.settings().then(setS, (e) => notify('读取阅读设置失败：' + e.message, true))
  }, [notify])
  if (!s) return <div className="ui-skeleton h-48 rounded-xl" />
  const set = <K extends keyof RSSSettings>(k: K, v: RSSSettings[K]) => setS((x) => (x ? { ...x, [k]: v } : x))
  const save = async () => {
    setBusy(true)
    try {
      setS(await rssApi.saveSettings(s))
      emitSettingsChanged(moduleSettingsTab('rss'))
      notify('已保存阅读设置')
    } catch (e: any) {
      notify('保存失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="space-y-4">
      <Card title="抓取与保留">
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="刷新间隔（分钟）" hint="后台按这个间隔抓取所有订阅，5 – 1440。推送源不抓取。">
            <input type="number" className="ui-input" min={5} max={1440} value={s.refresh_minutes} onChange={(e) => set('refresh_minutes', Number(e.target.value))} />
          </Field>
          <Field label="文章保留（天）" hint="仅对已读文章生效，超过天数的已读文章会被定期清理；未读、稍后查看与收藏文章永久保留。">
            <input type="number" className="ui-input" min={1} max={3650} value={s.retention_days} onChange={(e) => set('retention_days', Number(e.target.value))} />
          </Field>
        </div>
      </Card>
      <Card title="排版">
        <div className="space-y-4">
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="正文字号">
              <select className="ui-select" value={s.font_size} onChange={(e) => set('font_size', Number(e.target.value))}>
                {[14, 15, 16, 17, 18, 20].map((n) => (
                  <option key={n} value={n}>
                    {n}px
                  </option>
                ))}
              </select>
            </Field>
            <Field label="版心宽度">
              <select className="ui-select" value={s.width} onChange={(e) => set('width', e.target.value as RSSSettings['width'])}>
                <option value="normal">标准</option>
                <option value="wide">宽</option>
              </select>
            </Field>
          </div>
          <Field label="排版主题" hint="与笔记相同的几套排版。">
            <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
              {NOTE_THEMES.map((t) => (
                <button
                  key={t.id}
                  type="button"
                  onClick={() => set('theme', t.id)}
                  className={`flex items-center gap-2 rounded-md border px-2.5 py-2 text-left text-[12px] ${s.theme === t.id ? 'border-primary ring-2 ring-primary/20' : 'border-hairline hover:border-hairline-strong'}`}
                >
                  <span className="flex h-6 w-6 shrink-0 items-center justify-center rounded border border-hairline text-[11px] font-semibold" style={{ background: t.swatch[0], color: t.swatch[1] }}>
                    文
                  </span>
                  <span className="min-w-0">
                    <span className="block font-medium text-ink">{t.label}</span>
                    <span className="block truncate text-muted-soft">{t.hint}</span>
                  </span>
                </button>
              ))}
            </div>
          </Field>
        </div>
      </Card>
      <Card title="乔木精选">
        <Field label="乔木服务地址" hint="乔木精选、译文和改写从这里读取。">
          <input className="ui-input font-mono" value={s.qiaomu_origin} onChange={(e) => set('qiaomu_origin', e.target.value)} />
        </Field>
      </Card>
      <AIStatusCard />
      <YtDlpSettingsSection />
      <BooksSettingsCard />
      <PaneSaveBar saving={busy} onSave={save} label="保存阅读设置" />
    </div>
  )
}
