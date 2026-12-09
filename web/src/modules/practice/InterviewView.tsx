import { useCallback, useEffect, useState } from 'react'
import { FileText, Loader2, MessageSquare, Send } from 'lucide-react'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { CodeEditor } from '../../components/CodeEditor'
import { Card, EmptyState, Page, PageHeader, Pill, Segmented } from '../../ui/kit'
import { practiceApi, type PracticeInterview } from './api'

export function InterviewView({ rev, onReload }: { rev: number; onReload: () => void }) {
  const { notify } = useShell()
  const { enabled } = useFeatures()
  const [list, setList] = useState<PracticeInterview[]>([])
  const [active, setActive] = useState<PracticeInterview | null>(null)
  const [topics, setTopics] = useState<{ id: string; title: string; category: string }[]>([])
  const [stages, setStages] = useState<string[]>([])
  const [kind, setKind] = useState<'algo' | 'design'>('design')
  const [topicInput, setTopicInput] = useState('')
  const [msgInput, setMsgInput] = useState('')
  const [codeInput, setCodeInput] = useState('')
  const [sending, setSending] = useState(false)

  const load = useCallback(() => {
    practiceApi
      .listInterviews()
      .then((r) => setList(r.items || []))
      .catch(() => {})
    practiceApi
      .designTopics()
      .then((r) => {
        setTopics(r.topics || [])
        setStages(r.stages || [])
      })
      .catch(() => {})
  }, [])
  useEffect(load, [load, rev])

  const start = async () => {
    try {
      const iv = await practiceApi.startInterview(kind, topicInput.trim() || undefined)
      setActive(iv)
      setTopicInput('')
      load()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '发起失败', true)
    }
  }

  const sendMsg = async (nextStage?: string) => {
    if (!active || !msgInput.trim()) return
    setSending(true)
    try {
      await practiceApi.sendInterviewMsg(active.id, msgInput.trim(), active.kind === 'algo' ? codeInput : '', nextStage)
      setMsgInput('')
      const fresh = await practiceApi.getInterview(active.id)
      setActive(fresh)
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '发送失败', true)
    } finally {
      setSending(false)
    }
  }

  const finish = async () => {
    if (!active) return
    setSending(true)
    try {
      const r = await practiceApi.finishInterview(active.id)
      setActive(r.interview)
      if (r.pending_cards?.length) {
        notify(`已根据面试遗漏点生成 ${r.pending_cards.length} 张待确认知识卡片`)
      } else {
        notify('已生成面试复盘报告')
      }
      load()
      onReload()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '生成复盘失败', true)
    } finally {
      setSending(false)
    }
  }

  return (
    <Page>
      <PageHeader title="模拟面试" description="45 分钟算法面或经典系统设计面，结束后自动生成复盘报告与待确认知识卡片。" />

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
        <div className="space-y-4 lg:col-span-4">
          <Card title="发起模拟面试">
            <div className="space-y-3">
              <Segmented
                value={kind}
                onChange={setKind}
                options={[
                  { value: 'design', label: '系统设计面' },
                  { value: 'algo', label: '算法面 (45m)' },
                ]}
              />
              {kind === 'design' ? (
                <select value={topicInput} onChange={(e) => setTopicInput(e.target.value)} className="ui-select">
                  <option value="">随机抽取经典系统设计题（30 题）</option>
                  {topics.map((t) => (
                    <option key={t.id} value={t.title}>
                      [{t.category}] {t.title}
                    </option>
                  ))}
                </select>
              ) : (
                <input
                  value={topicInput}
                  onChange={(e) => setTopicInput(e.target.value)}
                  placeholder="题目 slug（留空自动推荐薄弱题）"
                  className="ui-input"
                />
              )}
              <button type="button" onClick={start} className="ui-btn ui-btn-primary w-full">
                开始模拟面试
              </button>
            </div>
          </Card>

          <Card title="历史面试" flush>
            {list.length === 0 ? (
              <div className="p-6 text-center text-[13px] text-muted">暂无历史面试记录</div>
            ) : (
              <div className="divide-y divide-hairline-soft">
                {list.map((iv) => {
                  const on = active?.id === iv.id
                  return (
                    <button
                      key={iv.id}
                      type="button"
                      onClick={() => practiceApi.getInterview(iv.id).then(setActive)}
                      className={`block w-full px-4 py-3 text-left transition-colors ${on ? 'bg-primary-soft/55' : 'hover:bg-surface'}`}
                    >
                      <div className={`truncate text-[13px] font-medium ${on ? 'text-primary-ink' : 'text-ink'}`}>{iv.topic}</div>
                      <div className="mt-1 flex items-center justify-between text-[12px] text-muted">
                        <span>{iv.kind === 'design' ? '系统设计' : '算法面'}</span>
                        <Pill tone={iv.status === 'finished' ? 'ok' : 'info'}>{iv.status === 'finished' ? '已复盘' : '进行中'}</Pill>
                      </div>
                    </button>
                  )
                })}
              </div>
            )}
          </Card>
        </div>

        <div className="lg:col-span-8">
          {active ? (
            <Card
              title={active.topic}
              description={active.kind === 'design' ? `当前阶段：${active.stage}` : '算法模拟面试'}
              actions={
                <>
                  {enabled('notes') && (
                    <button
                      type="button"
                      onClick={async () => {
                        const r = await practiceApi.saveInterviewNote(active.id)
                        notify('已存为笔记', { link: { module: 'notes', tab: r.note_id }, actionLabel: '打开笔记' })
                      }}
                      className="ui-btn ui-btn-sm"
                    >
                      <FileText className="h-3.5 w-3.5" /> 存为笔记
                    </button>
                  )}
                  {active.status !== 'finished' && (
                    <button type="button" disabled={sending} onClick={finish} className="ui-btn ui-btn-primary ui-btn-sm">
                      {sending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                      结束并出复盘报告
                    </button>
                  )}
                </>
              }
            >
              <div className="space-y-4">
                {active.kind === 'design' && stages.length > 0 && active.status !== 'finished' && (
                  <div className="flex flex-wrap gap-1.5">
                    {stages.map((st) => (
                      <button
                        key={st}
                        type="button"
                        onClick={() => setActive({ ...active, stage: st })}
                        className={`rounded-md border px-2.5 py-1 text-[12px] transition-colors ${
                          active.stage === st
                            ? 'border-primary/40 bg-primary-soft font-medium text-primary-ink'
                            : 'border-hairline bg-surface text-muted hover:text-ink'
                        }`}
                      >
                        {st}
                      </button>
                    ))}
                  </div>
                )}

                <div className="max-h-[400px] space-y-3 overflow-y-auto pr-1">
                  {(active.messages || []).map((m) => (
                    <div
                      key={m.id}
                      className={`rounded-xl border p-3.5 text-[13px] leading-relaxed whitespace-pre-wrap break-words ${
                        m.role === 'user'
                          ? 'ml-3 border-primary/25 bg-primary-soft/50 text-ink sm:ml-8'
                          : 'mr-3 border-hairline-soft bg-surface text-body sm:mr-8'
                      }`}
                    >
                      <div className="mb-1 text-[11px] font-medium text-muted">{m.role === 'user' ? '我' : 'AI 面试官'}</div>
                      <div>{m.content}</div>
                    </div>
                  ))}
                </div>

                {active.report && (
                  <div className="space-y-1.5 rounded-xl border border-tone-ok-line bg-tone-ok-soft/40 p-4">
                    <div className="text-[13px] font-semibold text-tone-ok">面试复盘报告</div>
                    <div className="whitespace-pre-wrap text-[13px] leading-relaxed text-ink">{active.report}</div>
                  </div>
                )}

                {active.status !== 'finished' && (
                  <div className="space-y-2.5 border-t border-hairline-soft pt-3">
                    {active.kind === 'algo' && <CodeEditor value={codeInput} onChange={setCodeInput} minHeight={140} />}
                    <div className="flex gap-2">
                      <textarea
                        rows={2}
                        value={msgInput}
                        onChange={(e) => setMsgInput(e.target.value)}
                        placeholder={active.kind === 'design' ? '阐述你的架构设计、权衡，或贴 Mermaid 图…' : '回复面试官的追问…'}
                        className="ui-textarea min-w-0 flex-1"
                      />
                      <button type="button" disabled={sending} onClick={() => void sendMsg(active.stage)} aria-label="发送回复" className="ui-btn ui-btn-primary self-end">
                        {sending ? <Loader2 className="h-4 w-4 animate-spin" /> : <Send className="h-4 w-4" />}
                      </button>
                    </div>
                  </div>
                )}
              </div>
            </Card>
          ) : (
            <EmptyState icon={MessageSquare} title="尚未选择面试" description="选择左侧的历史面试记录，或直接发起一场新的系统设计 / 算法模拟面试。" />
          )}
        </div>
      </div>
    </Page>
  )
}

// ---------------------------------------------------------------- Stats
