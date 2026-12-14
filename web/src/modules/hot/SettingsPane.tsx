import { useCallback, useEffect, useState } from 'react'
import { Plus, Trash2, X } from 'lucide-react'
import { emitSettingsChanged, moduleSettingsTab, useShell } from '../../shell/context'
import { useLiveEvent } from '../../shell/live'
import { Field, SettingRow, Switch } from '../../ui/forms'
import { Card } from '../../ui/kit'
import { hotApi, type HotKeyword, type HotSettings, type HotSourceView } from './api'

/** 设置中心 › 热点: general settings, watch / block words and data sources (all sync with 热点雷达). */
export function HotSettingsPane() {
  const { notify } = useShell()
  const [sources, setSources] = useState<HotSourceView[]>([])
  const [keywords, setKeywords] = useState<HotKeyword[]>([])
  const [settings, setSettings] = useState<HotSettings>({ default_view: 'aggregate', default_category: 'all', dailyhot_base_url: '', retention_days: 7 })
  const [newWord, setNewWord] = useState('')
  const [newKind, setNewKind] = useState<'watch' | 'block'>('watch')
  const [newReddit, setNewReddit] = useState('')
  const [newDailyHot, setNewDailyHot] = useState('')

  const load = useCallback(() => {
    hotApi.sources().then(setSources).catch(() => {})
    hotApi.keywords().then(setKeywords).catch(() => {})
    hotApi.settings().then(setSettings).catch(() => {})
    emitSettingsChanged(moduleSettingsTab('hot'))
  }, [])
  useEffect(() => {
    hotApi.sources().then(setSources).catch(() => {})
    hotApi.keywords().then(setKeywords).catch(() => {})
    hotApi.settings().then(setSettings).catch(() => {})
  }, [])
  useLiveEvent((m) => {
    if (m.type === 'hot.changed') {
      hotApi.sources().then(setSources).catch(() => {})
      hotApi.keywords().then(setKeywords).catch(() => {})
    }
  })
  const saveSettings = () =>
    hotApi.saveSettings(settings).then(
      () => {
        notify('已保存热点设置')
        emitSettingsChanged(moduleSettingsTab('hot'))
      },
      (e) => notify(e.message, true),
    )

  return (
    <div className="space-y-4">
      <Card
        title="通用设置与 DailyHotApi"
        actions={
          <button type="button" onClick={saveSettings} className="ui-btn ui-btn-primary ui-btn-sm">
            保存
          </button>
        }
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="自部署 DailyHotApi 地址（可选）">
            <input
              value={settings.dailyhot_base_url}
              onChange={(e) => setSettings({ ...settings, dailyhot_base_url: e.target.value })}
              placeholder="https://hot-api.example.com"
              className="ui-input"
            />
          </Field>
          <Field label="缓存保留天数">
            <input
              type="number"
              min={1}
              max={30}
              value={settings.retention_days}
              onChange={(e) => setSettings({ ...settings, retention_days: Number(e.target.value) || 7 })}
              className="ui-input"
            />
          </Field>
        </div>
      </Card>

      <Card title="盯梢词与屏蔽词" description="盯梢词会在聚合趋势中高亮标注，屏蔽词会自动隐藏匹配条目">
        <div className="space-y-3">
          <form
            onSubmit={async (e) => {
              e.preventDefault()
              if (!newWord.trim()) return
              try {
                await hotApi.addKeyword(newWord.trim(), newKind)
                setNewWord('')
                load()
              } catch (err: any) {
                notify(err.message, true)
              }
            }}
            className="flex flex-wrap gap-2"
          >
            <select value={newKind} onChange={(e) => setNewKind(e.target.value as 'watch' | 'block')} className="ui-select w-28">
              <option value="watch">盯梢词</option>
              <option value="block">屏蔽词</option>
            </select>
            <input value={newWord} onChange={(e) => setNewWord(e.target.value)} placeholder="输入关键词（不区分大小写）…" className="ui-input min-w-[140px] flex-1" />
            <button type="submit" className="ui-btn ui-btn-primary ui-btn-lg">
              <Plus className="h-3.5 w-3.5" /> 添加
            </button>
          </form>
          <div className="flex flex-wrap gap-1.5">
            {keywords.map((kw) => (
              <span
                key={kw.id}
                className={`inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 text-[12px] font-medium ${
                  kw.kind === 'watch'
                    ? 'bg-tone-warn-soft text-tone-warn ring-1 ring-inset ring-tone-warn-line/80'
                    : 'bg-surface-sunken text-muted line-through ring-1 ring-inset ring-hairline'
                }`}
              >
                {kw.word}
                <button type="button" onClick={() => hotApi.deleteKeyword(kw.id).then(load)} className="hover:text-ink" aria-label="删除关键词">
                  <X className="h-3 w-3" />
                </button>
              </span>
            ))}
            {keywords.length === 0 && <span className="text-[12px] text-muted">尚未添加关键词</span>}
          </div>
        </div>
      </Card>

      <Card
        title="数据源管理"
        flush
        actions={
          <div className="flex flex-wrap gap-2">
            <form
              onSubmit={async (e) => {
                e.preventDefault()
                if (!newReddit.trim()) return
                const id = 'reddit:' + newReddit.trim().replace(/^r\//, '')
                await hotApi.saveSource(id, { id, enabled: true, sort: sources.length })
                setNewReddit('')
                load()
              }}
              className="flex items-center gap-1.5"
            >
              <input value={newReddit} onChange={(e) => setNewReddit(e.target.value)} placeholder="Reddit 子版块" className="ui-input ui-input-sm w-32" />
              <button type="submit" className="ui-btn ui-btn-sm">
                + Reddit
              </button>
            </form>
            <form
              onSubmit={async (e) => {
                e.preventDefault()
                if (!newDailyHot.trim()) return
                const id = 'dailyhot:' + newDailyHot.trim().replace(/^\//, '')
                await hotApi.saveSource(id, { id, enabled: true, sort: sources.length })
                setNewDailyHot('')
                load()
              }}
              className="flex items-center gap-1.5"
            >
              <input value={newDailyHot} onChange={(e) => setNewDailyHot(e.target.value)} placeholder="DailyHot 如 ithome" className="ui-input ui-input-sm w-36" />
              <button type="submit" className="ui-btn ui-btn-sm">
                + DailyHot
              </button>
            </form>
          </div>
        }
      >
        <div className="divide-y divide-hairline-soft px-3.5 sm:px-5">
          {sources.map((sv) => (
            <SettingRow
              key={sv.meta.id}
              title={sv.meta.name}
              description={
                <span>
                  <span className="font-mono">{sv.meta.id}</span> · 默认 {Math.round(sv.meta.default_interval_s / 60)} 分钟
                  {sv.health.open && <span className="ml-2 text-tone-error">· 熔断中：{sv.health.last_error}</span>}
                </span>
              }
            >
              {(sv.meta.id.startsWith('dailyhot:') || sv.meta.id.startsWith('reddit:')) && (
                <button
                  type="button"
                  aria-label={`删除 ${sv.meta.name}`}
                  onClick={() => hotApi.deleteSource(sv.meta.id).then(load)}
                  className="ui-icon-btn h-7 w-7 hover:text-tone-error"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              )}
              <Switch
                label={`启用${sv.meta.name}`}
                checked={sv.config.enabled}
                onChange={async (on) => {
                  await hotApi.saveSource(sv.meta.id, { ...sv.config, enabled: on })
                  load()
                }}
              />
            </SettingRow>
          ))}
        </div>
      </Card>
    </div>
  )
}
