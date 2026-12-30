/** 实验室的标准输入、结果与版本对比。运行日志只在本次页面保留，全部以普通文本渲染。 */
import { useMemo, useState } from 'react'
import { labels, languages, type Log, type Result, type Revision, type Source } from './labModel'
import { differences } from './SolutionComparison'
import { Card, Notice } from './runtime'

/** Cases 接收源文件集及更新回调，返回最多二十项的用例编辑器。区分期望空输出与仅观察，不把未校验用例计入通过。 */
export function Cases({ source, update }: { source: Source; update: (s: Source) => void }) {
  const [active, setActive] = useState(0)
  const at = Math.min(active, source.cases.length - 1)
  const item = source.cases[at]
  /** change 接收当前用例的部分字段，无返回值。保留其他用例与顺序，提交前由后端核对总量。 */
  function change(patch: Partial<typeof item>) { update({ ...source, cases: source.cases.map((c, i) => i === at ? { ...c, ...patch } : c) }) }
  return <Card title="标准输入与预期输出" description="按文本比较，保留空格，忽略最后一个换行。">
    <div className="space-y-2">
      <div className="flex flex-wrap gap-1">
        {source.cases.map((_, i) => <button className={'ui-btn ui-btn-sm ' + (at === i ? 'ui-btn-primary' : '')} key={i} onClick={() => setActive(i)}>用例 {i + 1}</button>)}
        <button className="ui-btn ui-btn-sm" disabled={source.cases.length >= 20} onClick={() => {
          setActive(source.cases.length)
          update({ ...source, cases: [...source.cases, { name: '', input: '', expected: '', check: true }] })
        }}>新增用例</button>
        {source.cases.length > 1 && <button className="ui-btn ui-btn-sm" onClick={() => update({ ...source, cases: source.cases.filter((_, i) => i !== at) })}>移除用例</button>}
      </div>
      <input aria-label="用例名称" value={item.name} className="ui-input w-full" placeholder="用例名称" onChange={e => change({ name: e.target.value })} />
      <label className="block text-xs text-muted">标准输入<textarea aria-label="标准输入" rows={3} className="ui-textarea mt-1 w-full font-mono" value={item.input} onChange={e => change({ input: e.target.value })} /></label>
      <label className="flex items-center gap-1"><input type="checkbox" checked={item.check} onChange={e => change({ check: e.target.checked })} />核对预期输出</label>
      {item.check && <textarea aria-label="预期输出" rows={3} className="ui-textarea w-full font-mono" value={item.expected} onChange={e => change({ expected: e.target.value })} />}
    </div>
  </Card>
}

/** Output 接收单个步骤记录与标题，返回受限的标准输出和错误文本。异常状态原样提示，不把缺少输出当成结果正确。 */
function Output({ log, name }: { log: Log; name: string }) {
  return <section className="space-y-1 break-words border-t border-hairline py-2 text-xs">
    <strong>{name} · {labels[log.Status] || '完成'} · {log.Millis} ms</strong>
    {log.Out && <pre className="max-h-44 overflow-auto whitespace-pre-wrap break-all">{log.Out}</pre>}
    {log.Err && <pre className="max-h-44 overflow-auto whitespace-pre-wrap break-all text-red-600">{log.Err}</pre>}
  </section>
}

/** RunLog 接收与一次输入绑定的运行输出，返回构建、单测和每个用例的实际反馈。未运行的用例保留分母。 */
export function RunLog({ result }: { result: Result }) {
  const e = result.evidence
  return <div className="min-w-0 space-y-2 text-sm">
    <div className="font-semibold">{labels[e.status]}{e.status !== 'built' && ' · ' + e.passed + ' / ' + e.total}</div>
    <p className="text-xs text-muted">{result.peak_kib ? '容器峰值（含构建） ' + (result.peak_kib / 1024).toFixed(1) + ' MiB' : '未取得峰值内存'} · {e.runner.slice(0, 31)}</p>
    <Output name="构建" log={result.build} />
    {result.unit && <Output name="单元测试" log={result.unit} />}
    {result.cases?.map((log, i) => <Output name={'用例 ' + (i + 1)} key={i} log={log} />)}
  </div>
}

/** VersionDiff 接收历史版本与当前草稿，按文件名区分增加、删除与修改。大文件回退到原文，不构造超大差异矩阵。 */
export function VersionDiff({ previous, current }: { previous: Revision; current: Source }) {
  const [selected, pick] = useState('')
  const files = [...new Set([...previous.source.files, ...current.files].map(f => f.name))]
  const name = files.includes(selected) ? selected : previous.work ? files[1] : files[0]
  const left = previous.source.files.find(f => f.name === name)
  const right = current.files.find(f => f.name === name)
  const lines = useMemo(() => differences(left?.text ?? '', right?.text ?? ''), [left, right])
  const proof = previous.evidence
  return <div className="min-w-0 space-y-2 text-sm">
    <p>{previous.source.title} · {languages[previous.source.language].name} · {new Date(previous.at * 1000).toLocaleString('zh-CN')}</p>
    <p className="whitespace-pre-wrap break-words">{previous.notes || '没有评阅笔记'}</p>
    {previous.work && <>
      <p className="whitespace-pre-wrap break-words">阶段复盘 · {previous.work.reflection || '尚未填写'}</p>
      {previous.work.target && <p className="break-all">当时的项目标识 · {previous.work.target}</p>}
    </>}
    <p>{proof ? labels[proof.status] + ' · ' + proof.passed + ' / ' + proof.total : '此版本未附验证摘要'}</p>
    {JSON.stringify(previous.source.cases) !== JSON.stringify(current.cases) && <Notice>两份用例不同，验证结果不能直接比较。</Notice>}
    <div className="flex flex-wrap gap-1">{files.map(file => <button className={'ui-btn ui-btn-sm ' + (file === name ? 'ui-btn-primary' : '')} key={file} onClick={() => pick(file)}>{file}</button>)}</div>
    <p className="text-xs text-muted">{!left ? '当前版本新增' : !right ? '当前版本已移除' : left.text === right.text ? '文件内容相同' : '− 历史版本　+ 当前编辑内容'}</p>
    {previous.source.language !== current.language && <div className="grid min-w-0 gap-2 sm:grid-cols-2">
      {[previous.source, current].map(s => <div className="min-w-0" key={s.language}><strong>{languages[s.language].name} · 入口</strong>
        <pre className="mt-1 max-h-72 overflow-auto rounded-lg bg-surface-subtle p-2 text-xs">{s.files[0].text || '入口尚未填写'}</pre></div>)}
    </div>}
    {lines ? <pre className="max-h-72 overflow-auto text-xs leading-6">{lines.map((line, i) => <span key={i} className={'block min-h-6 w-max min-w-full px-1 ' + (!line.before ? 'bg-emerald-500/15' : !line.after ? 'bg-red-500/15' : '')}>{!line.before ? '+ ' : !line.after ? '− ' : '  '}{line.text}</span>)}</pre>
      : <div className="grid gap-2 sm:grid-cols-2">{[left, right].map((f, i) => <pre key={i} className="max-h-64 overflow-auto text-xs">{f?.text ?? '无此文件'}</pre>)}</div>}
    <details><summary>历史题目与用例</summary><p className="whitespace-pre-wrap">{previous.source.task}</p><pre className="max-h-52 overflow-auto whitespace-pre-wrap text-xs">{JSON.stringify(previous.source.cases, null, 2)}</pre></details>
  </div>
}
