/** 项目列表只读投影的固定样本，不加载浏览器、宿主或其他模块。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { defaultView, groupOf, openView, portableView, projectList, projectWindows, releaseOf, returnTarget, stageLabel } from '../src/projectList.ts'
import { loadProjectPages, projectAccessDenied, projectSummary } from '../src/projectPages.ts'
import { visibleSelection } from '../src/batchTargets.ts'

const a = { id: 'a', name: '项目', local_dir: '/code/app', repo_remote: 'git@code.example:team/app.git', tags: ['前端', '上线'],
  updated_at: '2026-02-01', git: { is_repo: true, branch: 'dev', changed: 2, untracked: 0, ahead: 1, behind: 0 } }
const b = { id: 'b', name: '项目', local_dir: '', tags: ['前端'], updated_at: '2026-02-02' }
const c = { ...a, id: 'c', archived: true }
const group = { loaded: true, error: '', groups: new Map([['team', {}]]), labels: new Map([['team', '同名组']]),
  members: new Map([a, b, c].map(p => [p.id, { group_id: p.id === 'b' ? '' : 'team', updated_at: p.updated_at }])) }
const stats = new Map([['a', { total: 0, running: 0, bad: 0 }]])

/** 接收 patch（局部筛选配置），返回当前可见标识数组。样本固定，无副作用或异常。 */
function ids(patch) {
  return projectList([b, a, c], { ...defaultView(), ...patch }, group, stats, new Map()).shown.map(p => p.id)
}

/** 无参数或返回值，筛选扩大归档范围、误用未知实例或错误匹配标签时失败。 */
test('所有布局共用多标签、来源、分组、状态和多词条件', () => {
  for (const layout of ['list', 'compact', 'cards', 'groups']) {
    assert.deepEqual(ids({ layout, query: '项目 DEV', group: 'team', platform: 'code.example', flags: ['dirty', 'ahead'],
      source: 'git', tags: ['前端', '上线'], run: 'none' }), ['a'])
  }
  assert.deepEqual(ids({ source: 'empty', run: 'unknown' }), ['b'])
  assert.deepEqual(ids({ source: 'empty', run: 'none' }), [])
  assert.deepEqual(ids({ tags: ['前端', '不存在'] }), [])
  assert.deepEqual(ids({ archived: true }), ['c'])
})

/** 无参数或返回值，隐藏项目仍进入选择、过期归属被解释为未分组或丢失锚点时失败。 */
test('折叠、异步移组与删除后只定位到展开项', () => {
  const view = { ...defaultView(), layout: 'groups', collapsed: ['team'] }
  const { shown, total } = projectList([a, b, c], view, group, stats, new Map())
  assert.equal(total, 2)
  assert.deepEqual(visibleSelection(shown, new Set(['a', 'b', 'c'])), [b])
  assert.equal(groupOf({ ...a, updated_at: '2026-03-01' }, group), null)
  assert.equal(groupOf(b, { ...group, error: '离线' }), null)
  const anchor = { id: 'a', index: 0, after: 'b', top: 40 }
  assert.equal(returnTarget([b, a], anchor), 'a')
  assert.equal(returnTarget(shown, anchor), 'b')
  assert.equal(returnTarget([], anchor), undefined)
})

/** 无参数或返回值。重名重排、最近任务未参与活动排序或误改变原始列表时失败。 */
test('最近活动取项目、当前任务和提交时间，名称相同按身份决胜', () => {
  assert.deepEqual(ids({}), ['b', 'a'])
  assert.deepEqual(ids({ sort: 'name' }), ['a', 'b'])
  const tasks = new Map([['a', { project_id: 'a', updated_at: '2026-03-01', title: '继续' }]])
  const original = [b, a]
  assert.deepEqual(projectList(original, defaultView(), group, stats, tasks).shown, [a, b])
  assert.deepEqual(original, [b, a])
})

