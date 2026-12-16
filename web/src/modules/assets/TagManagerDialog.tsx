import { useEffect, useRef, useState } from 'react'
import { ArrowDown, ArrowUp, Plus, Trash2 } from 'lucide-react'
import type { ConfirmState } from '../../components/ConfirmModal'
import { Dialog } from '../../ui/forms'
import { assetsApi, type AssetSavedFilter, type AssetTag, type AssetTagGroup } from './api'

const message = (e: unknown) => (e instanceof Error ? e.message : String(e))

/** Names that count as the same tag, close to NormalizeTagName on the server. */
const sameName = (a: string, b: string) => norm(a) === norm(b)
const norm = (s: string) => s.normalize('NFKC').trim().replace(/\s+/g, ' ').replace(/^#/, '').trim().toLowerCase()

/** Commits when the picker closes: React's onChange would save every colour on the way. */
function ColorInput({ value, label, onCommit }: { value: string; label: string; onCommit: (color: string) => void }) {
  const ref = useRef<HTMLInputElement | null>(null)
  const commit = useRef(onCommit)
  commit.current = onCommit
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const onChange = () => commit.current(el.value)
    el.addEventListener('change', onChange)
    return () => el.removeEventListener('change', onChange)
  }, [])
  useEffect(() => {
    if (ref.current) ref.current.value = value || '#94a3b8'
  }, [value])
  return (
    <input
      ref={ref}
      type="color"
      defaultValue={value || '#94a3b8'}
      aria-label={label}
      title={label}
      className="h-6 w-6 shrink-0 cursor-pointer rounded border border-hairline-soft bg-transparent p-0.5"
    />
  )
}

/** Text that saves on Enter or when leaving the field; Esc puts the old name back. */
function NameInput({ value, label, strong, onCommit }: { value: string; label: string; strong?: boolean; onCommit: (name: string) => void }) {
  const [text, setText] = useState(value)
  const cancelled = useRef(false)
  useEffect(() => setText(value), [value])
  return (
    <input
      className={`ui-input ui-input-sm h-8 flex-1 text-xs ${strong ? 'min-w-0 font-semibold' : 'min-w-[60%] sm:min-w-0'}`}
      value={text}
      aria-label={label}
      onChange={(e) => setText(e.target.value)}
      onKeyDown={(e) => {
        if (e.nativeEvent.isComposing) return
        if (e.key === 'Enter') e.currentTarget.blur()
        else if (e.key === 'Escape' && text !== value) {
          e.stopPropagation()
          e.nativeEvent.stopImmediatePropagation()
          cancelled.current = true
          e.currentTarget.blur()
        }
      }}
      onBlur={() => {
        const next = text.trim()
        if (cancelled.current || !next) setText(value)
        else if (next !== value) {
          setText(value) // the saved name comes back with the reloaded list
          onCommit(next)
        }
        cancelled.current = false
      }}
    />
  )
}

