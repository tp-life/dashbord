import { useCallback, useEffect, useMemo, useState } from 'react'
import { Plus, Send, Star, Trash2 } from 'lucide-react'
import { raApi } from './api'
import { extractTemplatePlaceholders } from './prefs'
import { Dialog, Tag, useLiveEvent, useShell } from './runtime'
import type { CommandPlaceholder, QuickCommand } from './types'

interface QuickCommandsPanelProps {
  onSendCommand: (commandText: string) => void
  disabled?: boolean
}

/**
 * 终端快捷命令面板（方案 §2.3 Q20）：
 * - 内置系统、Docker、网络等只读诊断命令，支持自定义、分组、收藏与同步
 * - 点击命令先填入「待确认编辑区」（含运行时占位参数表单），绝不因多行或尾随换行意外立即执行
 * - 敏感参数仅在运行时填入，不落盘
 */
export function QuickCommandsPanel({ onSendCommand, disabled }: QuickCommandsPanelProps) {
  const { notify, confirm } = useShell()
  const [commands, setCommands] = useState<QuickCommand[]>([])
  const [groupFilter, setGroupFilter] = useState('全部')
  const [stagingCmd, setStagingCmd] = useState<QuickCommand | null>(null)
  const [paramValues, setParamValues] = useState<Record<string, string>>({})
  const [stagingDraft, setStagingDraft] = useState('')

  // 新建自定义命令弹窗
  const [createOpen, setCreateOpen] = useState(false)
  const [newName, setNewName] = useState('')
  const [newGroup, setNewGroup] = useState('自定义')
  const [newTemplate, setNewTemplate] = useState('')
  const [newDesc, setNewDesc] = useState('')
  const [newSensitive, setNewSensitive] = useState(false)
  const [newPlaceholders, setNewPlaceholders] = useState<CommandPlaceholder[]>([])

  const load = useCallback(() => {
    raApi
      .listCommands()
      .then((res) => setCommands(res.commands || []))
      .catch(() => {})
  }, [])

  useEffect(() => {
    load()
  }, [load])

  useLiveEvent((ev) => {
    if (ev.type === 'remote-access.changed') load()
  })

  const groups = useMemo(() => {
    const s = new Set<string>(['全部', '收藏'])
    for (const c of commands) {
      if (c.group_name) s.add(c.group_name)
    }
    return Array.from(s)
  }, [commands])

  const filtered = useMemo(
    () =>
      commands.filter((c) => {
        if (groupFilter === '全部') return true
        if (groupFilter === '收藏') return c.favorite
        return c.group_name === groupFilter
      }),
    [commands, groupFilter],
  )

  const renderTemplate = (tpl: string, vals: Record<string, string>) =>
    tpl.replace(/\{\{\s*([a-zA-Z0-9_.-]+)\s*\}\}/g, (_, k) => vals[k] ?? `{{${k}}}`)

  const selectCommand = (c: QuickCommand) => {
    const initVals: Record<string, string> = {}
    for (const ph of c.placeholders || []) {
      initVals[ph.key] = ph.default_value || ''
    }
    setStagingCmd(c)
    setParamValues(initVals)
    // 剔除尾随换行，确保只由用户点击「确认发送」才提交执行。
    setStagingDraft(renderTemplate(c.template, initVals).replace(/[\r\n]+$/, ''))
  }

  const updateParam = (key: string, val: string) => {
    const next = { ...paramValues, [key]: val }
    setParamValues(next)
    if (stagingCmd) {
      setStagingDraft(renderTemplate(stagingCmd.template, next).replace(/[\r\n]+$/, ''))
    }
  }

  const confirmAndSend = () => {
    const text = stagingDraft.trim()
    if (!text) return
    onSendCommand(text + '\n')
    setStagingCmd(null)
    setStagingDraft('')
    setParamValues({})
  }

  const toggleFavorite = async (c: QuickCommand) => {
    try {
      await raApi.saveCommand(c.builtin_key ? null : c.id, {
        ...c,
        favorite: !c.favorite,
      })
      load()
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const saveNewCommand = async () => {
    if (!newName.trim() || !newTemplate.trim()) return
    const phs = extractTemplatePlaceholders(newTemplate, newPlaceholders)
    try {
      await raApi.saveCommand(null, {
        name: newName.trim(),
        group_name: newGroup.trim() || '自定义',
        template: newTemplate,
        description: newDesc.trim(),
        sensitive: newSensitive,
        read_only: false,
        placeholders: phs,
      })
      setCreateOpen(false)
      setNewName('')
      setNewTemplate('')
      setNewDesc('')
      setNewSensitive(false)
      setNewPlaceholders([])
      load()
      notify('已保存自定义快捷命令')
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const removeCommand = (c: QuickCommand) => {
    confirm({
      title: `删除命令 · ${c.name}`,
      description: c.builtin_key ? '将恢复为默认内置命令模板。' : '确定删除该自定义快捷命令吗？',
      confirmLabel: '确认',
      danger: true,
      onConfirm: async () => {
        await raApi.deleteCommand(c.id)
        load()
      },
    })
  }

  return (
    <div className="flex h-full min-h-0 flex-col text-[12px]">
      <div className="flex shrink-0 items-center justify-between border-b border-hairline-soft px-2.5 py-2">
        <span className="font-semibold text-ink">快捷命令</span>
        <button type="button" onClick={() => setCreateOpen(true)} className="ui-btn h-6 px-2 text-[11px]">
          <Plus className="h-3 w-3" /> 新建
        </button>
      </div>

      {/* 分组过滤 */}
      <div className="flex shrink-0 flex-wrap gap-1 border-b border-hairline-soft p-2">
        {groups.map((g) => (
          <button
            key={g}
            type="button"
            onClick={() => setGroupFilter(g)}
            className={`rounded px-2 py-0.5 text-[11px] ${
              groupFilter === g ? 'bg-primary text-on-primary font-medium' : 'bg-surface-sunken text-muted hover:text-ink'
            }`}
          >
            {g}
          </button>
        ))}
      </div>

      {/* 命令列表 */}
      <div className="min-h-0 flex-1 overflow-y-auto divide-y divide-hairline-soft">
        {filtered.map((c) => (
          <div key={c.id} className="group px-2.5 py-2 hover:bg-surface-strong/50">
            <div className="flex items-center justify-between gap-1">
              <button
                type="button"
                onClick={() => selectCommand(c)}
                className="flex min-w-0 flex-1 items-center gap-1.5 text-left font-medium text-ink hover:text-primary"
              >
                <span className="truncate">{c.name}</span>
                {c.read_only && <Tag>只读</Tag>}
                {c.sensitive && <Tag>敏感</Tag>}
              </button>
              <button
                type="button"
                onClick={() => void toggleFavorite(c)}
                className={`rounded p-0.5 ${c.favorite ? 'text-amber-500' : 'text-muted opacity-50 hover:opacity-100'}`}
              >
                <Star className={`h-3.5 w-3.5 ${c.favorite ? 'fill-current' : ''}`} />
              </button>
              {!c.builtin_key && (
                <button
                  type="button"
                  onClick={() => removeCommand(c)}
                  className="rounded p-0.5 text-muted opacity-0 group-hover:opacity-100 hover:text-tone-error"
                >
                  <Trash2 className="h-3 w-3" />
                </button>
              )}
            </div>
            <div className="mt-1 truncate font-mono text-[11px] text-muted">{c.template}</div>
          </div>
        ))}
      </div>

      {/* 待确认编辑区（先预览与填参，用户确认后再发送执行） */}
      <div className="shrink-0 space-y-2 border-t border-hairline bg-surface p-2.5">
        <div className="flex items-center justify-between text-[11px]">
          <span className="font-medium text-ink">
            {stagingCmd ? `待确认：${stagingCmd.name}` : '待确认编辑区（点击上方命令填入）'}
          </span>
          {stagingDraft && (
            <button
              type="button"
              onClick={() => {
                setStagingCmd(null)
                setStagingDraft('')
              }}
              className="text-muted hover:text-ink"
            >
              清空
            </button>
          )}
        </div>
        {stagingCmd?.placeholders && stagingCmd.placeholders.length > 0 && (
          <div className="space-y-1.5">
            {stagingCmd.placeholders.map((ph) => (
              <div key={ph.key} className="flex items-center gap-2">
                <span className="w-20 shrink-0 truncate text-[11px] text-muted">{ph.label || ph.key}</span>
                <input
                  type={ph.secret ? 'password' : 'text'}
                  value={paramValues[ph.key] || ''}
                  onChange={(e) => updateParam(ph.key, e.target.value)}
                  placeholder={`填入 ${ph.key}`}
                  className="ui-input-sm flex-1 font-mono text-[11px]"
                />
              </div>
            ))}
          </div>
        )}
        <textarea
          rows={2}
          value={stagingDraft}
          onChange={(e) => setStagingDraft(e.target.value)}
          placeholder="在此核对命令内容后点击发送，避免误触执行..."
          className="ui-input w-full font-mono text-[11.5px]"
        />
        <button
          type="button"
          disabled={disabled || !stagingDraft.trim()}
          onClick={confirmAndSend}
          className="ui-btn ui-btn-primary w-full justify-center h-7 text-xs disabled:opacity-40"
        >
          <Send className="h-3.5 w-3.5" /> 确认发送到当前终端
        </button>
      </div>

      {/* 新建自定义命令 */}
      <Dialog
        open={createOpen}
        title="新建快捷命令"
        description="建议使用 {{参数名}} 占位符在运行时填入敏感值，避免将口令或令牌明文写入模板。"
        onClose={() => setCreateOpen(false)}
        footer={
          <>
            <button type="button" onClick={() => setCreateOpen(false)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" onClick={() => void saveNewCommand()} className="ui-btn ui-btn-primary">
              保存命令
            </button>
          </>
        }
      >
        <div className="space-y-3 text-[13px]">
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-xs text-muted">名称</label>
              <input value={newName} onChange={(e) => setNewName(e.target.value)} className="ui-input w-full" />
            </div>
            <div>
              <label className="mb-1 block text-xs text-muted">分组</label>
              <input value={newGroup} onChange={(e) => setNewGroup(e.target.value)} className="ui-input w-full" />
            </div>
          </div>
          <div>
            <label className="mb-1 block text-xs text-muted">命令模板</label>
            <textarea
              rows={3}
              value={newTemplate}
              onChange={(e) => {
                const tpl = e.target.value
                setNewTemplate(tpl)
                setNewPlaceholders((prev) => extractTemplatePlaceholders(tpl, prev))
              }}
              placeholder="例如 docker logs --tail {{lines}} {{container}}"
              className="ui-input w-full font-mono text-xs"
            />
          </div>
          {newPlaceholders.length > 0 && (
            <div className="space-y-1.5 rounded-lg border border-hairline-soft bg-surface p-2.5 text-xs">
              <div className="font-medium text-ink">已识别运行时参数（点击命令时弹出填写）</div>
              {newPlaceholders.map((ph, idx) => (
                <div key={ph.key} className="flex items-center justify-between gap-2">
                  <span className="font-mono text-primary">{`{{${ph.key}}}`}</span>
                  <label className="inline-flex cursor-pointer items-center gap-1.5 text-[11px] text-muted">
                    <input
                      type="checkbox"
                      checked={Boolean(ph.secret)}
                      onChange={(e) =>
                        setNewPlaceholders((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, secret: e.target.checked } : item)),
                        )
                      }
                    />
                    <span>敏感值（密码掩码，不落盘）</span>
                  </label>
                </div>
              ))}
            </div>
          )}
          <div>
            <label className="mb-1 block text-xs text-muted">说明（可选）</label>
            <input value={newDesc} onChange={(e) => setNewDesc(e.target.value)} className="ui-input w-full" />
          </div>
          <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-body">
            <input type="checkbox" checked={newSensitive} onChange={(e) => setNewSensitive(e.target.checked)} />
            <span>包含敏感内容（同步时受「凭据加密同步」开关控制）</span>
          </label>
        </div>
      </Dialog>
    </div>
  )
}