/** 无参数、无返回值。便携快照携带本机字段、复用可变数组或将失效组扩大到全部项目时断言失败。 */
test('命名视图仅保留显式偏好，套用后清空临时条件且保持失效组的范围', () => {
  const view = { ...defaultView(), layout: 'groups', query: '/private/work', collapsed: ['team'],
    group: 'missing', tags: ['上线'], flags: ['dirty'], hidden: ['task'], width: 420, picked: ['a'] }
  const saved = portableView(view, '  发布前  ')
  view.tags.push('前端')
  assert.deepEqual(saved, { schema: 1, name: '发布前', layout: 'groups', sort: 'activity', group: 'missing',
    tags: ['上线'], flags: ['dirty'], archived: false, source: 'any', platform: '', run: 'any', hidden: ['task'], width: 420 })
  const next = openView(saved)
  assert.deepEqual(next.collapsed, [])
  assert.equal(next.query, '')
  assert.equal(next.group, 'missing')
  assert.deepEqual(ids(next), [])
  next.hidden.push('group')
  assert.deepEqual(saved.hidden, ['task'])
})

/** 无参数或返回值。未取得回执被解释为无发布、暂停状态错误或新条件被旧版视图丢弃时失败。 */
test('阶段和发布条件使用独立证据，旧视图不限制新条件', () => {
  const paused = { ...a, stage: 'paused:development' }
  const releases = new Map([[a.id, { project_id: a.id, updated_at: a.updated_at, states: ['draft', 'pending'] }]])
  assert.equal(stageLabel(paused.stage), '暂停')
  assert.deepEqual(releaseOf(b, releases), ['unknown'])
  assert.deepEqual(releaseOf({ ...paused, updated_at: '已变化' }, releases), ['unknown'])
  const saved = portableView({ ...defaultView(), stage: 'paused', release: 'pending' }, '待核对')
  assert.equal(saved.schema, 2)
  assert.deepEqual(projectList([paused, b], openView(saved), group, stats, new Map(), releases).shown, [paused])
  assert.equal(openView(portableView(defaultView(), '原有视图')).stage, 'any')
  assert.deepEqual(ids({ release: 'none' }), [])
})

/** 无参数，返回 Promise<void>。目录发生变更后夹杂旧页、重复身份未被拦截或取消后继续发请求时失败。 */
test('分页冲突只重读一轮，取消和无效游标不能返回半份清单', async () => {
  const control = new AbortController()
  const calls = []
  /** 接收 after 和 revision（上页位置与代数），返回下一页或模拟第一次续读冲突。 */
  async function read(after, revision) {
    calls.push([after, revision])
    if (calls.length === 1) return { revision: 'old', items: [a], next: a.id }
    if (calls.length === 2) throw Object.assign(new Error('目录变更'), { status: 409 })
    return { revision: 'new', items: [b] }
  }
  assert.deepEqual(await loadProjectPages(read, control.signal), [b])
  assert.deepEqual(calls, [['', ''], ['a', 'old'], ['', '']])
  await assert.rejects(loadProjectPages(async () => ({ revision: 'x', items: [b, b] }), control.signal), /重复/)
  await assert.rejects(loadProjectPages(async () => ({ revision: 'x', items: [b], next: 'a' }), control.signal), /游标/)
  control.abort()
  await assert.rejects(loadProjectPages(read, control.signal), { name: 'AbortError' })
  assert.equal(calls.length, 3)
})

/** 无参数或返回值。显示片段改变完整选择顺序、丢失组标题或带回隐藏行时失败。 */
test('千行分段保留所有展开项目和折叠标题', () => {
  const rows = Array.from({ length: 1000 }, (_, i) => ({ ...a, id: String(i) }))
  const windows = projectWindows([{ id: 'a', closed: false, rows }, { id: 'b', closed: true, rows: [b] }], 'groups')
  assert.ok(windows.every(block => block.length <= 24))
  assert.deepEqual(windows.flat().flatMap(entry => entry.project ? [entry.project.id] : []), rows.map(p => p.id))
  assert.equal(windows.at(-1).at(-1).section.id, 'b')
})

