// 缓存实战共享实验室的执行与版本边界。课程内容从学习服务获取，真实项目只能经本人确认临时对照。
import { useEffect, useRef, useState } from 'react'
import { api, Card, Notice } from './runtime'
import { errText } from './shared'
import { projectPlan, type DraftGoal } from './reusePlan'
import type { CacheWork, History, Source } from './labModel'

type Stage = {
  title: string; goal: string; before: string; reading: string; requirement: string
  hint: string; steps: string; example: string; review: string; test: Source['cases'][number]
}
export type Course = { stages: Stage[]; driver: string; scaffold: string }
export const firstWork: CacheWork = { version: 1, stage: 1, mode: '教程' }

/** projectSource 接收课程、当前阶段及可选旧源码，返回累计验收的完整实验输入。切换只替换只读入口、题面和用例，保留已编写的全部实现。 */
export function projectSource(course: Course, work: CacheWork, previous?: Source): Source {
  const stages = course.stages.slice(0, work.stage)
  const files = previous ? previous.files.slice(1) : [{ name: 'cache.go', text: course.scaffold }]
  return {
    language: 'go', title: '缓存服务 · ' + stages[stages.length - 1].title + ' · ' + work.mode,
    task: stages.map(s => s.requirement).join('\n'), cases: stages.map(s => s.test),
    files: [{ name: 'main.go', text: course.driver }, ...files],
  }
}

/** CacheProject 接收课程、当前任务、已保存历史和切换回调，返回分阶段训练面板。只有保存后由服务端认可的版本才计入已验收阶段。 */
export function CacheProject({ course, work, history, change }: {
  course: Course; work: CacheWork; history?: History; change: (next: CacheWork) => void
}) {
  const stage = course.stages[work.stage - 1]
  const accepted = new Set(history?.accepted)
  const completed = history?.rows?.filter(row => accepted.has(row.id) && row.work?.mode === work.mode) || []
  const done = new Set(completed.map(row => row.work?.stage))
  // 进度以服务端核定的版本为准。仅对照当前模式下同一阶段的最后一次保存，旧版通过不能覆盖后来失败的结果。
  const attempts = (history?.rows || []).filter(row => row.work?.mode === work.mode)
    .sort((a, b) => b.seq - a.seq || b.at - a.at || b.id.localeCompare(a.id))
  const next = course.stages.findIndex((_, i) => !done.has(i + 1))
  return <Card title={'缓存服务 · ' + work.mode + '模式'} description={'已验收 ' + done.size + ' / 8 个阶段 · 可以分段练习，每次验收都会重跑之前的用例。'}>
    <div className="min-w-0 space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        {(['教程','挑战','独立'] as const).map(mode => <button key={mode} aria-pressed={mode === work.mode}
          className={'ui-btn ui-btn-sm ' + (mode === work.mode ? 'ui-btn-primary' : '')} onClick={() => change({ ...work, mode })}>{mode}模式</button>)}
        <span className="text-xs text-muted">切换保留代码，重新核验。各模式进度分开记录。</span>
      </div>
      <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
        {course.stages.map((s, index) => <button key={s.title} className={'ui-btn justify-start ' + (work.stage === index + 1 ? 'ui-btn-primary' : '')}
          aria-current={work.stage === index + 1 ? 'step' : undefined} onClick={() => change({ ...work, stage: index + 1 })}>
          {index + 1} · {s.title}{done.has(index + 1) ? ' ✓' : ''}
        </button>)}
      </div>
      <details className="space-y-2 rounded-lg border border-hairline p-3">
        <summary>分段验收与复盘 · {work.mode}模式</summary>
        {history?.missing && <Notice tone="warn">部分版本尚未到达，暂按本机收到的证据列出。</Notice>}
        {course.stages.map((item, index) => {
          const row = attempts.find(r => r.work?.stage === index + 1)
          const passed = completed.find(r => r.work?.stage === index + 1)
          const evidence = row?.evidence
          return <section key={item.title} className="space-y-1 border-t border-hairline pt-2 text-sm">
            <strong>{index + 1} · {item.title} · {passed ? '有验收记录' : '待验收'}</strong>
            {row ? <>
              <p>最近保存版本 {row.seq} · {evidence ? '累计用例 ' + evidence.passed + '/' + evidence.total + ' · ' + evidence.runner : '未附运行摘要'}</p>
              {!accepted.has(row.id) && <p>{evidence?.status === 'passed' ? '核对评阅和复盘是否完整，再保存本阶段版本。' : '本版本尚未通过累计验收，需重新运行。'}</p>}
              {passed && <details><summary>查看已验收版本 {passed.seq} 的评阅与复盘</summary>
                <p className="whitespace-pre-wrap break-words">{passed.notes}</p>
                <p className="whitespace-pre-wrap break-words">{passed.work?.reflection}</p>
              </details>}
            </> : <p>尚无保存版本</p>}
          </section>
        })}
        {next >= 0 && work.stage !== next + 1 && <button className="ui-btn ui-btn-sm" onClick={() => change({ ...work, stage: next + 1 })}>继续首个待验收阶段 · {course.stages[next].title}</button>}
      </details>
      <p className="font-medium">{stage.requirement}</p>
      {work.mode === '教程' && <div className="space-y-1 rounded-lg bg-surface-subtle p-3 leading-6">
        <p>目标 · {stage.goal}</p><p>先备知识 · {stage.before}</p><p>阅读 · {stage.reading}</p>
        <p>步骤 · {stage.steps}</p><p className="break-words font-mono text-xs">示例 · {stage.example}</p>
      </div>}
      {work.mode !== '独立' && <details key={work.stage + work.mode}><summary>查看提示</summary><p>{stage.hint}</p></details>}
      <details><summary>累计需求与验收用例 · {work.stage} 组</summary>
        {course.stages.slice(0, work.stage).map(s => <div className="my-2 space-y-1 border-t border-hairline pt-2" key={s.title}>
          <strong>{s.test.name}</strong><p>{s.requirement}</p>
          <pre className="overflow-auto rounded-lg bg-surface-subtle p-2 text-xs">场景 {s.test.input}预期输出{'\n'}{s.test.expected}</pre>
        </div>)}
      </details>
      <details><summary>查看只读验收入口 main.go</summary><pre className="max-h-72 overflow-auto text-xs">{course.driver}</pre></details>
      <p className="text-xs text-muted">通过全部公开用例，填写评阅和复盘，保存时附上运行摘要才算完成当前阶段。模式表示本次练习方式，无法证明独立完成、无数据竞争或真实项目已交付。</p>
    </div>
  </Card>
}

