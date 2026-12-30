/** 进展摘要仅在当前对话框内生成与编辑。用户明确保存后才提交给笔记能力，临时请求和版本不随项目同步。 */
import { AIReviewButton, streamProjectAI, useAIInvalidation, type AIApproval } from './AIReview'
import { useLayoutEffect, useRef, useState } from 'react'
import { BookPlus, Copy, FilePlus2, Loader2, Sparkles } from 'lucide-react'
import { useShell } from './runtime'
import { useFeatures } from './runtime'
import { openLink } from './runtime'
import { copyText, COPY_FAILED } from './runtime'
import { Dialog } from './runtime'
import { Segmented } from './runtime'
import { useResourceSuspension } from './useResourceVisibility'
import { notesLink } from './notesLink'
import { operationId } from './taskRequests'
import { projectsApi, projectAiApi, type HubProject } from './api'

/** 接收项目对象和关闭回调，返回摘要编辑窗。生成与笔记保存分别确认，错误留在窗口内。 */
export function ProjectSummaryDialog({
  project,
  onClose,
}: {
  project: HubProject
  onClose: () => void
}) {
  const { notify } = useShell()
  const notesEnabled = useFeatures().enabled('notes')
  const [days, setDays] = useState<'7' | '14' | '30'>('7')
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [saving, setSaving] = useState(false)
  const [err, setErr] = useState('')
  const abortRef = useRef<AbortController | null>(null)

  const epoch = useRef(0)
  const writing = useRef(false)
  const creation = useRef<{ id: string; title: string } | null>(null)
  const appendVersion = useRef('')
  const [appended, setAppended] = useState(false)

  /** 无参数或返回值。只有用户改变正文或重新生成时才开始新的创建和追加意图，午夜过后重试仍沿用旧标题。 */
  const resetIntent = () => {
    creation.current = null
    appendVersion.current = ''
    setAppended(false)
  }

  /** 无参数，无返回值。权限、主笔记或日期范围变化立即废弃旧流和旧写入回执，不能把旧摘要写给新的项目。 */
  const discard = () => {
    epoch.current++
    abortRef.current?.abort()
    abortRef.current = null
    writing.current = false
    resetIntent()
    setSaving(false)
    setBusy(false)
    setText('')
    setErr('')
  }
  useAIInvalidation(discard)
  // 后台可能错过撤权事件，只中断正在生成的摘要，不重置用户已经编辑或正在保存的笔记。
  useResourceSuspension(() => { if (abortRef.current) discard() })

  /** 接收已核对的授权并返回 Promise<void>，仅显示当前项目与时间区间的请求错误。 */
  const run = async (approval: AIApproval) => {
    abortRef.current?.abort()
    resetIntent()
    const ctrl = new AbortController()
    abortRef.current = ctrl
    setBusy(true)
    setErr('')
    setText('')
    try {
      await streamProjectAI(projectAiApi.summaryUrl(project.id), { days: Number(days), ...approval }, setText, ctrl.signal)
    } catch (e: any) {
      // 失败后丢弃未完成的内容，不能只用错误提示遮住仍可复制或保存的正文。
      if (!ctrl.signal.aborted && abortRef.current === ctrl) {
        setText('')
        setErr(e.message || '生成失败')
      }
    } finally {
      if (abortRef.current === ctrl) {
        abortRef.current = null
        setBusy(false)
      }
    }
  }

  useLayoutEffect(() => {
    discard()
    return () => {
      epoch.current++
      abortRef.current?.abort()
    }
  }, [project.id, project.note_id, days, notesEnabled])

  /** 接收 mode（追加或新建），返回写入完成的 Promise。两种操作互斥，失败保留原操作标识和版本，不自动重发。 */
  const saveNote = async (mode: 'append' | 'create') => {
    const markdown = text.trim()
    const parent = project.note_id || ''
    if (writing.current || busy || !markdown || !notesEnabled || (mode === 'append' && (!parent || appended))) return
    writing.current = true
    const current = epoch.current
    setSaving(true)
    try {
      // 按项目重新核对主笔记，不能在目标被回收或改绑时自动降级成独立笔记。
      const tree = await projectsApi.noteTree(project.id)
      if (current !== epoch.current) return
      if (tree.note_id !== parent || (parent ? tree.status !== 'linked' || tree.root?.id !== parent : tree.status !== 'unlinked')) {
        notify('主笔记关联或权限已变化，请重新核对项目', true)
        return
      }
      let id: string
      if (mode === 'append') {
        // 首次发出后即冻结版本。即便上次提交成功但回执丢失，手动重试也不能拿刚读到的新版本再追加一次。
        appendVersion.current ||= tree.root?.updated_at || ''
        const receipt = await notesLink.append(parent, appendVersion.current, markdown)
        if (current !== epoch.current) return
        id = receipt.id
        setAppended(true)
      } else {
        creation.current ??= { id: operationId(), title: `${project.name} · 进展摘要 (${new Date().toISOString().slice(0, 10)})` }
        const receipt = await notesLink.create({ ...creation.current, parent_id: parent || undefined, markdown })
        if (current !== epoch.current) return
        id = receipt.id
      }
      notify(mode === 'append' ? '已追加到项目主笔记' : parent ? '已保存为项目子笔记' : '已保存为新笔记', {
        actionLabel: '打开笔记',
        onClick: () => openLink({ module: 'notes', tab: id }),
      })
    } catch {
      if (current === epoch.current) notify(mode === 'append' ? '追加未确认，请先核对主笔记，重试只会使用原版本' : '创建未确认，请先核对笔记目录', true)
    } finally {
      if (current === epoch.current) {
        writing.current = false
        setSaving(false)
      }
    }
  }

  return (
    <Dialog
      title={`AI 进展摘要 · ${project.name}`}
      description="自动汇总区间内的 Git 提交记录、已完成/进行中任务与里程碑进展。"
      onClose={onClose}
      wide="xl"
      footer={
        <>
          <button
            type="button"
            className="ui-btn mr-auto"
            disabled={!text.trim() || busy}
            onClick={() => void copyText(text).then((ok) => notify(ok ? '已复制 Markdown' : COPY_FAILED, !ok))}
          >
            <Copy className="h-3.5 w-3.5" /> 复制
          </button>
          {notesEnabled && project.note_id && (
            <button type="button" className="ui-btn" disabled={!text.trim() || busy || saving || appended} onClick={() => void saveNote('append')}>
              <BookPlus className="h-3.5 w-3.5" /> {appended ? '已追加到项目笔记' : '追加到项目笔记'}
            </button>
          )}
          {notesEnabled && (
            <button type="button" className="ui-btn ui-btn-primary" disabled={!text.trim() || busy || saving} onClick={() => void saveNote('create')}>
              {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FilePlus2 className="h-3.5 w-3.5" />}
              {project.note_id ? '存为项目子笔记' : '存为笔记'}
            </button>
          )}
        </>
      }
    >
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Segmented
            value={days}
            onChange={setDays}
            options={[
              { value: '7', label: '近 7 天' },
              { value: '14', label: '近 14 天' },
              { value: '30', label: '近 30 天' },
            ]}
          />
          <AIReviewButton type="button" className="ui-btn h-8 text-[12px]" disabled={busy || saving} url={projectAiApi.summaryUrl(project.id)}
            input={{ days: Number(days) }} onSend={run}>
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5 text-primary" />}
            {text ? '重新生成' : '预览并生成'}
          </AIReviewButton>
        </div>

        {err ? (
          <div className="rounded-md border border-tone-error-line bg-tone-error-soft/40 p-3 text-[12.5px] text-tone-error">{err}</div>
        ) : (
          <textarea
            className="ui-textarea min-h-[320px] font-mono text-[12.5px] leading-relaxed"
            value={text}
            disabled={busy || saving}
            onChange={(e) => {
              if (e.target.value.trim() !== text.trim()) resetIntent()
              setText(e.target.value)
            }}
            placeholder={busy ? '正在分析提交与任务进展…' : '选择日期范围，核对发送内容后生成摘要。'}
          />
        )}
      </div>
    </Dialog>
  )
}
