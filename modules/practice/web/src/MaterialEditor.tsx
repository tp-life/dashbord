// 资料编辑器保留打开时的分支快照。实时刷新只提示过期，网络重试复用同一操作号，不在后台自动写入书目或删除资料。
import { clockText, intervalText } from './mediaTimeline'
import { MarkPicker } from './ReadingMark'
import { useRef, useState } from 'react'
import { Field, Notice, api } from './runtime'
import { CodePicker } from './CodePosition'
import { errText, newID } from './shared'
import { blankSource, formats, group, keyOf, locationOf, newMaterial, progress, targetTitle, similarMaterials,
  type Format, type Item, type Material, type Seed, type Shelf, type Source } from './materials'

/** SourceFields 接收来源定位和变更回调，返回按类型展示的控件。输入范围由服务端统一复核，格式变化不清空通用文字，无网络异常。 */
function SourceFields({ source: s, change }: { source: Source; change: (s: Source) => void }) {
  const kind = group(s.format)
  /** format 接收新的资料格式，更新同类定位或清空不兼容字段，无返回值和外部错误。 */
  function format(next: Format) {
    const { origin, url, edition, anchor } = s
    change(group(next) === kind ? { ...s, format: next } : { ...blankSource(next), origin, url, edition: s.repo ? '' : edition, anchor })
  }
  /** text 接收字段、标签和示例，返回文字控件。仅记录用户输入，不自动解析或获取原件，无错误。 */
  function text(key: 'origin' | 'url' | 'edition' | 'anchor' | 'path' | 'symbol', label: string, placeholder = '') {
    return <Field label={label}><input className="ui-input w-full" aria-label={label} placeholder={placeholder}
      value={s[key]} onChange={e => change({ ...s, [key]: e.target.value })} /></Field>
  }
  /** number 接收定位字段和标签，返回数值控件。零表示未填或媒体起点，负数和区间倒置由服务端拒绝，无外部错误。 */
  function number(key: 'page' | 'line' | 'last_line' | 'start_ms' | 'end_ms', label: string) {
    return <Field label={label}><input className="ui-input w-full" type="number" min={0} step={1} aria-label={label}
      value={s[key] || ''} onChange={e => change({ ...s, [key]: Number(e.target.value) })} /></Field>
  }
  return <>
    <div className="grid min-w-0 gap-3 sm:grid-cols-2">
      <Field label="资料类型"><select aria-label="资料类型" className="ui-select w-full" value={s.format} onChange={e => format(e.target.value as Format)}>
        {Object.entries(formats).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
      </select></Field>
      {text('origin', '资料来源', '出版社、平台或作者')}
    </div>
    {text('url', '公开链接', '可留空，请勿粘贴私密或带签名的地址')}
    {text('edition', '版本或提交号', '例如第 3 版、课程版本、提交号')}
    {text('anchor', '章节或定位符', '章节、段落、字幕段、选段范围等')}
    {kind === 'document' && number('page', '文档页码')}
    {kind === 'media' && <div className="grid grid-cols-2 gap-3">{number('start_ms', '开始毫秒')}{number('end_ms', '结束毫秒')}</div>}
    {kind === 'code' && <><div className="grid gap-3 sm:grid-cols-2">{text('path', '仓库相对路径')}{text('symbol', '源码符号')}</div>
      <div className="grid grid-cols-2 gap-3">{number('line', '起始行')}{number('last_line', '结束行')}</div></>}
  </>
}

/** MaterialEditor 接收资料目录、原始版本或路线预填、退出和刷新回调，返回编辑器。保存失败保留表单，分支变化后阻止旧版本覆盖。 */
export function MaterialEditor({ scope, shelf, original, seed, close, saved, reload }: {
  scope: string; shelf: Shelf; original?: Item; seed?: Seed; close: () => void; saved: () => void; reload: () => void
}) {
  const [value, setValue] = useState<Material>(() => original?.value ?? newMaterial(seed))
  const [tags, setTags] = useState(value.tags.join('，'))
  const [goal, setGoal] = useState(seed?.goal || '')
  const [node, setNode] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [remove, setRemove] = useState(false)
  const [chosen, setChosen] = useState(original?.status !== 'conflict')
  const [checked, setChecked] = useState(false)
  const [keep, setKeep] = useState('')
  const pending = useRef({ id: '', body: '' })
  const lock = useRef(false)
  const live = shelf.items.find(item => item.material === original?.material)
  const stale = original && live?.heads.join() !== original.heads.join()
  const targets = new Map(shelf.targets.map(target => [keyOf(target), target]))
  // 确认只对实际看到的候选版本有效。另一台设备补充版本或新增相似资料时要再次核对。
  const matches = original ? [] : similarMaterials(value, shelf.items)
  const duplicate = matches[0]
  const version = matches.map(m => m.material + '/' + m.heads.join()).join('|')
  const changed = original && (value.source.edition !== original.value.source.edition || value.source.url !== original.value.source.url ||
    value.source.repo !== original.value.source.repo || value.source.symbol !== original.value.source.symbol || value.source.line !== original.value.source.line ||
    value.source.mark !== original.value.source.mark || value.source.stamp !== original.value.source.stamp ||
    value.source.format !== original.value.source.format || value.source.path !== original.value.source.path)
  // 已保存的媒体位置与当时的原件绑定。换源或改变登记区间时不能静默挪用旧停点，须在本次修订显式清除。
  const incompatiblePoint = value.progress.point && (group(value.source.format) !== 'media' ||
    value.progress.point.at_ms < value.source.start_ms || (value.source.end_ms > 0 && value.progress.point.at_ms > value.source.end_ms) ||
    (changed && original?.value.progress.point?.version === value.progress.point.version))
  // 已确认目录绑定文件版本与范围。换源前显式清空或恢复当时的整份快照，避免带入原课程的章节。
  const incompatibleOutline = value.outline && (group(value.source.format) !== 'media' ||
    (changed && original?.status !== 'conflict' && original?.value.outline?.version === value.outline.version) ||
    value.outline.chapters.some(c => c.start_ms < value.source.start_ms || value.source.end_ms > 0 && c.end_ms > value.source.end_ms))
  const checkPosition = changed && (locationOf({ ...value.source, origin: '', edition: '' }) || value.progress.resume)
  const enabled = !busy && !stale && (remove || (chosen && !incompatibleOutline && !incompatiblePoint && !!value.title.trim() && (!duplicate || keep === version) && (!checkPosition || checked)))

  /** update 接收资料字段补丁，重置与内容相关的确认，无返回值。用户更改版本或地址后必须再次核对定位，避免沿用旧版许可。 */
  function update(patch: Partial<Material>) {
    if (patch.source || patch.title !== undefined) { setChecked(false); setKeep('') }
    setValue({ ...value, ...patch })
  }

  /** submit 无参数，异步提交确认过的内容。移除只使用原始快照，幂等键仅对相同载荷复用，网络失败保留输入并刷新分支状态。 */
  async function submit() {
    if (!enabled || lock.current) return
    lock.current = true
    setBusy(true)
    setError('')
    try {
      const clean = { ...value, title: value.title.trim(), subject: value.subject.trim(),
        tags: tags.split(/[,，]/).map(t => t.trim()).filter(Boolean), source: { ...value.source, url: value.source.url.trim() } }
      const data = { parents: original?.heads ?? [], value: remove && original ? original.value : clean, removed: remove }
      const body = JSON.stringify(data)
      if (body !== pending.current.body) pending.current = { body, id: newID() }
      const id = pending.current.id
      // 新绑定需再次检查本次工作区。未更换引用时允许离线修改自己的进度，不因来源暂时不可用而阻断。
      const confirm = !remove && (value.source.mark || value.source.repo) && (!original || changed)
      await api('/api/practice/materials' + (confirm ? '?confirm=1' : ''), { method: 'POST', headers: confirm || data.value.outline || original?.value.outline || data.value.progress.point || original?.value.progress.point ? { 'X-Practice-Scope': scope } : undefined, body: JSON.stringify({ ...data, id, material: original?.material ?? id }) })
      saved()
    } catch (e) {
      setError(errText(e, '保存资料失败'))
      reload()
    } finally { lock.current = false; setBusy(false) }
  }

  return <div className="min-w-0 space-y-3 break-words text-sm">
    {original?.status === 'conflict' && <Notice tone="warn">多台设备提交了不同内容。请先选一个版本，再核对关联、版本和停点。保存会同时处理全部当前分支。</Notice>}
    {original && <details open={original.status === 'conflict' || undefined}>
      <summary className="cursor-pointer font-medium">资料历史 · {original.history.length}</summary>
      <div className="max-h-64 space-y-2 overflow-y-auto py-2">
        {[...original.history].reverse().map(r => <section className="space-y-1 rounded-lg border border-hairline p-3" key={r.id}>
          <p className="text-xs text-muted">版本 {r.seq} · {r.match?.reject ? '拒绝重复候选' : r.match ? '整理主资料' : r.match_ref ? (r.removed ? '移除重复项' : '撤销整理') : r.import_key ? '资料包导入' : r.undo_import ? '撤销资料导入' : new Date(r.at * 1000).toLocaleString()}
            {original.heads.includes(r.id) && ' · 当前分支'}{r.citation ? (r.citation.detach ? ' · 解除卡片引用' : ' · 卡片引用定位') : r.removed && ' · 移除请求'}</p>
          <p>{r.value.title} · {formats[r.value.source.format]} · {r.value.subject} {r.value.tags.join(' / ')}</p>
          <p>{locationOf(r.value.source)} {r.value.source.url}</p>
          <p>{progress[r.value.progress.state]} · {r.value.progress.resume}</p>
          {r.value.outline && <details>
            <summary className="cursor-pointer">课程目录 · {r.value.outline.chapters.length} 章 · {r.value.outline.version.slice(0,8)}</summary>
            {r.value.outline.chapters.map(c => <p className="text-xs" key={c.id}>{intervalText(c)} · {c.title}</p>)}
          </details>}
          {r.value.progress.point && <p>媒体停点 · {clockText(r.value.progress.point.at_ms)} · {r.value.progress.point.version.slice(0,8)} {r.value.progress.point.note}</p>}
          {r.citation?.clip && <p>片段 · {intervalText(r.citation.clip)}{r.citation.clip.cue && ' · 字幕第 ' + r.citation.clip.cue + ' 段'}</p>}
          {r.value.links.map(l => <p key={keyOf(l)}>{targetTitle(l, targets.get(keyOf(l)))}</p>)}
          <button className="ui-btn ui-btn-sm" disabled={busy || !!stale} onClick={() => {
            setValue(r.value); setTags(r.value.tags.join('，')); setChosen(true); setRemove(false); setChecked(false)
          }}>采用此份资料</button>
        </section>)}
      </div>
    </details>}
    <fieldset disabled={busy || !!stale || remove || !chosen} className="min-w-0 space-y-3">
      <Field label="资料名称"><input aria-label="资料名称" className="ui-input w-full" maxLength={160} value={value.title} onChange={e => update({ title: e.target.value })} /></Field>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="学科"><input aria-label="资料学科" className="ui-input w-full" value={value.subject} onChange={e => update({ subject: e.target.value })} /></Field>
        <Field label="标签"><input aria-label="资料标签" className="ui-input w-full" placeholder="多个标签用逗号分隔" value={tags} onChange={e => setTags(e.target.value)} /></Field>
      </div>
      <MarkPicker key={[scope, value.source.mark, value.source.stamp].join('/')} scope={scope} source={value.source} change={source => update({ source })} />
      {!value.source.mark && <SourceFields source={value.source} change={source => update({ source })} />}
      {group(value.source.format) === 'code' && <CodePicker scope={scope} key={scope} source={value.source} change={source => update({ source })} />}
      <div className="grid gap-3 sm:grid-cols-[8rem_minmax(0,1fr)]">
        <Field label="个人进度"><select className="ui-select w-full" aria-label="个人进度" value={value.progress.state}
          onChange={e => update({ progress: { ...value.progress, state: e.target.value as keyof typeof progress } })}>
          {Object.entries(progress).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
        </select></Field>
        <Field label="个人续学位置"><input className="ui-input w-full" aria-label="个人续学位置" placeholder="下次从哪里继续"
          value={value.progress.resume} onChange={e => update({ progress: { ...value.progress, resume: e.target.value } })} /></Field>
      </div>
      {value.outline && <div className="space-y-2">
        <p>已保存课程目录 · {value.outline.chapters.length} 章</p>
        {incompatibleOutline && <Notice tone="warn">原目录与当前来源或范围不符，请先清除或恢复原定位。</Notice>}
        <button className="ui-btn ui-btn-sm" onClick={() => update({ outline: undefined })}>清除课程目录</button>
      </div>}
      {value.progress.point && <div className="space-y-2">
        <p>媒体停点 · {clockText(value.progress.point.at_ms)} {value.progress.point.note}</p>
        {incompatiblePoint && <Notice tone="warn">原停点不适用于当前来源，请先清除或恢复原定位。历史版本仍保留原笔记。</Notice>}
        <button className="ui-btn ui-btn-sm" onClick={() => update({ progress: { ...value.progress, point: undefined } })}>清除媒体停点和笔记</button>
      </div>}
      {checkPosition && <label className="flex gap-2"><input type="checkbox" checked={checked} onChange={e => setChecked(e.target.checked)} />来源已变更，我已核对新版定位和续学位置</label>}
      <div className="space-y-2 border-t border-hairline pt-3">
        <h3 className="font-medium">关联目标与步骤 · {value.links.length}</h3>
        {value.links.map(link => <div className="flex items-center justify-between gap-2" key={keyOf(link)}>
          <span>{targetTitle(link, targets.get(keyOf(link)))}</span>
          <button className="ui-btn ui-btn-sm shrink-0" onClick={() => update({ links: value.links.filter(l => l !== link) })}>取消关联</button>
        </div>)}
        {!!shelf.targets.length && <>
          <select aria-label="资料关联目标" className="ui-select w-full min-w-0" value={goal} onChange={e => { setGoal(e.target.value); setNode('') }}>
            <option value="">选择目标（可选）</option>
            {shelf.targets.filter(t => !t.node).map(t => <option key={t.goal} value={t.goal}>{t.title} · {t.subject} · {t.goal.slice(0, 8)}</option>)}
          </select>
          {goal && <div className="flex min-w-0 gap-2">
            <select aria-label="资料关联步骤" className="ui-select min-w-0 flex-1" value={node} onChange={e => setNode(e.target.value)}>
              <option value="">整个目标</option>
              {shelf.targets.filter(t => t.goal === goal && t.node).map(t => <option key={t.node} value={t.node}>{t.step}</option>)}
            </select>
            <button className="ui-btn shrink-0" disabled={!targets.has(keyOf({ goal, node })) || value.links.some(l => l.goal === goal && l.node === node)}
              onClick={() => update({ links: [...value.links, { goal, node }] })}>添加关联</button>
          </div>}
        </>}
      </div>
      {duplicate && <Notice tone="warn">已有相似资料「{duplicate.value.title}」{locationOf(duplicate.value.source)}
        {matches.length > 1 && <details><summary>还有 {matches.length - 1} 份相似资料</summary>
          {matches.slice(1).map(item => <p key={item.material}>{item.value.title} · {formats[item.value.source.format]} · {locationOf(item.value.source)}</p>)}
        </details>}
        <label className="mt-2 flex gap-2"><input type="checkbox" checked={keep === version} onChange={e => setKeep(e.target.checked ? version : '')} />仍保留两份独立资料</label></Notice>}
    </fieldset>
    {stale && <Notice tone="warn">资料已在别处修改，当前输入仍保留。请关闭后重新核对。</Notice>}
    {error && <Notice tone="error">{error}</Notice>}
    {remove && <Notice tone="warn">将移除此资料引用并丢弃未保存的修改。原件和学习目标保留，可从已移除列表恢复。</Notice>}
    <div className="flex flex-wrap justify-end gap-2">
      {original?.status === 'active' && <button className="ui-btn mr-auto" disabled={busy || !!stale} onClick={() => setRemove(!remove)}>{remove ? '返回编辑' : '移除资料'}</button>}
      <button className="ui-btn" disabled={busy} onClick={close}>取消</button>
      <button className="ui-btn ui-btn-primary" disabled={!enabled} onClick={submit}>{remove ? '确认移除资料' : original?.status === 'removed' ? '恢复资料' : '保存资料'}</button>
    </div>
  </div>
}
