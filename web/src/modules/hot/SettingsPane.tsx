import { useCallback, useEffect, useState } from 'react'
import { Plus, Trash2, X } from 'lucide-react'
import { emitSettingsChanged, moduleSettingsTab, useShell } from '../../shell/context'
import { useLiveEvent } from '../../shell/live'
import { Field, SettingRow, Switch } from '../../ui/forms'
import { Card, Notice } from '../../ui/kit'
import { agoUnix, hotApi, type HotKeyword, type HotSettings, type HotSourceView } from './api'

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

  const [error, setError] = useState('')

  const fetchLists = useCallback(
    () =>
      Promise.all([hotApi.sources(), hotApi.keywords()]).then(
        ([src, kw]) => {
          setSources(src)
          setKeywords(kw)
          setError('')
        },
        (e) => setError(e.message),
      ),
    [],
  )
  useEffect(() => {
    fetchLists()
    hotApi.settings().then(setSettings, (e) => setError(e.message))
  }, [fetchLists])
  // Samples arrive in the background; only the lists follow them, not the form being edited.
  useLiveEvent((m) => {
    if (m.type === 'hot.changed') fetchLists()
  })
  /** Runs a change, reports a failure and reloads either way, so switches show the stored state. */
  const change = async (fn: () => Promise<unknown>): Promise<boolean> => {
    try {
      await fn()
      emitSettingsChanged(moduleSettingsTab('hot'))
      return true
    } catch (e: any) {
      notify(e.message, true)
      return false
    } finally {
      fetchLists()
    }
  }
  const addSource = (id: string) => change(() => hotApi.saveSource(id, { id, enabled: true, sort: Math.max(-1, ...sources.map((s) => s.config.sort)) + 1 }))
  const saveSettings = () =>
    hotApi.saveSettings(settings).then(
      (saved) => {
        setSettings(saved)
        notify('已保存热点设置')
        emitSettingsChanged(moduleSettingsTab('hot'))
      },
      (e) => notify(e.message, true),
    )

  return (
    <div className="space-y-4">
      {error && (
        <Notice
          tone="error"
          action={
            <button type="button" onClick={fetchLists} className="ui-btn ui-btn-sm">
              重试
            </button>
          }
        >
          加载失败：{error}
        </Notice>
      )}
      <Card
        title="通用设置与 DailyHotApi"
        actions={
          <button type="button" onClick={saveSettings} className="ui-btn ui-btn-primary ui-btn-sm">
            保存
          </button>
        }
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="默认视图">
            <select value={settings.default_view} onChange={(e) => setSettings({ ...settings, default_view: e.target.value as HotSettings['default_view'] })} className="ui-select">
              <option value="aggregate">聚合趋势</option>
              <option value="sources">分源榜单</option>
            </select>
          </Field>
          <Field label="默认分类">
            <select value={settings.default_category} onChange={(e) => setSettings({ ...settings, default_category: e.target.value as HotSettings['default_category'] })} className="ui-select">
              <option value="all">全部</option>
              <option value="tech">技术</option>
              <option value="general">综合</option>
            </select>
          </Field>
          <Field label="自部署 DailyHotApi 地址（可选）">
            <input
              value={settings.dailyhot_base_url}
              onChange={(e) => setSettings({ ...settings, dailyhot_base_url: e.target.value })}
              placeholder="https://hot-api.example.com"
              className="ui-input"
            />
          </Field>
          <Field label="历史保留天数" hint="1–30 天，决定历史热点和搜索能回看多久">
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

      <Card title="盯梢词与屏蔽词" description="盯梢词会高亮标注，屏蔽词会隐藏匹配条目。英文按整词匹配（Go 不会命中 Google），中文按包含匹配">
        <div className="space-y-3">
          <form
            onSubmit={async (e) => {
              e.preventDefault()
              if (newWord.trim() && (await change(() => hotApi.addKeyword(newWord.trim(), newKind)))) setNewWord('')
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
                <button type="button" onClick={() => change(() => hotApi.deleteKeyword(kw.id))} className="hover:text-ink" aria-label="删除关键词">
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
                const name = newReddit.trim().replace(/^\/?r\//, '')
                if (name && (await addSource('reddit:' + name))) setNewReddit('')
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
                const route = newDailyHot.trim().replace(/^\//, '')
                if (route && (await addSource('dailyhot:' + route))) setNewDailyHot('')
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
                  <span className="font-mono">{sv.meta.id}</span>
                  {sv.state.last_ok_at > 0 ? ` · 上次成功 ${agoUnix(sv.state.last_ok_at)}，${sv.state.item_count} 条` : sv.config.enabled ? ' · 还没有成功抓取过' : ''}
                  {sv.state.last_error && (
                    <span className="block text-tone-error">
                      上次抓取失败：{sv.state.last_error}
                      {sv.health.open && sv.health.open_until && `，${new Date(sv.health.open_until).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })} 后重试`}
                    </span>
                  )}
                </span>
              }
            >
              <select
                aria-label={`${sv.meta.name}的抓取间隔`}
                value={sv.config.interval_s || 0}
                onChange={(e) => change(() => hotApi.saveSource(sv.meta.id, { ...sv.config, interval_s: Number(e.target.value) }))}
                className="ui-select h-8 w-auto text-[12px]"
              >
                <option value={0}>默认（{Math.round(sv.meta.default_interval_s / 60)} 分钟）</option>
                {[...new Set([600, 900, 1800, 3600, 10800, 21600, ...(sv.config.interval_s ? [sv.config.interval_s] : [])])]
                  .sort((a, b) => a - b)
                  .map((s) => (
                    <option key={s} value={s}>
                      {s < 3600 ? `${Math.round(s / 60)} 分钟` : `${+(s / 3600).toFixed(1)} 小时`}
                    </option>
                  ))}
              </select>
              {!sv.meta.builtin && (
                <button
                  type="button"
                  aria-label={`删除 ${sv.meta.name}`}
                  onClick={() => change(() => hotApi.deleteSource(sv.meta.id))}
                  className="ui-icon-btn h-7 w-7 hover:text-tone-error"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              )}
              <Switch
                label={`启用${sv.meta.name}`}
                checked={sv.config.enabled}
                onChange={(on) => change(() => hotApi.saveSource(sv.meta.id, { ...sv.config, enabled: on }))}
              />
            </SettingRow>
          ))}
        </div>
      </Card>
    </div>
  )
}