export function TagManagerDialog({
  groups,
  tags,
  savedFilters,
  onClose,
  onChanged,
  onReplaced,
  onConfirm,
  onNotify,
}: {
  groups: AssetTagGroup[]
  tags: AssetTag[]
  savedFilters: AssetSavedFilter[]
  onClose: () => void
  onChanged: () => void
  /** A rename or merge gave the tag another id; a deletion gives none. */
  onReplaced: (oldId: string, newId: string | null) => void
  onConfirm: (state: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const [busy, setBusy] = useState(false)
  const [find, setFind] = useState('')
  const [tagName, setTagName] = useState('')
  const [tagGroup, setTagGroup] = useState('')
  const [groupName, setGroupName] = useState('')

  const act = async (work: () => Promise<string | void>): Promise<boolean> => {
    if (busy) return false
    setBusy(true)
    try {
      const done = await work()
      if (done) onNotify(done)
      onChanged()
      return true
    } catch (e) {
      onNotify(message(e), true)
      return false
    } finally {
      setBusy(false)
    }
  }

  const filtersWith = (id: string) =>
    savedFilters.filter((f) => Array.isArray(f.query.tag_ids) && (f.query.tag_ids as unknown[]).includes(id))

  const rename = (tag: AssetTag, name: string) =>
    act(async () => {
      const saved = await assetsApi.updateTag(tag.id, { name })
      if (saved.id !== tag.id) onReplaced(tag.id, saved.id)
      return `标签已改名为「${saved.name}」`
    })

  const merge = (tag: AssetTag, into: AssetTag) =>
    onConfirm({
      title: `把「${tag.name}」合并到「${into.name}」`,
      description: `${tag.count ?? 0} 项素材会改用「${into.name}」，「${tag.name}」随后删除。合并后不能自动拆开。`,
      confirmLabel: '合并',
      danger: true,
      onConfirm: async () => {
        await act(async () => {
          const saved = await assetsApi.updateTag(tag.id, { name: into.name })
          onReplaced(tag.id, saved.id)
          return `已合并到「${saved.name}」`
        })
      },
    })

  const onTagName = (tag: AssetTag, name: string) => {
    const twin = tags.find((t) => t.id !== tag.id && sameName(t.name, name))
    if (twin) merge(tag, twin)
    else void rename(tag, name)
  }

  const removeTag = (tag: AssetTag) => {
    const used = filtersWith(tag.id)
    onConfirm({
      title: `删除标签「${tag.name}」`,
      description: `${tag.count ?? 0} 项素材会失去这个标签，素材本身不受影响。`,
      impactTitle: '使用它的智能筛选将不再有结果',
      impactItems: used.map((f) => f.name),
      confirmLabel: '删除标签',
      danger: true,
      onConfirm: async () => {
        await act(async () => {
          await assetsApi.deleteTag(tag.id)
          onReplaced(tag.id, null)
          return '标签已删除'
        })
      },
    })
  }

  const onGroupName = (group: AssetTagGroup, name: string) => {
    const twin = groups.find((g) => g.id !== group.id && sameName(g.name, name))
    const save = () => act(async () => void (await assetsApi.updateTagGroup(group.id, { name })))
    if (!twin) {
      void save()
      return
    }
    onConfirm({
      title: `把分组「${group.name}」并入「${twin.name}」`,
      description: `已经有同名分组，「${group.name}」里的标签会移过去。`,
      confirmLabel: '并入',
      danger: false,
      onConfirm: async () => void (await save()),
    })
  }

  const removeGroup = (group: AssetTagGroup, count: number) =>
    onConfirm({
      title: `删除分组「${group.name}」`,
      description: count ? `里面的 ${count} 个标签会变成自由标签，不会删除。` : '这个分组里没有标签。',
      confirmLabel: '删除分组',
      danger: true,
      onConfirm: async () => {
        await act(async () => {
          await assetsApi.deleteTagGroup(group.id)
          return '分组已删除'
        })
      },
    })

  const moveGroup = (index: number, step: number) =>
    act(async () => {
      const order = [...groups]
      const [g] = order.splice(index, 1)
      order.splice(index + step, 0, g)
      for (const [i, x] of order.entries()) if (x.sort_order !== i) await assetsApi.updateTagGroup(x.id, { sort_order: i })
    })

  const addTag = async () => {
    if (!tagName.trim()) return
    const known = tags.find((t) => sameName(t.name, tagName))
    if (known) {
      onNotify(`标签「${known.name}」已经存在`, true)
      return
    }
    if (await act(async () => void (await assetsApi.createTag({ name: tagName.trim(), group_id: tagGroup })))) setTagName('')
  }

  const addGroup = async () => {
    if (!groupName.trim()) return
    if (groups.some((g) => sameName(g.name, groupName))) {
      onNotify('已有同名分组', true)
      return
    }
    if (await act(async () => void (await assetsApi.createTagGroup({ name: groupName.trim(), sort_order: groups.length })))) setGroupName('')
  }

  const needle = norm(find)
  const shown = needle ? tags.filter((t) => norm(t.name).includes(needle)) : tags
  const known = new Set(groups.map((g) => g.id))
  const sections = [
    ...groups.map((g) => ({ group: g as AssetTagGroup | null, tags: shown.filter((t) => t.group_id === g.id) })),
    { group: null, tags: shown.filter((t) => !known.has(t.group_id)) },
  ].filter((s) => s.tags.length > 0 || (s.group && !needle))

  const submitOnEnter = (run: () => Promise<void>) => (e: React.KeyboardEvent) => {
    if (e.key === 'Enter' && !e.nativeEvent.isComposing) void run()
  }

  return (
    <Dialog
      wide
      mobileFullscreen
      onClose={onClose}
      title="管理标签"
      description="改名会同时更新所有素材和智能筛选；改成已有的名字就是合并。"
      footer={
        <button type="button" className="ui-btn" onClick={onClose}>
          完成
        </button>
      }
    >
      <div className="grid gap-2 sm:grid-cols-2">
        <div className="flex gap-1.5">
          <input
            className="ui-input ui-input-sm h-8 min-w-0 flex-1 text-xs"
            placeholder="新标签名称"
            aria-label="新标签名称"
            value={tagName}
            onChange={(e) => setTagName(e.target.value)}
            onKeyDown={submitOnEnter(addTag)}
          />
          <select className="ui-input ui-input-sm h-8 w-24 text-xs" aria-label="新标签的分组" value={tagGroup} onChange={(e) => setTagGroup(e.target.value)}>
            <option value="">自由标签</option>
            {groups.map((g) => (
              <option key={g.id} value={g.id}>
                {g.name}
              </option>
            ))}
          </select>
          <button type="button" className="ui-btn shrink-0 text-xs" disabled={busy || !tagName.trim()} onClick={() => void addTag()}>
            <Plus className="h-3 w-3" /> 标签
          </button>
        </div>
        <div className="flex gap-1.5">
          <input
            className="ui-input ui-input-sm h-8 min-w-0 flex-1 text-xs"
            placeholder="新分组名称"
            aria-label="新分组名称"
            value={groupName}
            onChange={(e) => setGroupName(e.target.value)}
            onKeyDown={submitOnEnter(addGroup)}
          />
          <button type="button" className="ui-btn shrink-0 text-xs" disabled={busy || !groupName.trim()} onClick={() => void addGroup()}>
            <Plus className="h-3 w-3" /> 分组
          </button>
        </div>
      </div>
      {tags.length > 12 && (
        <input className="ui-input ui-input-sm h-8 text-xs" placeholder="查找标签" aria-label="查找标签" value={find} onChange={(e) => setFind(e.target.value)} />
      )}

      {sections.map(({ group, tags: list }) => {
        const index = group ? groups.indexOf(group) : -1
        return (
          <section key={group?.id ?? 'free'} className="rounded-lg border border-hairline-soft">
            <div className="flex items-center gap-1.5 border-b border-hairline-soft bg-surface px-2.5 py-1.5">
              {group ? (
                <>
                  <ColorInput value={group.color} label={`分组「${group.name}」的颜色`} onCommit={(color) => void act(async () => void (await assetsApi.updateTagGroup(group.id, { color })))} />
                  <NameInput strong value={group.name} label="分组名称" onCommit={(name) => onGroupName(group, name)} />
                  <button type="button" className="ui-icon-btn h-7 w-7" aria-label="分组上移" title="上移" disabled={busy || index === 0} onClick={() => void moveGroup(index, -1)}>
                    <ArrowUp className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    className="ui-icon-btn h-7 w-7"
                    aria-label="分组下移"
                    title="下移"
                    disabled={busy || index === groups.length - 1}
                    onClick={() => void moveGroup(index, 1)}
                  >
                    <ArrowDown className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    className="ui-icon-btn h-7 w-7 hover:text-rose-500"
                    aria-label={`删除分组 ${group.name}`}
                    title="删除分组"
                    onClick={() => removeGroup(group, tags.filter((t) => t.group_id === group.id).length)}
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </>
              ) : (
                <span className="py-1 text-xs font-semibold text-ink">自由标签</span>
              )}
            </div>
            {list.length === 0 ? (
              <div className="px-3 py-2 text-xs text-muted">还没有标签</div>
            ) : (
              <ul className="divide-y divide-hairline-soft">
                {list.map((t) => (
                  <li key={t.id} className="flex flex-wrap items-center gap-1.5 px-2.5 py-1.5 text-xs sm:flex-nowrap">
                    <ColorInput value={t.color} label={`标签「${t.name}」的颜色`} onCommit={(color) => void act(async () => void (await assetsApi.updateTag(t.id, { color })))} />
                    <NameInput value={t.name} label="标签名称" onCommit={(name) => onTagName(t, name)} />
                    <span className="w-12 shrink-0 text-right text-muted">{t.count ?? 0} 项</span>
                    <select
                      className="ui-input ui-input-sm h-8 w-24 shrink-0 text-xs"
                      aria-label={`标签「${t.name}」的分组`}
                      value={known.has(t.group_id) ? t.group_id : ''}
                      onChange={(e) => void act(async () => void (await assetsApi.updateTag(t.id, { group_id: e.target.value })))}
                    >
                      <option value="">自由标签</option>
                      {groups.map((g) => (
                        <option key={g.id} value={g.id}>
                          {g.name}
                        </option>
                      ))}
                    </select>
                    <select
                      className="ui-input ui-input-sm h-8 w-24 shrink-0 text-xs"
                      aria-label={`把标签「${t.name}」合并到`}
                      value=""
                      disabled={tags.length < 2}
                      onChange={(e) => {
                        const into = tags.find((x) => x.id === e.target.value)
                        if (into) merge(t, into)
                      }}
                    >
                      <option value="">合并到…</option>
                      {tags
                        .filter((x) => x.id !== t.id)
                        .map((x) => (
                          <option key={x.id} value={x.id}>
                            {x.name}
                          </option>
                        ))}
                    </select>
                    <button type="button" className="ui-icon-btn h-7 w-7 shrink-0 hover:text-rose-500" aria-label={`删除标签 ${t.name}`} title="删除标签" onClick={() => removeTag(t)}>
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </section>
        )
      })}
      {needle && sections.length === 0 && <div className="py-4 text-center text-xs text-muted">没有匹配的标签</div>}
    </Dialog>
  )
}
