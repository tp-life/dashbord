/** 跨题补弱只显示当前工作区的服务端投影。页面筛选、复测预选和未确认关联都是临时状态，不进入同步或备份。 */
import { useReturnPoint } from './studyReturn'
import { useEffect, useRef, useState } from 'react'
import { practiceApi, type GroupReport, type MistakeEntry, type MistakeTarget, type RetrySelection } from './api'
import { CauseEditor, causes } from './CauseEditor'
import { Card, Notice, Tag } from './runtime'
import { errText, newID } from './shared'

/** 教学提示只给出可执行的练习步骤，分类更正后随分组切换。无需模型授权，不生成判定或成绩。 */
const suggestions: Record<string, string> = {
  概念: '先用自己的话解释定义，再给出一个反例，区分容易混淆的概念。',
  遗忘: '合上资料，凭记忆写出关键步骤。隔天再做一次，核对遗漏。',
  思路: '先用最小样例推演，写出每一步成立的条件，再独立作答。',
  边界: '先列出临界值和例外情况，逐一预测结果，再用原题验证。',
  实现: '把思路拆成可检查的小步骤，逐段核对中间结果，再完整重做。',
  性能: '估算输入规模翻倍时的时间和空间消耗，再比较两种做法。',
  粗心: '用自己的话复述条件，提交前对照题目逐项检查。',
  表达: '先说结论，再解释依据和适用范围，最后补一个具体例子。',
}

/** 导航只交付原始标识。试题版本和是否仍允许复测要在实际训练页重新核对。 */
export type MistakeActions = {
  reload: () => void; retest: (slug: string) => void; mastery: (concept: string, scene: string) => void
  feedback: (id: string) => void; retryGroup: (selection: RetrySelection) => void
}

/** date 接收 UTC 秒数 at，返回当前时区下的简短日期和时间，无网络访问或错误。 */
function date(at: number) {
  return new Date(at * 1000).toLocaleString('zh-CN', { dateStyle: 'short', timeStyle: 'short' })
}

/** LinkFailure 接收失败定位 row、可用的知识点 targets 和刷新回调 done，返回手动关联表单。版本或网络错误保留用户选择。 */
function LinkFailure({ row, targets, done }: { row: MistakeEntry; targets: MistakeTarget[]; done: () => void }) {
  const [concept, select] = useState('')
  const [scene, edit] = useState('')
  const [error, fail] = useState('')
  const [busy, lock] = useState(false)
  const request = useRef({ key: '', id: '' })
  const target = targets.find(t => t.id === concept)
  /** save 无参数，以当前场景和作答号追加证据，返回异步完成信号。仅完全相同的请求复用操作号。 */
  async function save() {
    if (!target || !scene.trim() || busy) return
    const key = JSON.stringify([concept, scene.trim()])
    if (request.current.key !== key) request.current = { key, id: newID() }
    lock(true)
    fail('')
    try {
      await practiceApi.linkMistake(request.current.id, row, concept, scene.trim())
      done()
    } catch (e) { fail(errText(e, '关联失败，请重新核对作答和知识点')) }
    finally { lock(false) }
  }
  return <details className="min-w-0">
    <summary className="cursor-pointer">关联这次作答</summary>
    <fieldset disabled={busy} className="mt-2 grid min-w-0 gap-2">
      <p className="text-xs text-muted">确认后加入掌握度证据，沿用原始成绩。可在掌握度中撤回。</p>
      {targets.length ? <>
        <select className="ui-select min-w-0 w-full" aria-label="关联知识点" value={concept} onChange={e => {
          const id = e.target.value
          select(id)
          edit(targets.find(t => t.id === id)?.scenes[0] || '通用')
        }}>
          <option value="">请选择知识点</option>
          {targets.map(t => <option value={t.id} key={t.id}>{t.name} · {t.id.slice(0, 8)}</option>)}
        </select>
        {target && <>
          <input className="ui-input min-w-0 w-full" aria-label="关联场景" maxLength={80} value={scene} onChange={e => edit(e.target.value)} />
          {target.scenes.length > 1 && <div className="flex flex-wrap gap-1">{target.scenes.map(v => <button key={v} className="ui-btn ui-btn-sm" onClick={() => edit(v)}>{v}</button>)}</div>}
          <button className="ui-btn ui-btn-sm" disabled={!scene.trim()} onClick={() => void save()}>确认关联证据</button>
        </>}
      </> : <a className="underline" href="#practice/goals">先为学习路线设置知识点</a>}
      {error && <Notice tone="error">{error}</Notice>}
    </fieldset>
  </details>
}

