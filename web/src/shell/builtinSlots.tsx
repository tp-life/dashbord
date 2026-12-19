import { useEffect, useState, type FormEvent } from 'react'
import { Loader2, NotebookPen } from 'lucide-react'
import { shellBroker } from './broker'
import { useShell } from './context'
import { useFeatures } from './features'
import { openLink, useLiveEvent } from './live'

function QuickNoteDrawerForm({
  defaultTitle,
  defaultBody,
  sourceLabel,
  callerId,
  onDone,
}: {
  defaultTitle: string
  defaultBody: string
  sourceLabel: string
  callerId: string
  onDone: () => void
}) {
  const { notify } = useShell()
  const [title, setTitle] = useState(defaultTitle)
  const [body, setBody] = useState(defaultBody)
  const [saving, setSaving] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!title.trim() || !body.trim()) return
    setSaving(true)
    try {
      const note = await shellBroker.call<{ id?: string; title?: string }>(
        'notes.create.v1',
        { title: title.trim(), markdown: body },
        { callerId },
      )
      notify(`已通过能力总线创建笔记「${note?.title || title.trim()}」`, {
        link: note?.id ? { module: 'notes', tab: note.id } : { module: 'notes' },
        actionLabel: '打开笔记',
      })
      onDone()
    } catch (err: any) {
      notify(`保存笔记失败：${err?.message || String(err)}`, true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <form onSubmit={submit} className="flex h-full flex-col gap-3.5 text-[13px]">
      <div className="rounded-lg border border-hairline bg-surface px-3 py-2 text-[12px] text-muted">
        能力路由：<code className="font-mono text-primary">{callerId} → notes.create.v1</code>（{sourceLabel}）
      </div>
      <div>
        <label className="ui-label" htmlFor="slot-note-title">
          笔记标题
        </label>
        <input
          id="slot-note-title"
          required
          value={title}
          onChange={(e) => setTitle(e.target.value)}
          className="ui-input"
        />
      </div>
      <div className="flex min-h-0 flex-1 flex-col">
        <label className="ui-label" htmlFor="slot-note-body">
          Markdown 正文与批注
        </label>
        <textarea
          id="slot-note-body"
          required
          rows={12}
          value={body}
          onChange={(e) => setBody(e.target.value)}
          className="ui-input min-h-[240px] flex-1 resize-y py-2 font-mono text-[12.5px] leading-relaxed"
        />
      </div>
      <div className="flex justify-end gap-2 border-t border-hairline pt-3">
        <button type="button" onClick={onDone} className="ui-btn">
          取消
        </button>
        <button type="submit" disabled={saving || !title.trim() || !body.trim()} className="ui-btn ui-btn-primary">
          {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <NotebookPen className="h-3.5 w-3.5" />}
          经能力总线保存笔记
        </button>
      </div>
    </form>
  )
}

/**
 * Mounts once at the shell root to:
 * 1. Keep `shellBroker` synchronized with per-device feature switches & live SSE invalidations;
 * 2. Register first-party cross-module slot contributions (e.g. `notes` contributing the
 *    top-level `HostDrawer` quick-excerpt composer into `rss.article.actions` & `collect.item.actions`).
 */
