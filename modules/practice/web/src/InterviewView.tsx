/** 模拟面试与历史复盘。普通题库只接收本人逐题确认的独立练习，不自动转存对话或报告。 */
import { useContext } from 'react'
import { ExtensionLimits } from './StudyExtensions'
import { DesignStudy, DesignHistory } from './DesignStudy'
import { JobInterview } from './JobInterview'
import type { Pattern } from './algorithmTrace'
import { lockEvent } from './studyWorkspace'
import { InterviewPractice } from './TopicPractice'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { FileText, Loader2, MessageSquare, Send, Trash2 } from 'lucide-react'
import { useShell } from './runtime'
import { useFeatures } from './runtime'
import { CodeEditor } from './runtime'
import { Markdown } from './runtime'
import { Card, EmptyState, MeterBar, Page, PageHeader, Pill, Segmented, Tag } from './runtime'
import { practiceApi, type PracticeInterview } from './api'
import { errText } from './shared'

/** parseScores 接收评分原文 raw，返回模型给出的维度和分数对。无效格式按无分数处理，不阻挡复盘。 */
function parseScores(raw: string): [string, number][] {
  try {
    const v: unknown = JSON.parse(raw || '{}')
    return v && typeof v === 'object' ? Object.entries(v).filter((e): e is [string, number] => typeof e[1] === 'number') : []
  } catch {
    return []
  }
}