/** MistakeGroups 接收刷新序号 rev 和导航操作，返回可追溯的分组和复测入口。迟到响应不能覆盖新快照，失败可重读。 */
export function MistakeGroups({ rev, reload, mastery, retest, feedback, retryGroup }: MistakeActions & { rev: number }) {
  const [report, show] = useState<GroupReport>()
  const [error, fail] = useState('')
  const [message, notify] = useState('')
  const { filters, remember } = useReturnPoint('groups', !!report)
  const [concept, select] = useState(filters?.concept ?? '*')
  const [scene, pickScene] = useState(filters?.scene ?? '')
  const [cause, pickCause] = useState(filters?.cause ?? '*')
  const [onlyOpen, filter] = useState(filters?.onlyOpen ?? true)
  const current = { concept, scene, cause, onlyOpen }
  const [busy, lock] = useState(false)
  // 只在本视图内加载跨题索引。切回单题或切换工作区后丢弃仍在途的旧响应。
  useEffect(() => {
    let stale = false
    practiceApi.mistakeGroups().then(data => {
      if (stale) return
      if (!data.index || !data.targets) throw new Error('当前服务尚不支持跨题补弱，请升级学习模块。')
      show(data)
      fail('')
    }).catch(e => { if (!stale) fail(errText(e, '跨题记录读取失败')) })
    return () => { stale = true }
  }, [rev])

  /** changed 接收成功提示 text，通知父页刷新，无返回值。重新读取后由服务端计算新的组和频次。 */
  function changed(text: string) {
    notify(text)
    reload()
  }
  /** classify 接收算法失败 row 与用户确认的分类 kinds，返回异步完成信号。并发修订不覆盖，保留错误以供核对。 */
  async function classify(row: MistakeEntry, kinds: string[]) {
    lock(true)
    try {
      await practiceApi.assignCause(row.id, newID(), kinds, row.attribution.heads)
      changed('已更新本次作答的错因。')
    } catch (e) { fail(errText(e, '错因保存失败')) }
    finally { lock(false) }
  }
  if (error) return <Notice tone="error">{error} <button className="underline" onClick={reload}>重新读取</button></Notice>
  if (!report) return <div className="ui-skeleton h-40 rounded-xl" />
  const { index, targets, titles } = report
  const available = Object.values(targets).filter(t => t.available).sort((a, b) => a.name.localeCompare(b.name, 'zh-CN') || a.id.localeCompare(b.id))
  const algorithms = new Map(report.items.flatMap(m => m.facts.map(f => [f.id, f] as const)))
  const concepts = [...new Set(index.groups.map(g => g.concept).filter(Boolean))]
  const scenes = [...new Set(index.groups.filter(g => concept === '*' || g.concept === concept).map(g => g.scene).filter(Boolean))]
  const groups = index.groups.filter(g => (!onlyOpen || g.open > 0) && (concept === '*' || concept === g.concept)
    && (!scene || g.scene === scene) && (cause === '*' || cause === g.cause))
  return <>
    {message && <Notice>{message}</Notice>}
    {index.incomplete && <Notice tone="warn">部分专项记录还在等待同步，暂不开放成组复测。</Notice>}
    <div className="flex flex-wrap items-center gap-2 text-sm">
      <select className="ui-select min-w-0 max-w-full" data-study-fallback="groups" aria-label="按知识点筛选" value={concept} onChange={e => { select(e.target.value); pickScene('') }}>
        <option value="*">全部知识点</option><option value="">未关联知识点</option>
        {concept && concept !== '*' && !concepts.includes(concept) && <option value={concept}>原知识点暂无记录</option>}
        {concepts.map(id => <option key={id} value={id}>{targets[id]?.name || '待同步'} · {id.slice(0, 8)}</option>)}
      </select>
      <select className="ui-select min-w-0 max-w-full" aria-label="按场景筛选" value={scene} onChange={e => pickScene(e.target.value)}>
        <option value="">全部场景</option>
        {scene && !scenes.includes(scene) && <option value={scene}>{scene} · 暂无记录</option>}
        {scenes.map(s => <option key={s}>{s}</option>)}
      </select>
      <select className="ui-select" aria-label="按每次错因筛选" value={cause} onChange={e => pickCause(e.target.value)}>
        <option value="*">全部错因</option><option value="">未归因</option>{causes.map(c => <option key={c}>{c}</option>)}
      </select>
      <label className="flex items-center gap-1"><input type="checkbox" checked={onlyOpen} onChange={e => filter(e.target.checked)} />只看未解决组</label>
    </div>
    <p className="text-xs text-muted">共 {groups.length} 组。同一次失败可归入多个错因，组内只计一次。独立通过原题后，可从专项反馈继续练习变式。</p>
    {!groups.length && <p className="py-4 text-sm text-muted">没有符合条件的错题组。可切换筛选或查看已解决的历史。</p>}
    {groups.map(g => {
      const target = targets[g.concept]
      const rows = g.history.map(id => index.entries[id])
      // 每个专项版本只取最近一条尚未通过的记录，复测只沿这条链更新，不能解掉同题的其他失败。
      const versions = new Set<string>()
      const candidates = rows.filter(row => {
        if (row.kind === 'code' || !row.version || row.state === '已解决' || row.state === '补弱中' || versions.has(row.version)) return false
        versions.add(row.version)
        return true
      }).slice(0, 50)
      const key = JSON.stringify([g.concept, g.scene, g.cause])
      return <Card key={key} title={(g.cause || '待分析') + ' · ' + (target?.name || (g.concept ? '知识点待同步' : '未关联知识点'))}
        description={(g.scene || '未设场景') + ' · ' + g.questions + ' 题 · ' + rows.length + ' 次困难 · 首次 ' + date(g.first) + ' · 最近 ' + date(g.last)}>
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <Tag>{g.open ? '待处理 ' + g.open + ' 次' : '已解决'}</Tag>
          {target && <button className="ui-btn ui-btn-sm" data-study-return={key + ':mastery'} onClick={e => { remember(e, current); mastery(g.concept, g.scene) }}>查看掌握度</button>}
          {!!candidates.length && !index.incomplete && <button className="ui-btn ui-btn-primary ui-btn-sm" data-study-return={key + ':retry'} onClick={e => { remember(e, current); retryGroup({ concept: g.concept, scene: g.scene, cause: g.cause, ids: candidates.map(r => r.id) }) }}>核对专项复测 · {candidates.length} 题</button>}
        </div>
        {g.open > 0 && <p className="mt-2 text-sm text-muted">{suggestions[g.cause] || '先核对每次作答与原始结果，标记错因后再决定练习方式。'}</p>}
        <details className="mt-3 text-sm">
          <summary className="cursor-pointer">逐次核对与补弱（{rows.length}）</summary>
          {rows.map(row => {
            const fact = row.kind === 'code' ? algorithms.get(row.id) : undefined
            const pass = fact && row.resolution && algorithms.get(row.resolution)
            return <article key={row.kind + row.id} className="space-y-2 break-words border-b border-hairline py-3">
              <strong>{fact ? '算法 · ' + (titles[row.question] || row.question) : '专项 · ' + row.prompt}</strong>
              <p className="text-xs text-muted">{date(row.at)} · {row.state} · {row.version ? '版本 ' + row.version.slice(0, 10) : '未记录版本'}
                {pass && ' · 独立复测通过于 ' + date(pass.at)}
                {!fact && row.resolved_at && ' · 独立复测通过于 ' + date(row.resolved_at)}
                {pass && pass.assessment?.run && row.version && pass.assessment.run.version !== row.version && ' · 通过的是更新后的题面'}</p>
              {fact ? <>
                <CauseEditor key={row.attribution.heads.join()} current={row.attribution} disabled={busy}
                  history={fact.assessment?.causes} save={kinds => classify(row, kinds)} />
                <button className="ui-btn ui-btn-sm" data-study-return={key + ':' + row.id} onClick={e => { remember(e, current); retest(row.question) }}>复测当前题面</button>
              </> : <button className="ui-btn ui-btn-sm" data-study-return={key + ':' + row.id} onClick={e => { remember(e, current); feedback(row.id) }}>查看专项反馈与错因</button>}
              {!fact && row.resolution && <button className="ui-btn ui-btn-sm" data-study-return={key + ':proof:' + row.id}
                onClick={e => { remember(e, current); feedback(row.resolution!) }}>查看复测依据</button>}
              {!g.concept && <LinkFailure row={row} targets={available} done={() => changed('已关联掌握度证据。可在对应知识点下查看本次作答。')} />}
            </article>
          })}
        </details>
      </Card>
    })}
  </>
}