export function BuiltinSlotBridge() {
  const { enabled } = useFeatures()
  const { ui, notify } = useShell()

  useEffect(() => {
    shellBroker.setModuleEnabledCheck((id) => enabled(id))
  }, [enabled])

  useEffect(() => {
    void shellBroker.refreshTopology()
  }, [enabled])

  useLiveEvent((m) => {
    if (m.type === 'summary.invalidate' || m.type === 'plugins.changed' || m.type === 'connectors.changed' || m.type === 'reset') {
      void shellBroker.refreshTopology()
    }
  })

  useEffect(() => {
    const cleanups: (() => void)[] = []

    // 1. Notes injects "速记摘录抽屉" into RSS Reader (`rss.article.actions`) — uses Phase 1 HostDrawer + Phase 2 Broker!
    cleanups.push(
      shellBroker.contributeAction<{
        articleId: string
        title: string
        url?: string
        feedTitle?: string
        body?: string
      }>({
        id: 'quick-excerpt-drawer',
        contributorId: 'notes',
        target: 'rss.article.actions',
        label: '速记摘录抽屉',
        title: '打开顶层速记抽屉，批注并经 notes.create.v1 保存笔记',
        icon: 'notebook-pen',
        run: (payload) => {
          const plain = (payload?.body || '')
            .replace(/<[^>]+>/g, ' ')
            .replace(/\s+/g, ' ')
            .trim()
            .slice(0, 600)
          const mdLines = [
            payload?.url ? `> 来源：[${payload.feedTitle || payload.title}](${payload.url})` : `> 来源：${payload?.feedTitle || '阅读器'}`,
            '',
            plain ? `> ${plain}${plain.length >= 600 ? '…' : ''}` : '',
            '',
            '## 阅读批注',
            '',
            '- ',
          ].filter((l, idx) => !(l === '' && idx === 2 && !plain))

          ui.openDrawer({
            title: '速记摘录到笔记',
            subtitle: payload?.feedTitle ? `${payload.feedTitle} · 顶层抽屉委托 (ctx.ui.openDrawer)` : '跨模块插槽注入动作',
            width: 480,
            render: ({ close }) => (
              <QuickNoteDrawerForm
                defaultTitle={`摘录：${payload?.title || '未命名文章'}`}
                defaultBody={mdLines.join('\n')}
                sourceLabel="阅读器插槽 rss.article.actions"
                callerId="rss"
                onDone={close}
              />
            ),
          })
        },
      }),
    )

    // 2. Collect injects quick snapshot action into RSS Reader (`rss.article.actions`) via `collect.quick_save.v1`
    cleanups.push(
      shellBroker.contributeAction<{
        articleId: string
        title: string
        url?: string
        feedTitle?: string
      }>({
        id: 'clip-article-snapshot',
        contributorId: 'collect',
        target: 'rss.article.actions',
        label: '收入收藏夹',
        title: '经能力总线 collect.quick_save.v1 快速收入收藏夹',
        icon: 'bookmark',
        when: (p) => Boolean(p?.url),
        run: async (payload) => {
          const res = await shellBroker.call<{ item?: { id: string; title: string }; existed?: boolean }>(
            'collect.quick_save.v1',
            {
              kind: 'link',
              url: payload.url,
              title: payload.title,
              source: `rss:${payload.articleId}`,
              note: payload.feedTitle ? `来自阅读订阅「${payload.feedTitle}」` : '',
            },
            { callerId: 'rss' },
          )
          notify(res?.existed ? '该文章已在收藏夹中' : `已通过能力总线收藏「${payload.title}」`, {
            onClick: () => openLink({ module: 'collect', ref: res?.item?.id }),
            actionLabel: '查看收藏',
          })
        },
      }),
    )

    // 3. Notes injects structured synthesis drawer into Collect page header (`collect.item.actions`)
    cleanups.push(
      shellBroker.contributeAction<{ filterLabel?: string; count?: number }>({
        id: 'collect-to-note',
        contributorId: 'notes',
        target: 'collect.item.actions',
        label: '整理灵感笔记',
        title: '打开顶层抽屉整理当前收藏视图的灵感并写入笔记模块',
        icon: 'notebook-pen',
        run: (payload) => {
          const scope = payload?.filterLabel || '全部收藏'
          ui.openDrawer({
            title: '从收藏夹整理灵感笔记',
            subtitle: `${scope} · 跨模块插槽 collect.item.actions`,
            width: 480,
            render: ({ close }) => (
              <QuickNoteDrawerForm
                defaultTitle={`收藏整理：${scope}`}
                defaultBody={`> 整理自收藏视图：**${scope}**\n\n## 核心要点\n\n- \n`}
                sourceLabel="收藏夹插槽 collect.item.actions"
                callerId="collect"
                onDone={close}
              />
            ),
          })
        },
      }),
    )

    return () => {
      cleanups.forEach((fn) => fn())
    }
  }, [notify, ui])

  return null
}
