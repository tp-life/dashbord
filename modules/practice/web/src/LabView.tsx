/** 编程实验室只在本人确认时保存整份修订。切换身份立即清空页面，跨端刷新只重新读取目录，不替换正在编辑的文件。 */
import { StudyGuide } from './StudyGuide'
import { Extension } from './StudyExtensions'
import { useEffect, useRef, useState } from 'react'
import { api, Card, Notice, Page, PageHeader } from './runtime'
import { newID, errText } from './shared'
import { lockEvent } from './studyWorkspace'
import { workshopPlan, type DraftGoal } from './reusePlan'
import { CacheProject, CacheLink, firstWork, projectSource, type Course } from './CacheProject'
import { LabEditor } from './LabEditor'
import { Cases, RunLog, VersionDiff } from './LabResults'
import { runnerNotes } from './labExtensions'
import type { Pattern } from './algorithmTrace'
import { labels, languages, starter, exercise, type Source, type Directory, type Revision, type History, type Language, type Result, type CacheWork } from './labModel'

const path = '/api/practice/lab'
/** 已确认实验的本地草稿。版本仅用于本机核验，导师只能收到用户删改后的文字。 */
export type LabQuestion = { scope: string; source: { kind: 'lab'; id: string; heads: string[] }; text: string }
type Props = { draftGoal?: DraftGoal; workshop?: boolean; pattern?: Pattern; rev: number; review: (draft: LabQuestion) => void }
type Snapshot = { input: number; result: Result }

/** LabView 接收同步序号与按次点评入口，返回当前工作区。每次探测都能撤销，旧账号和过期查询不能重新显示文件内容。 */
export function LabView({ draftGoal, rev, review, pattern, workshop }: Props) {
  const [directory, show] = useState<Directory & { course?: Course }>()
  const [error, fail] = useState('')
  const [refresh, reload] = useState(0)
  const [locked, lock] = useState(false)
  useEffect(() => {
    /** clear 无参数，锁定后卸载当前实验，清空未保存源码和日志，无返回值。 */
    function clear() { lock(true); show(undefined) }
    window.addEventListener(lockEvent, clear)
    window.addEventListener('dashbord:logout', clear)
    return () => { window.removeEventListener(lockEvent, clear); window.removeEventListener('dashbord:logout', clear) }
  }, [])
  useEffect(() => {
    if (locked) return
    const request = new AbortController()
    api<Directory>(path, { signal: request.signal, cache: 'no-store' }).then(async v => {
      // 课程只在实战入口按当前工作区加载。两个目录分离，普通编辑器不能去除已保存的验收约束。
      const course = workshop ? await api<Course>(path + '/cache', {
        signal: request.signal, cache: 'no-store', headers: { 'X-Practice-Scope': v.scope },
      }) : undefined
      if (!request.signal.aborted) { show({ ...v, course, items: v.items?.filter(item => !!item.stage === !!workshop) }); fail('') }
    }).catch(e => { if (!request.signal.aborted) fail(errText(e, '实验目录加载失败')) })
    return () => request.abort()
  }, [rev, refresh, locked, workshop])
  return <Page>
    <PageHeader title={workshop ? '项目实战' : '编程实验室'} description={workshop ? 'Go 缓存服务 · 八阶段累计验收 · 仅在隔离容器执行' : '用标准输入输出验证多文件程序。按版本保存代码、用例与评阅，运行日志只留在本页。'}
      actions={<div className="flex flex-wrap gap-2">{!workshop && <StudyGuide current="lab" />}<button className="ui-btn" onClick={() => { lock(false); reload(n => n + 1) }}>刷新运行环境</button></div>} />
    {error && <Notice tone="error">{error}</Notice>}
    {locked ? <Notice>工作区已锁定。回到原账号后请重新加载。</Notice> : directory ?
      <Workspace draftGoal={draftGoal} course={directory.course} pattern={pattern} key={directory.scope} directory={directory} review={review} refresh={() => reload(n => n + 1)} /> : !error && <Notice>正在读取实验目录和本机环境…</Notice>}
  </Page>
}