/** 无参数，返回 Promise<void>。首批入口不能包含归档项目，目录换代要先撤下旧入口，最终目录只含新一代。 */
test('只读入口先于续页出现，冲突后撤下并隔离旧页', async () => {
  const snapshots = []
  let step = 0
  /** 无参数，返回模拟响应。第二次读取前确认首页回调已发生，冲突后拒绝混入原先的项目。 */
  async function read() {
    step++
    if (step === 1) return { revision: 'one', items: [a, c], next: c.id }
    if (step === 2) {
      assert.deepEqual(snapshots, [[a]])
      throw Object.assign(new Error('列表变化'), { status: 409 })
    }
    assert.deepEqual(snapshots, [[a], []])
    return { revision: 'two', items: [b] }
  }
  const result = await loadProjectPages(read, new AbortController().signal, items => snapshots.push(items))
  assert.deepEqual(result, [b])
})

/** 无参数和返回值。写回摘要时不能让完整项目配置、作者、原始命令错误跟随目录常驻。 */
test('单项回执只向目录回填允许显示的字段', () => {
  const full = { ...a, default_env_vars: [{ key: 'TOKEN', value: 'private-value' }], build_command: 'private-command',
    note_id: 'private-note', git: { ...a.git, head_author: 'private-author', error: 'private-output' } }
  const summary = projectSummary(full)
  assert.equal(summary.git.branch, 'dev')
  assert.ok(summary.git.error)
  assert.equal(JSON.stringify(summary).includes('private-'), false)
  assert.equal(full.git.error, 'private-output')
})

/** 无参数，返回 Promise<void>。停用或拒绝后继续翻页、保留预览或误将普通失败当作撤权时失败。 */
test('目录续页遇到模块停用立即撤下预览且不重试', async () => {
  for (const failure of [{ status: 401 }, { status: 403 }, { status: 409, code: 'module_disabled' },
    Object.assign(new Error('module_disabled'), { status: 409 })]) {
    let calls = 0
    const snapshots = []
    /** 无参数，返回第一页，第二次调用抛出鉴权错误。任何后续读取都会使次数断言失败。 */
    async function read() {
      if (++calls === 1) return { revision: 'one', items: [a], next: a.id }
      throw failure
    }
    /** 接收 items（只读目录摘要数组），记录页面收到的预览。无返回值，不访问浏览器。 */
    function preview(items) {
      snapshots.push(items)
    }
    assert.ok(projectAccessDenied(failure))
    await assert.rejects(loadProjectPages(read, new AbortController().signal, preview), failure)
    assert.equal(calls, 2)
    assert.deepEqual(snapshots, [[a], []])
  }
  for (const failure of [{ status: 404 }, { status: 409 }, { status: 503 }, new TypeError('连接中断')]) {
    assert.equal(projectAccessDenied(failure), false)
  }
})

/** 无参数或返回值。模拟项目先于组同步，缺失的组若被计入未分组批量范围、解散或恢复后错放成员则失败。 */
test('组尚未到达、已解散和已恢复分别投影', () => {
  const missing = { ...group, groups: new Map(), labels: new Map() }
  const dissolved = { ...group, groups: new Map() }
  const view = { ...defaultView(), layout: 'groups', group: '' }
  /** 接收 directory（目录样本），返回未分组的可操作项目标识。纯投影不改动样本，不抛出业务错误。 */
  const visible = directory => projectList([a, b], view, directory, stats, new Map()).shown.map(p => p.id).sort()
  assert.equal(groupOf(a, missing), null)
  assert.deepEqual(visible(missing), ['b'])
  assert.equal(groupOf(a, dissolved), '')
  assert.deepEqual(visible(dissolved), ['a', 'b'])
  assert.equal(groupOf(a, group), 'team')
  assert.deepEqual(visible(group), ['b'])
})