type Lookup = {
  items: { id: string; name: string }[] | null
  tasks?: { title: string; status: string; work: { acceptance?: string } }[]
}

/** CacheLink 接收工作区、已有目标和选中回调，返回真实项目只读对照区。切换实验后卸载，不从已有标识自动查询项目。 */
export function CacheLink({ scope, target, link, draftGoal }: { draftGoal?: DraftGoal; scope: string; target?: string; link: (id?: string) => void }) {
  const [options, setOptions] = useState<Lookup['items']>()
  const [selected, select] = useState(target || '')
  const [result, show] = useState<Lookup>()
  const [error, fail] = useState('')
  const [busy, wait] = useState(false)
  const request = useRef<AbortController | null>(null)
  useEffect(() => () => request.current?.abort(), [])

  /** clear 无参数，撤销还未交付的读取，清空临时目录与验收摘要，无返回。请求晚到时不能重新展示。 */
  function clear() {
    request.current?.abort()
    request.current = null
    wait(false); setOptions(undefined); show(undefined); select(target || ''); fail('')
  }
  /** lookup 接收可选目标编号，空值仅请求目录。按次授权，无自动重试，失败保留原关联和所有练习。 */
  async function lookup(id: string) {
    if (request.current) return
    const ctl = request.current = new AbortController()
    wait(true); show(undefined); fail('')
    try {
      const reply = await api<Lookup>('/api/practice/lab/targets', {
        method: 'POST', signal: ctl.signal, timeoutMs: 8000, headers: { 'X-Practice-Scope': scope },
        body: JSON.stringify({ target: id, consent: true }),
      })
      if (ctl.signal.aborted) return
      if (id) show(reply)
      else { setOptions(reply.items || []); select('') }
    } catch (e) { if (!ctl.signal.aborted) fail(errText(e, '项目不可用，仍可继续独立练习')) }
    finally { if (request.current === ctl) { request.current = null; wait(false) } }
  }
  return <Card title="实际项目对照" description="可选。只读查询，不复制项目源码、不修改任务。确认保存版本时只携带项目标识，其他设备需重新授权读取。">
    <div className="min-w-0 space-y-2">
      <p className="break-all">{target ? '关联标识 · ' + target : '独立练习 · 未关联项目'}</p>
      <div className="flex flex-wrap gap-2">
        <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => lookup('')}>本次允许读取项目目录</button>
        {target && <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => { clear(); link(undefined); select('') }}>解除关联</button>}
        {(busy || options || result || error) && <button className="ui-btn ui-btn-sm" onClick={clear}>撤销并清除本次读取</button>}
      </div>
      {!!options && <select aria-label="实际项目" className="ui-select w-full" disabled={busy} value={selected} onChange={e => { show(undefined); select(e.target.value) }}>
        <option value="">{options.length ? '选择要对照的项目' : '没有可用项目'}</option>
        {options.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
      </select>}
      {selected && <button className="ui-btn ui-btn-sm" disabled={busy} onClick={() => lookup(selected)}>本次允许查看该项目需求与验收</button>}
      {busy && <p role="status">读取中…</p>}
      {error && <Notice tone="warn">{error}</Notice>}
      {result && <div className="space-y-2">
        <strong>{result.items?.[0]?.name}</strong>
        {draftGoal && !!result.tasks?.length && <div className="space-y-1">
          <p>仅按任务顺序和有无验收条件生成学习步骤。请在目标页自行命名，不带入项目原文或完成状态。</p>
          <button className="ui-btn ui-btn-sm" onClick={() => draftGoal(projectPlan((result.tasks || []).map(t => !!t.work.acceptance?.trim())))}>按项目任务起草学习目标</button>
        </div>}
        {target !== selected && <button className="ui-btn ui-btn-sm" onClick={() => link(selected)}>将此项目关联到当前编辑版本</button>}
        <div className="max-h-64 overflow-auto">
          {result.tasks?.length ? result.tasks.map((task, i) => <div className="border-t border-hairline py-2" key={i}>
            <p className="break-words">{task.title} · {task.status}</p>
            <p className="whitespace-pre-wrap break-words text-xs text-muted">{task.work.acceptance || '项目未提供验收标准'}</p>
          </div>) : '该项目暂无任务'}
        </div>
        <p className="text-xs text-muted">以项目模块的交付结论为准。解除关联需另存版本，历史版本仍保留当时的标识。</p>
      </div>}
    </div>
  </Card>
}