/** Workspace 接收已核对目录、刷新与评审回调，返回一份独立编辑区。版本请求失败不清空草稿，保存超时重试同一个操作号。 */
function Workspace({ directory, review, refresh, pattern, course, draftGoal }: { draftGoal?: DraftGoal; course?: Course; pattern?: Pattern; directory: Directory; review: Props['review']; refresh: () => void }) {
  const [work, assign] = useState<CacheWork | undefined>(course ? firstWork : undefined)
  const [source, setSource] = useState(() => course ? projectSource(course, firstWork) : pattern ? exercise(pattern) : starter('go'))
  const [notes, note] = useState('')
  const [project, choose] = useState('')
  const [version, select] = useState('')
  const [history, setHistory] = useState<History>()
  const [merge, agree] = useState(false)
  const [dirty, mark] = useState(false)
  const [error, fail] = useState('')
  const [status, tell] = useState('')
  const [busy, wait] = useState('')
  const [recent, logs] = useState<Snapshot[]>([])
  const [useProof, verify] = useState(false)
  const [generation, resetEditor] = useState(0)
  const input = useRef(0)
  const pending = useRef<{ body: string; id: string } | undefined>(undefined)
  const current = useRef<AbortController | undefined>(undefined)
  const { scope, items, tools } = directory
  const headers = { 'X-Practice-Scope': scope }
  const tool = tools.find(t => t.language === source.language)
  const currentRun = recent[0]?.input === input.current && recent[0]?.result.evidence.runner === tool?.version ? recent[0].result : undefined
  const previous = history?.rows?.find(r => r.id === version)
  const heads = history?.heads ?? []
  const existing = items?.find(i => i.project === project)
  const changed = !!project && existing?.count !== history?.rows?.length
  useEffect(() => () => current.current?.abort(), [])
  useEffect(() => {
    if (!dirty) return
    /** warn 接收离页事件，提醒先保存当前输入，无返回值。不在卸载期间擅自提交代码。 */
    function warn(e: BeforeUnloadEvent) { e.preventDefault(); e.returnValue = true }
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [dirty])

  /** edit 接收新的文件集，每次变动均撤销展示凭据。即使改回相同文本，也必须重新运行，迟到结果只能进本机历史。 */
  function edit(next: Source) {
    input.current++
    setSource(next); mark(true); verify(false); fail(''); tell('')
  }
  /** replace 接收选择的工作区和评阅文字，用于用户明确新建、打开或恢复。切换项目时清空本机日志，绝不沿用旧成绩。 */
  function replace(next: Source, text: string) {
    edit(next); note(text); logs([]); agree(false); resetEditor(v => v + 1)
  }
  /** discard 无参数，返回是否已确认丢弃本次尚未保存的输入，未修改时无须确认。 */
  function discard() { return !dirty || window.confirm('当前编辑尚未保存，确认放弃本次修改？') }
  /** create 接收语言编号，切换为全新示例。保留旧项目全部历史，取消切换时仍显示原代码。 */
  function create(language: Language) {
    if (!discard()) return
    assign(course ? firstWork : undefined)
    replace(course ? projectSource(course, firstWork) : starter(language), ''); choose(''); setHistory(undefined); select(''); mark(false)
  }
  /** changeWork 接收新阶段和模式，保留全部实现文件，清空与旧阶段绑定的评阅及回执。取消时无修改。 */
  function changeWork(next: CacheWork) {
    if (!course || !work || next.stage === work.stage && next.mode === work.mode) return
    if (dirty && (notes || work.reflection) && !window.confirm('切换会清空当前评阅和复盘，代码与已保存版本保留。继续？')) return
    assign({ ...next, reflection: '' })
    replace(projectSource(course, next, source), '')
  }
  /** switchLanguage 接收新语言编号，替换文件模板并保留题目、用例与项目历史，无返回值。未保存修改先确认，取消时保留原文。 */
  function switchLanguage(language: Language) {
    if (language === source.language || !discard()) return
    const sample = starter(language)
    const initial = !project && !dirty && source.task === sample.task
    replace({ ...source, language, files: source.task === sample.task ? sample.files : [{ name: languages[language].entry, text: '' }] }, notes)
    mark(!initial && (!!project || dirty))
  }
  /** open 接收项目号和是否保留本机编辑，返回异步任务。核对冲突时只刷新历史，不覆盖当前内容。 */
  async function open(id: string, keep = false) {
    if (!id || current.current || !keep && !discard()) return
    const request = current.current = new AbortController()
    wait('读取'); fail(''); tell('')
    try {
      const data = await api<History>(path + '?project=' + encodeURIComponent(id), { headers, signal: request.signal, cache: 'no-store' })
      if (request.signal.aborted) return
      const row = data.rows?.find(v => data.heads?.includes(v.id))
      if (!row) throw Error('实验已不存在，请刷新目录。')
      if (!!row.work !== !!course) throw Error('请从对应的实验或实战入口打开该项目。')
      if (!keep) { assign(row.work); replace(row.source, row.notes || ''); mark(false) }
      choose(id); setHistory(data); select(row.id); agree(false)
      if (keep) tell('已更新历史，编辑区仍为本机内容。请先核对差异再保存。')
    } catch (e) { if (!request.signal.aborted) fail(errText(e, '无法打开实验')) }
    finally { current.current = undefined; wait('') }
  }
  /** run 接收仅构建标记 build（布尔值），异步运行当前版本，无返回内容。请求绑定当时的输入序号，
   * 允许执行过程中继续修改。停止会中断请求及服务端容器，其他错误保留输入并在编辑区显示原因。
   */
  async function run(build: boolean) {
    if (current.current || !tool?.version) return
    const request = current.current = new AbortController()
    const submitted = ++input.current
    wait(build ? '构建' : '运行'); fail(''); tell(''); verify(false)
    try {
      // 服务端根据课程版本、阶段和模式核对固定入口与累计用例。省略这些信息会把实战误判为自由实验，
      // 导致单独开放实战时不能运行。私人复盘和真实项目引用仅在用户确认保存时提交。
      const courseStep = work && { version: work.version, stage: work.stage, mode: work.mode }
      const result = await api<Result>(path + '/run', {
        timeoutMs: 100000, method: 'POST', headers, signal: request.signal,
        body: JSON.stringify({ source, work: courseStep, version: tool.version, build }),
      })
      if (request.signal.aborted) return
      logs(list => [{ input: submitted, result }, ...list].slice(0, 5))
      if (input.current === submitted) verify(!!result.token)
      else tell('执行期间输入已修改，结果只保留在运行历史中。')
    } catch (e) { if (!request.signal.aborted) fail(errText(e, '运行未完成')) }
    finally { current.current = undefined; wait('') }
  }
  /** save 无参数，返回保存任务。断线后仅原样重试使用同一操作号，关联全部已核对末端，禁止静默覆盖同步分支。 */
  async function save() {
    if (current.current) return
    const request = current.current = new AbortController()
    const payload = { project, work, parents: heads, source, notes, token: useProof ? currentRun?.token : undefined }
    const body = JSON.stringify(payload)
    if (pending.current?.body !== body) pending.current = { body, id: newID() }
    const id = pending.current.id
    wait('保存'); fail(''); tell('')
    try {
      const row = await api<Revision>(path, { method: 'POST', headers, signal: request.signal, body: JSON.stringify({ ...payload, id, project: project || id }) })
      if (request.signal.aborted) return
      pending.current = undefined
      choose(row.project); select(row.id); mark(false); agree(false)
      // 服务端已验证固定入口及累计用例。即时显示与重开时的完成规则一致，空评阅不能作为完整交付。
      const accepted = history?.accepted || []
      const passed = row.work?.reflection?.trim() && row.notes?.trim() && row.evidence?.status === 'passed'
      setHistory({ accepted: passed ? [...accepted, row.id] : accepted, rows: [row, ...(history?.rows ?? []).filter(v => v.id !== row.id)], heads: [row.id], missing: false })
      const hint = !row.work ? '' : passed ? '本阶段已验收。' : row.evidence?.status === 'passed' ? '请补齐评阅与复盘后保存。' : '本阶段仍需通过全部累计用例并附上成绩。'
      tell('已保存第 ' + row.seq + ' 版' + (row.evidence ? '，含本次验证摘要。' : '，未附运行成绩。') + hint)
      refresh()
    } catch (e) { if (!request.signal.aborted) { fail(errText(e, '版本未确认，请保留当前输入重试')); refresh() } }
    finally { current.current = undefined; wait('') }
  }
  const executing = busy === '运行' || busy === '构建'
  return <div className="min-w-0 space-y-4 text-sm">
    <div className="flex flex-wrap items-center gap-2">
      <select aria-label="打开已保存实验" className="ui-select min-w-0 max-w-full flex-1" disabled={!!busy} value={project} onChange={e => e.target.value ? void open(e.target.value) : create(source.language)}>
        <option value="">{course ? '新实战' : '新实验'}</option>
        {items?.map(i => <option key={i.project} value={i.project}>{i.title} · {languages[i.language].name} · {i.count} 个版本 · {i.project.slice(0, 6)}</option>)}
      </select>
      <button className="ui-btn" disabled={!!busy} onClick={() => create(source.language)}>{course ? '新建实战' : '新建实验'}</button>
      {project && <button className="ui-btn" disabled={!!busy} onClick={() => open(project, true)}>核对最新版本</button>}
      {course ? <Extension name="lab"><a className="ui-btn" href="#practice/lab">自由实验</a></Extension> : <a className="ui-btn" href="#practice/problems">返回题库</a>}
    </div>
    {error && <Notice tone="error">{error}</Notice>}
    {status && <Notice>{status}</Notice>}
    {changed && <Notice tone="warn">目录与已打开的版本数不同。请先核对最新版本，当前输入会保留。</Notice>}
    {history?.missing && <Notice tone="warn">实验历史尚未同步完整，请补齐上游修订后再保存。</Notice>}
    <fieldset disabled={!!busy && !executing} className="min-w-0 space-y-4">
      {course && work && draftGoal && <button className="ui-btn" disabled={!!busy || dirty}
        onClick={() => draftGoal(workshopPlan(course, work.mode))}>按八个实战阶段起草学习目标{dirty ? '（请先保存当前修改）' : ''}</button>}
      {course && work && <CacheProject course={course} work={work} history={history} change={changeWork} />}
      <div className="grid min-w-0 gap-4 xl:grid-cols-[minmax(0,1.7fr)_minmax(295px,1fr)]">
        <div className="min-w-0 space-y-4">
          {course ? <Card title="实现文件" description="在 cache.go 实现约定接口。验收入口由课程提供，请勿添加其他 main 函数。">
            <LabEditor key={generation} source={{ ...source, files: source.files.slice(1) }}
              update={next => edit({ ...source, files: [source.files[0], ...next.files] })} reservedEntry />
          </Card> : <Card title="题目与文件" description="换语言会替换所有文件，保留题目和用例。先保存可对比不同语言的实现。">
            <div className="min-w-0 space-y-3">
              <div className="flex flex-wrap gap-1">{tools.map(t => <button disabled={!!busy} className={'ui-btn ui-btn-sm ' + (source.language === t.language ? 'ui-btn-primary' : '')}
                key={t.language} onClick={() => switchLanguage(t.language)}>{languages[t.language].name}</button>)}</div>
              <input className="ui-input w-full" aria-label="实验标题" value={source.title} maxLength={100} onChange={e => edit({ ...source, title: e.target.value })} />
              <textarea className="ui-textarea w-full" aria-label="题目说明" rows={2} value={source.task} onChange={e => edit({ ...source, task: e.target.value })} />
              <LabEditor key={generation} source={source} update={edit} />
            </div>
          </Card>}
          <Card title="人工评阅与保存" description="确认后，源码、题目、用例和笔记随学习模块同步与备份。请先移除密钥和私密数据。">
            <div className="space-y-2">
              {work && course && work.mode !== '独立' && <p>评阅重点 · {course.stages[work.stage - 1].review}</p>}
              <textarea className="ui-textarea w-full" rows={3} aria-label="评阅笔记" placeholder="记录思路、复杂度、未覆盖的边界和下次修改…" value={notes} onChange={e => { note(e.target.value); mark(true); tell('') }} />
              {work && <label className="block">阶段复盘
                <textarea className="ui-textarea w-full" aria-label="阶段复盘" rows={3} maxLength={2000} value={work.reflection || ''}
                  placeholder="说明验收结果、仍需核对的风险与下一次修改" onChange={e => { assign({ ...work, reflection: e.target.value }); mark(true); tell('') }} />
              </label>}
              {currentRun?.token && <label className="flex items-center gap-2"><input type="checkbox" checked={useProof} onChange={e => verify(e.target.checked)} />附上当前运行摘要 · {labels[currentRun.evidence.status]}</label>}
              {heads.length > 1 && <label className="flex items-start gap-2"><input type="checkbox" checked={merge} onChange={e => agree(e.target.checked)} />已核对全部 {heads.length} 个并发版本，以编辑区内容合并。各分支的原文仍保留。</label>}
              <div className="flex flex-wrap items-center gap-2">
                <button className="ui-btn ui-btn-primary" disabled={!!busy || changed || history?.missing || heads.length > 1 && !merge} onClick={save}>保存版本</button>
                <button className="ui-btn" disabled={!!busy || !project || dirty || changed || history?.missing || heads.length !== 1} onClick={() => review({
                  scope, source: { kind: 'lab', id: project, heads }, text: Array.from('请评审以下实验代码，指出正确性、复杂度与遗漏的边界，不要执行。\n' + source.task + '\n' + source.files.map(f => f.name + '\n' + f.text).join('\n')).slice(0, 4000).join(''),
                })}>准备导师点评</button>
                <span className="text-xs text-muted">{dirty ? '有未保存的修改' : '保存后可带入前 4000 字准备点评，发送需另行授权'}</span>
              </div>
            </div>
          </Card>
        </div>
        <div className="min-w-0 space-y-4">
          <Card title="本机运行环境" description={tool?.image}>
            <div className="space-y-2 text-xs">
              {tool?.reason ? <Notice tone="warn">{tool.reason}</Notice> : <p>已找到镜像，执行前核验隔离条件。</p>}
              <p>{source.language==='sql'?'SQLite 查询与断言':'标准输入输出与单测'} · 1 核 · 512 MiB · 64 个进程 · 临时盘 192 MiB。每组 3 秒，单流 64 KiB。</p>
              <p>构建最多 35 秒，单测 12 秒，整个任务 85 秒。构建成功后先运行单测，再按顺序核对每组输出。</p>
              <p className="break-words leading-relaxed">{languages[source.language].name} · {languages[source.language].entry} · {runnerNotes[source.language]}</p>
              <details><summary>全部语言与单测命名</summary>{tools.map(t => <p className="my-2 break-words" key={t.language}>{languages[t.language].name} · {t.image} · {t.reason || '已找到镜像'}<br/>{runnerNotes[t.language]}</p>)}
              </details>
            </div>
          </Card>
          {work ? <CacheLink draftGoal={busy || dirty ? undefined : draftGoal} key={generation} scope={scope} target={work.target} link={target => { assign({ ...work, target }); mark(true); tell('') }} />
            : <Cases key={generation} source={source} update={edit} />}
          <Card title="构建与运行" description={work ? '固定用例按阶段累计，运行日志仅在本页保留。' : '自定义用例通过只说明本次结果，不能替代题库验收。'}>
            <div className="space-y-3">
              <div className="flex flex-wrap gap-2">
                <button className="ui-btn" disabled={!tool?.version || !!busy} onClick={() => run(true)}>仅构建</button>
                <button className="ui-btn ui-btn-primary" disabled={!tool?.version || !!busy} onClick={() => run(false)}>运行全部用例</button>
                {executing && <button className="ui-btn" onClick={() => { current.current?.abort(); tell('已请求终止整个运行环境。') }}>停止{busy}</button>}
              </div>
              {currentRun ? <RunLog result={currentRun} /> : <p className="text-muted">{executing ? '正在' + busy + '…' : '当前输入尚未验证'}</p>}
              {!!recent.length && <details><summary>本页运行历史 · 最近 {recent.length} 次</summary>
                {recent.map(item => <div className="mt-3" key={item.input}><p className="text-xs">输入 {item.result.evidence.digest.slice(0, 10)}</p><RunLog result={item.result} /></div>)}
              </details>}
            </div>
          </Card>
        </div>
      </div>
      {previous && <Card title="版本对比" description="选择一份历史记录与当前编辑内容对照。采用历史内容后需要另存新版本。">
        <div className="min-w-0 space-y-3">
          <div className="flex flex-wrap gap-2">
            <select aria-label="对比版本" className="ui-select max-w-full" value={version} onChange={e => select(e.target.value)}>
              {history?.rows?.map(v => <option key={v.id} value={v.id}>{heads.includes(v.id) ? '最新分支 · ' : ''}第 {v.seq} 版 · {v.id.slice(0, 8)}</option>)}
            </select>
            <button className="ui-btn" disabled={!!busy} onClick={() => { if (discard()) { assign(previous.work); replace(previous.source, previous.notes || '') } }}>采用这一版</button>
          </div>
          <VersionDiff previous={previous} current={source} />
        </div>
      </Card>}
    </fieldset>
  </div>
}
