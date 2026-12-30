/** 验证预设和界面投影，测试只消费项目本地的展示协议，不访问宿主能力或其他模块。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { checkedDisplaySettings, displayChanged, hiddenFeatures } from '../src/projectDisplay.ts'
import { availableTabs, detailAreas, referenceTab } from '../src/projectVisits.ts'
import { defaultView, filterCount } from '../src/projectList.ts'

const features = [
  { id: 'changes', since: 'light' }, { id: 'deploy', since: 'standard' },
  { id: 'scripts', since: 'standard' }, { id: 'extensions', since: 'full' },
]

/** 无参数和返回值。升级丢失旧入口、切换预设吞掉显式覆盖或恢复跟随后未生效均导致断言失败。 */
test('初始完整显示，覆盖独立于基础档位', () => {
  assert.equal(hiddenFeatures().size, 0)
  assert.equal(hiddenFeatures({ features, values: {} }).size, 0)
  assert.deepEqual([...hiddenFeatures({ features, values: { preset: 'light' } })], ['deploy', 'scripts', 'extensions'])
  assert.deepEqual([...hiddenFeatures({ features, values: { preset: 'standard' } })], ['extensions'])
  const overrides = { changes: 'hide', deploy: 'show' }
  assert.deepEqual([...hiddenFeatures({ features, values: { preset: 'light', ...overrides } })], ['changes', 'scripts', 'extensions'])
  assert.deepEqual([...hiddenFeatures({ features, values: { preset: 'full', ...overrides } })], ['changes'])
  assert.equal(hiddenFeatures({ features, values: { preset: 'full', changes: 'inherit' } }).size, 0)
})

/** 无参数和返回值。隐藏只影响入口投影，不能删除深链、绕过未安装模块或留下空区域。 */
test('先核对能力，再按可见性过滤，原引用仍能解析', () => {
  const tabs = availableTabs({ git: false, platform: false, deploy: false, services: false })
  // 发布计划不依赖部署模块，只有轻量预设明确隐藏版本入口后才应移除整个发布区。
  assert.equal(tabs.includes('release'), true)
  const hidden = hiddenFeatures({ features: [...features, { id: 'release', since: 'standard' }], values: { preset: 'light', deploy: 'show' } })
  const areas = detailAreas(tabs.filter(tab => !hidden.has(tab)))
  assert.equal(areas.some(area => area.value === 'publish' || area.value === 'run'), false)
  assert.equal(referenceTab('deploy:example'), 'deploy')
  assert.equal(referenceTab('script:example'), 'scripts')
  assert.equal(areas.some(area => area.value === 'settings'), true)
})

/** 无参数和返回值。版本新增、移除、变化和功能目录升级都必须使旧基线失效，顺序不同的版本映射仍等价。 */
test('同步后的编辑版本不能替换原稿授权', () => {
  const old = { features, revisions: { preset: 'p', changes: 'c' } }
  assert.equal(displayChanged(old, { ...old, revisions: { changes: 'c', preset: 'p' } }), false)
  for (const revisions of [{}, { preset: 'p', changes: 'other' }, { ...old.revisions, deploy: 'd' }]) {
    assert.equal(displayChanged(old, { ...old, revisions }), true)
  }
  assert.equal(displayChanged(old, { ...old, features: features.slice(1) }), true)
})

/** 无参数或返回值。新用户的空版本表应可用，目录错位、缺项和并发覆盖被接受时断言失败。 */
test('仅以完整读取和确认过的保存回执更新预设', () => {
  const entry = { ...features[0], label: '改动' }
  const values = { preset: 'full', changes: 'inherit' }
  const base = { features: [entry], values, revisions: {}, pending: false }
  assert.equal(checkedDisplaySettings(base), base)
  const draft = { ...base, values: { ...values, preset: 'light' } }
  const saved = { ...draft, revisions: { preset: '1' } }
  assert.equal(checkedDisplaySettings(saved, draft), saved)
  assert.throws(() => checkedDisplaySettings(draft))
  assert.throws(() => checkedDisplaySettings({ ...saved, values: { ...draft.values, changes: 'hide' } }))
  const tombstone = { ...base, revisions: { changes: '2' } }
  assert.equal(checkedDisplaySettings(tombstone), tombstone)
  for (const patch of [
    { features: [] }, { features: [entry, entry] }, { features: [{ ...entry, since: 'other' }] },
    { values: { preset: 'light' } }, { values: { ...values, changes: 'other' } }, { pending: 'false' },
    { revisions: [] }, { revisions: { preset: '' } }, { revisions: { other: '1' } },
  ]) assert.throws(() => checkedDisplaySettings({ ...base, ...patch }))
  for (const patch of [{ pending: true }, { values: { ...values, changes: 'hide' } }, { features: [{ ...entry, label: '新入口' }] }]) {
    assert.throws(() => checkedDisplaySettings({ ...saved, ...patch }, draft))
  }
})

/** 无参数和返回值。收起筛选后仍需告知用户生效条件，未分组和每个标签独立计数，搜索与布局不计数。 */
test('窄屏工具栏只统计被折叠的筛选条件', () => {
  assert.equal(filterCount(defaultView()), 0)
  assert.equal(filterCount(defaultView(true)), 1)
  const view = { ...defaultView(), query: 'api', tags: ['项目', '进展'], group: '', flags: ['dirty'], width: 480 }
  assert.equal(filterCount(view), 4)
  assert.equal(view.width, 480)
})
