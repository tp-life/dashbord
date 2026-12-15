import { useEffect, useRef, useState } from 'react'
import { ArrowDown, ArrowUp, Loader2, Pin, SlidersHorizontal, Terminal } from 'lucide-react'
import { api } from '../../../api'
import type {
  HostActionsPrefs,
  HostActionsSettings,
  HostExtensionKey,
  HostExtensionVisibilityMode,
  InitScript,
} from '../../../types'
import { Dialog, Switch } from '../../../ui/forms'
import { Pill, Segmented, Tag } from '../../../ui/kit'
import {
  DEFAULT_HOST_ACTIONS_SETTINGS,
  HOST_BUILTIN_ACTIONS,
  HOST_EXTENSION_MAP,
} from '../hostActions'

interface Props {
  open: boolean
  settings: HostActionsSettings
  scripts: InitScript[]
  onClose: () => void
  onSaved: (next: HostActionsSettings) => void
  onScriptsChanged: () => void
  onNotify: (msg: string, isError?: boolean) => void
}

export function HostActionsModal({
  open,
  settings,
  scripts,
  onClose,
  onSaved,
  onScriptsChanged,
  onNotify,
}: Props) {
  const [draft, setDraft] = useState<HostActionsPrefs>(settings.prefs)
  const [saving, setSaving] = useState(false)
  const [pinBusyId, setPinBusyId] = useState<string | null>(null)
  const wasOpenRef = useRef(false)

  useEffect(() => {
    if (open && !wasOpenRef.current) {
      setDraft({
        extensions: { ...DEFAULT_HOST_ACTIONS_SETTINGS.prefs.extensions, ...(settings.prefs?.extensions || {}) },
        extension_order: [...(settings.prefs?.extension_order || DEFAULT_HOST_ACTIONS_SETTINGS.prefs.extension_order)],
        pinned_builtin: [...(settings.prefs?.pinned_builtin || [])],
      })
    }
    wasOpenRef.current = open
  }, [open, settings])

  const setExtMode = (key: HostExtensionKey, mode: HostExtensionVisibilityMode) => {
    setDraft((prev) => ({
      ...prev,
      extensions: { ...prev.extensions, [key]: mode },
    }))
  }

  const moveExt = (idx: number, delta: -1 | 1) => {
    setDraft((prev) => {
      const next = [...prev.extension_order]
      const target = idx + delta
      if (target < 0 || target >= next.length) return prev
      ;[next[idx], next[target]] = [next[target], next[idx]]
      return { ...prev, extension_order: next }
    })
  }

  const toggleBuiltin = (id: string) => {
    setDraft((prev) => {
      const has = prev.pinned_builtin.includes(id)
      const next = has ? prev.pinned_builtin.filter((x) => x !== id) : [...prev.pinned_builtin, id]
      return { ...prev, pinned_builtin: next }
    })
  }

  const effectiveFor = (key: HostExtensionKey): boolean => {
    const mode = draft.extensions[key] || 'auto'
    if (mode === 'show') return true
    if (mode === 'hide') return false
    const conn = HOST_EXTENSION_MAP[key].connector
    return conn ? Boolean(settings.connector_states?.[conn]) : true
  }

  const handleSave = async () => {
    setSaving(true)
    try {
      const res = await api<HostActionsSettings>('/api/settings/host-actions', {
        method: 'PUT',
        body: JSON.stringify(draft),
      })
      onSaved(res)
      onNotify('快捷操作配置已保存')
      onClose()
    } catch (e: any) {
      onNotify(e.message || '保存失败', true)
    } finally {
      setSaving(false)
    }
  }

  const handleToggleScriptPin = async (sc: InitScript, nextPinned: boolean, nextMode?: 'task' | 'terminal') => {
    setPinBusyId(sc.id)
    try {
      await api(`/api/init-scripts/${sc.id}/quick`, {
        method: 'PATCH',
        body: JSON.stringify({
          pinned_to_host_menu: nextPinned,
          exec_mode: nextMode || sc.exec_mode || 'task',
        }),
      })
      onScriptsChanged()
    } catch (e: any) {
      onNotify(e.message || '更新脚本钉选失败', true)
    } finally {
      setPinBusyId(null)
    }
  }

  const pinnedScripts = scripts.filter((s) => s.pinned_to_host_menu)
  const otherScripts = scripts.filter((s) => !s.pinned_to_host_menu)

  return (
    <Dialog
      open={open}
      wide
      title="快捷操作管理"
      description="自定义机器页行菜单钉选项与内置扩展显隐策略。已安装在机器上的组件始终会在状态标签与工作台中可见。"
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button type="button" disabled={saving} onClick={handleSave} className="ui-btn ui-btn-primary">
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存配置
          </button>
        </>
      }
    >
      {/* Section 1: Built-in Extensions Visibility & Order */}
      <section className="space-y-2.5">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2 text-[13px] font-semibold text-ink">
            <SlidersHorizontal className="h-3.5 w-3.5 text-muted" />
            内置扩展能力显隐与排序
          </div>
          <span className="text-[11.5px] text-muted">「自动」模式下未启用对应连接器时默认折叠</span>
        </div>

        <div className="divide-y divide-hairline-soft overflow-hidden rounded-xl border border-hairline bg-surface/50">
          {draft.extension_order.map((key, idx) => {
            const meta = HOST_EXTENSION_MAP[key]
            if (!meta) return null
            const connEnabled = meta.connector ? Boolean(settings.connector_states?.[meta.connector]) : true
            const effective = effectiveFor(key)
            return (
              <div key={key} className="flex flex-wrap items-center justify-between gap-3 px-3.5 py-2.5">
                <div className="flex min-w-0 flex-1 items-center gap-2.5">
                  <div className="flex flex-col gap-0.5">
                    <button
                      type="button"
                      disabled={idx === 0}
                      onClick={() => moveExt(idx, -1)}
                      title="上移"
                      className="rounded p-0.5 text-muted hover:bg-surface-strong hover:text-ink disabled:opacity-25"
                    >
                      <ArrowUp className="h-3 w-3" />
                    </button>
                    <button
                      type="button"
                      disabled={idx === draft.extension_order.length - 1}
                      onClick={() => moveExt(idx, 1)}
                      title="下移"
                      className="rounded p-0.5 text-muted hover:bg-surface-strong hover:text-ink disabled:opacity-25"
                    >
                      <ArrowDown className="h-3 w-3" />
                    </button>
                  </div>
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-[13px] font-medium text-ink">{meta.label}</span>
                      <Tag>
                        {meta.connectorLabel}：{connEnabled ? '已启用' : '未启用'}
                      </Tag>
                      <Pill tone={effective ? 'ok' : 'neutral'} dot>
                        {effective ? '显示' : '折叠'}
                      </Pill>
                    </div>
                    <div className="mt-0.5 truncate text-[12px] text-muted">{meta.description}</div>
                  </div>
                </div>
                <Segmented<HostExtensionVisibilityMode>
                  value={draft.extensions[key] || 'auto'}
                  onChange={(v) => setExtMode(key, v)}
                  options={[
                    { value: 'auto', label: '自动' },
                    { value: 'show', label: '显示' },
                    { value: 'hide', label: '隐藏' },
                  ]}
                />
              </div>
            )
          })}
        </div>
      </section>

      {/* Section 2: Row Menu Built-in Pinned Actions */}
      <section className="space-y-2.5 pt-2">
        <div className="text-[13px] font-semibold text-ink">行菜单钉选快捷项</div>
        <div className="divide-y divide-hairline-soft overflow-hidden rounded-xl border border-hairline bg-surface/50">
          {HOST_BUILTIN_ACTIONS.map((item) => {
            const checked = draft.pinned_builtin.includes(item.id)
            return (
              <div key={item.id} className="flex items-center justify-between gap-4 px-3.5 py-2.5">
                <div className="min-w-0">
                  <div className="text-[13px] font-medium text-ink">{item.label}</div>
                  <div className="mt-0.5 text-[12px] text-muted">{item.description}</div>
                </div>
                <Switch checked={checked} onChange={() => toggleBuiltin(item.id)} label={item.label} />
              </div>
            )
          })}
        </div>
      </section>

      {/* Section 3: Pinned Scripts & Custom Quick Commands */}
      <section className="space-y-2.5 pt-2">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
            <Pin className="h-3.5 w-3.5 text-muted" />
            钉选的初始化脚本 / 自定义快捷命令
          </div>
          <span className="text-[11.5px] text-muted">
            已钉选 {pinnedScripts.length} 个（即时生效）
          </span>
        </div>
        <div className="max-h-56 divide-y divide-hairline-soft overflow-y-auto rounded-xl border border-hairline bg-surface/50">
          {[...pinnedScripts, ...otherScripts].map((sc) => {
            const pinned = Boolean(sc.pinned_to_host_menu)
            const busy = pinBusyId === sc.id
            return (
              <div key={sc.id} className="flex flex-wrap items-center justify-between gap-3 px-3.5 py-2">
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <span className="truncate text-[13px] font-medium text-ink">{sc.name}</span>
                    <Tag>{sc.category === 'builtin' ? '内置' : '自定义'}</Tag>
                  </div>
                  {sc.description && (
                    <div className="mt-0.5 truncate text-[11.5px] text-muted">{sc.description}</div>
                  )}
                </div>
                <div className="flex items-center gap-2">
                  {pinned && (
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() =>
                        handleToggleScriptPin(sc, true, sc.exec_mode === 'terminal' ? 'task' : 'terminal')
                      }
                      title="切换执行方式（后台任务 / 发送至终端）"
                      className="ui-btn h-7 px-2 text-[11.5px]"
                    >
                      <Terminal className="h-3 w-3" />
                      {sc.exec_mode === 'terminal' ? '发往终端' : '后台任务'}
                    </button>
                  )}
                  <Switch
                    checked={pinned}
                    busy={busy}
                    onChange={(v) => handleToggleScriptPin(sc, v)}
                    label={`钉选 ${sc.name}`}
                  />
                </div>
              </div>
            )
          })}
          {scripts.length === 0 && (
            <div className="px-4 py-6 text-center text-[12px] text-muted">
              暂无脚本，可在「初始化脚本」页新增自定义命令
            </div>
          )}
        </div>
      </section>
    </Dialog>
  )
}