/** InterviewView 接收可选的本机算法专题 initialPattern（Pattern）、自练入口 shortcut（字符串）、刷新序号 rev（数字）、变更与退出回调 onReload 和 leaveDesign，返回面试与复盘界面。操作失败保留输入并提示。 */
export function InterviewView({ initialPattern, shortcut, rev, onReload, leaveDesign }: { initialPattern?: Pattern; leaveDesign?: () => void; shortcut?: string; rev: number; onReload: () => void }) {
  const limits = useContext(ExtensionLimits)
  const { notify, confirm } = useShell()
  const { enabled } = useFeatures()
  // 独立设计页由导航控制。侧栏切回面试时不沿用设计状态，岗位面试的一次性命令仍由本页接管。
  const [mode, change] = useState(leaveDesign ? undefined : shortcut)
  const [seed, copy] = useState<PracticeInterview>()
  useEffect(() => {
    if (shortcut) { copy(undefined); change(shortcut === 'architecture' ? undefined : shortcut) }
  }, [shortcut])
  const listRequest = useRef(0)
  const [list, setList] = useState<PracticeInterview[]>([])
  const [active, setActive] = useState<PracticeInterview | null>(null)
  const [topics, setTopics] = useState<{ id: string; title: string; category: string }[]>([])
  const [stages, setStages] = useState<string[]>([])
  const [kind, setKind] = useState<'algo' | 'design'>('design')
  const [topicInput, setTopicInput] = useState('')
  const [msgInput, setMsgInput] = useState('')
  const [codeInput, setCodeInput] = useState('')
  const [sending, setSending] = useState(false)
  const [starting, setStarting] = useState(false)
  const wanted = useRef('') // 只接纳用户最后选择的面试，较早请求的迟到结果必须丢弃。
  const scores = useMemo(() => parseScores(active?.scores_json || ''), [active?.scores_json])

  /** load 无参数，异步更新历史和题目列表，无返回值，失败保留上次结果。 */
  const load = useCallback(() => {
    // 仅采用最后一次请求，锁定时也递增序号，防止旧账户的面试标题返回列表。
    const seq = ++listRequest.current
    practiceApi
      .listInterviews()
      .then((r) => { if (seq === listRequest.current) setList(r.items || []) })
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

  /** open 接收面试编号 id，异步切换会话，无返回值。失败提示，已切换时忽略旧响应。 */
  const open = async (id: string) => {
    if (id === active?.id) return
    wanted.current = id
    try {
      const iv = await practiceApi.getInterview(id)
      if (wanted.current !== id) return
      setActive(iv)
      setMsgInput('')
      setCodeInput('')
    } catch (e: unknown) {
      if (wanted.current === id) notify(errText(e, '面试记录加载失败'), true)
    }
  }

  /** remove 接收待移除的面试 iv，返回确认弹窗处理结果。删除失败提示且保留面试。 */
  const remove = (iv: PracticeInterview) =>
    confirm({
      title: `删除「${iv.topic}」的面试记录？`,
      description: '对话和复盘报告会一起删除，并按面试授权同步。已生成的知识卡片和独立发布的题目保留。',
      confirmLabel: '删除',
      danger: true,
      onConfirm: async () => {
        try {
          await practiceApi.deleteInterview(iv.id)
          if (wanted.current === iv.id) {
            wanted.current = ''
            setActive(null)
          }
          notify('已删除面试记录')
          load()
        } catch (e: unknown) {
          notify(errText(e, '删除失败'), true)
        }
      },
    })

  /** start 无参数，异步创建指定类型的面试，无返回值。失败保留当前题目输入。 */
  const start = async () => {
    setStarting(true)
    try {
      const iv = await practiceApi.startInterview(kind, topicInput.trim() || undefined)
      wanted.current = iv.id
      setActive(iv)
      setMsgInput('')
      setCodeInput('')
      setTopicInput('')
      load()
    } catch (e: unknown) {
      notify(errText(e, '发起失败'), true)
    } finally {
      setStarting(false)
    }
  }

  /** sendMsg 接收可选的下一阶段 nextStage，异步提交回答，无返回值。提交或刷新失败保留回答。 */
  const sendMsg = async (nextStage?: string) => {
    if (!active || !msgInput.trim()) return
    const id = active.id
    setSending(true)
    try {
      await practiceApi.sendInterviewMsg(id, msgInput.trim(), active.kind === 'algo' ? codeInput : '', nextStage)
      const fresh = await practiceApi.getInterview(id)
      if (wanted.current !== id) return
      setMsgInput('')
      setActive(fresh)
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '发送失败', true)
    } finally {
      setSending(false)
    }
  }

  /** finish 无参数，异步结束会话并展示复盘，无返回值。失败提示且保留当前面试。 */
  const finish = async () => {
    if (!active) return
    const id = active.id
    setSending(true)
    try {
      const r = await practiceApi.finishInterview(id)
      if (wanted.current === id) setActive(r.interview)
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

  /** reset 无参数，清除当前面试和敏感输入，无返回值。解除锁定后重新打开，禁止迟到的历史点击重新展开原文。 */
  const reset = useCallback(() => {
    wanted.current = ''
    listRequest.current++
    copy(undefined); change(undefined); setActive(null); setList([]); setMsgInput(''); setTopicInput(''); setCodeInput('')
  }, [])
  useEffect(() => {
    window.addEventListener(lockEvent, reset)
    window.addEventListener('dashbord:logout', reset)
    return () => { window.removeEventListener(lockEvent, reset); window.removeEventListener('dashbord:logout', reset) }
  }, [reset])
  /** back 无参数，离开自练并释放复制所持有的历史，保留原有会话，无网络操作。 */
  function back() { change(undefined); copy(undefined); leaveDesign?.() }
  /** saved 接收刚保存的自练记录并在历史中展示，无返回值。先切换选中编号，丢弃此前点击其他记录的迟到结果。 */
  function saved(iv: PracticeInterview) {
    wanted.current = iv.id
    back(); setActive(iv); load(); onReload()
  }
  if (!limits.architecture && (leaveDesign || mode === 'architecture')) return <DesignStudy seed={seed} back={back} topics={topics} saved={saved} />
  if (!limits.job && mode === 'job') return <JobInterview initialPattern={limits.algorithm ? undefined : initialPattern} weak={[...new Set(list.flatMap(iv => iv.weak_tags ?? []).filter(v => v.length <= 40 && v.trim()))]} back={back} saved={saved} />
  return (
    <Page>
      <PageHeader title="模拟面试" description="可发起算法或系统设计文字面试，并查看历史复盘。" actions={
        <div className="flex flex-wrap gap-2">
          {!limits.architecture && <button className="ui-btn" disabled={sending || starting} onClick={() => change('architecture')}>系统设计自练</button>}
          {!limits.job && <button className="ui-btn ui-btn-primary" disabled={sending || starting} onClick={() => change('job')}>定制岗位面试</button>}
        </div>
      } />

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
              <button type="button" disabled={starting} onClick={start} className="ui-btn ui-btn-primary w-full">
                {starting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {starting ? '正在出题…' : '开始模拟面试'}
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
                    <div key={iv.id} className={`flex items-center gap-1 pr-2 transition-colors ${on ? 'bg-primary-soft/55' : 'hover:bg-surface'}`}>
                      <button type="button" onClick={() => void open(iv.id)} className="block min-w-0 flex-1 py-3 pl-4 pr-1 text-left">
                        <div className={`truncate text-[13px] font-medium ${on ? 'text-primary-ink' : 'text-ink'}`}>{iv.topic}</div>
                        <div className="mt-1 flex items-center justify-between text-[12px] text-muted">
                          <span>{iv.kind === 'architecture' ? '设计推演' : iv.kind === 'job' ? '岗位自评' : iv.kind === 'design' ? '系统设计' : '算法面'}</span>
                          <Pill tone={iv.status === 'finished' ? 'ok' : 'info'}>{iv.status === 'finished' ? '已复盘' : '进行中'}</Pill>
                        </div>
                      </button>
                      <button type="button" aria-label={`删除「${iv.topic}」`} title="删除" onClick={() => remove(iv)} className="ui-icon-btn h-7 w-7 shrink-0 hover:text-tone-error">
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  )
                })}
              </div>
            )}
          </Card>
        </div>

        <div className="min-w-0 lg:col-span-8">
          {active?.kind === 'architecture' ? <DesignHistory key={active.id} active={active} list={list}
            copy={limits.architecture ? undefined : () => { copy(active); change('architecture') }} /> : active ? (
            <Card
              title={active.topic}
              description={active.kind === 'job' ? '岗位面试 · 本人自评' : active.kind === 'design' ? `当前阶段：${active.stage}` : '算法模拟面试'}
              actions={
                <>
                  {active.kind !== 'job' && enabled('notes') && (
                    <button
                      type="button"
                      onClick={async () => {
                        try {
                          const r = await practiceApi.saveInterviewNote(active.id)
                          notify('已存为笔记', { link: { module: 'notes', tab: r.note_id }, actionLabel: '打开笔记' })
                        } catch (e: unknown) {
                          notify(errText(e, '存为笔记失败'), true)
                        }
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
                      className={`rounded-xl border p-3.5 text-[13px] leading-relaxed break-words ${
                        m.role === 'user'
                          ? 'ml-3 border-primary/25 bg-primary-soft/50 text-ink sm:ml-8'
                          : 'mr-3 border-hairline-soft bg-surface text-body sm:mr-8'
                      }`}
                    >
                      <div className="mb-1 text-[11px] font-medium text-muted">{m.role === 'user' ? '我' : active.kind === 'job' ? '本机提问' : 'AI 面试官'}</div>
                      {active.kind === 'job' ? <p className="whitespace-pre-wrap">{m.content}</p> : <Markdown text={m.content} />}
                    </div>
                  ))}
                </div>

                {active.report && (
                  <div className="space-y-1.5 rounded-xl border border-tone-ok-line bg-tone-ok-soft/40 p-4">
                    <div className="text-[13px] font-semibold text-tone-ok">面试复盘报告</div>
                    {scores.length > 0 && (
                      <dl className="grid grid-cols-1 gap-x-6 gap-y-2 py-2 sm:grid-cols-2">
                        {scores.map(([name, score]) => (
                          <div key={name} className="text-[12.5px]">
                            <div className="mb-1 flex items-center justify-between gap-2">
                              <dt className="text-body">{name}</dt>
                              <dd className="font-mono tabular-nums text-muted">{score} / 5</dd>
                            </div>
                            <MeterBar value={(score / 5) * 100} progress />
                          </div>
                        ))}
                      </dl>
                    )}
                    {(active.weak_tags || []).length > 0 && (
                      <div className="flex flex-wrap items-center gap-1.5 pb-1 text-[12px] text-muted">
                        待加强
                        {active.weak_tags!.map((t, i) => (
                          <Tag key={i}>{t}</Tag>
                        ))}
                      </div>
                    )}
                    {active.kind === 'job' ? <p className="whitespace-pre-wrap">{active.report}</p> : <Markdown text={active.report} />}
                  </div>
                )}

                {active.status === 'finished' && (
                  <InterviewPractice key={active.id} id={active.id} />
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
