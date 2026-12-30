#!/usr/bin/env node
/** 临时工作区联验学习目标。只使用对外接口和真实页面，不修改现有数据、模型配置或个人仓库。 */
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const root = mkdtempSync(join(tmpdir(), 'practice-goal-views-'))
const children = []

/** scenes 接收隔离实例 app（对象）和已保存的目标 goal（对象）。异步核对共享知识点的两个场景，写入失败或判分串场时抛错。 */
async function scenes(app, goal) {
  /** request 接收相对路径字符串和可选请求体对象，返回接口结果对象。拒绝写入时附带原错误。 */
  async function request(path, body) {
    const result = await app.api(body ? 'POST' : 'GET', '/api/practice/' + path, body)
    assert.equal(result.status, 200, result.text)
    return result.json
  }
  const id = randomUUID()
  const { concept_id: concept, concept: name } = goal.nodes[1]
  assert.ok(concept)
  const second = '分布式任务'
  await request('goals', {
    id,
    operation: id,
    goal: {
      title: '消息交接',
      subject: second,
      status: 'active',
      minutes: 20,
      criteria: '验证关闭流程',
      accepted: [],
      nodes: [{ id: randomUUID(), title: '处理关闭信号', minutes: 10, requires: [], concept_id: concept, concept: name }],
    },
  })
  // 同一知识点使用同一道客观题，故意提交相反的答案，分别核对每个场景的成绩与证据编号。
  const items = (await request('training')).starter.slice(0, 1)
  const attempts = []
  for (const [scene, answer] of [
    [goal.subject, 'A'],
    [second, 'B'],
  ]) {
    const initial = await request('training', {
      action: 'start',
      id: randomUUID(),
      set: { title: '边界检查', mode: 'strict', scene, concept, items },
    })
    const submitted = await request('training', { action: 'submit', id: randomUUID(), base: initial.id, answer, raw: 'good' })
    attempts.push(submitted.id)
  }
  // 单次客观题答对不能直接提升理解等级。仅在第二场景提交独立讲解与复核，要求两个等级实际分开。
  const explanation = randomUUID()
  await request('mastery', {
    id: explanation,
    root: explanation,
    concept,
    scene: second,
    kind: 'explain',
    body: '先停止新请求并等待发送方退出，再关闭通道。',
    shared: false,
  })
  const feedback = { strength: '说明了关闭时机', gap: '异常退出', question: '如何等待', answer: '等待组', next: '补充取消分支' }
  await request('mastery', {
    id: randomUUID(),
    root: explanation,
    parents: [explanation],
    concept,
    scene: second,
    kind: 'review',
    rubric: { reviewer: '同伴', reference: '关闭流程', scores: [2, 2, 2, 2], feedback: Array(4).fill(feedback) },
  })
  for (const [i, scene] of [goal.subject, second].entries()) {
    const { result } = await request('mastery?' + new URLSearchParams({ concept, scene }))
    assert.deepEqual(result.cases.map((c) => c.entry.id).sort(), (i ? [attempts[i], explanation] : [attempts[i]]).sort())
    assert.equal(result.level, i + 1)
    assert.equal(result.memory.passed, i)
    assert.equal(result.memory.failed, 1 - i)
  }
}

/** verify 无参数。返回异步验收任务。草稿误写、循环误删、视图定位变化或网络超时均抛错。 */
async function verify() {
  const app = await startDashbord(resolve(process.argv[2] || 'bin/dashbord'), join(root, 'data'), children)
  const feature = (await app.api('GET', '/api/features')).json.find((f) => f.id === 'practice')
  if (!feature.enabled) assert.equal((await app.api('PUT', '/api/features/practice', { enabled: true })).status, 200)
  const browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
  const tab = await browser.tab(app.base + '/#practice/goals', { wait: 1100 })

  /** wait 接收浏览器表达式字符串，等待异步刷新。超时抛出表达式及页面末尾内容，无业务返回值。 */
  async function wait(expr) {
    assert.ok(await tab.until(expr, 9000), expr + '\n' + (await tab.eval('document.body.innerText.slice(-1300)')))
  }
  /** click 接收按钮文字字符串，等待按钮可操作再点击。超时报错，无业务返回值。 */
  async function click(label) {
    await wait(
      `[...document.querySelectorAll('button')].some(b=>{if(b.disabled||!b.getClientRects().length||b.innerText.trim()!==${JSON.stringify(label)})return false;b.click();return true})`,
    )
  }
  /** goals 无参数，异步读取当前正式目标数组。网络失败时抛错，不从浏览器缓存推断结果。 */
  async function goals() {
    return (await app.api('GET', '/api/practice/goals')).json.items
  }
  /** rename 接收步骤新名称字符串，替换已聚焦输入框文本。焦点不在节点名称上或编辑失败时抛错，无业务返回值。 */
  async function rename(title) {
    await wait("document.activeElement.ariaLabel==='节点名称'")
    await tab.eval('document.activeElement.select()')
    await tab.type(title)
    await wait('document.activeElement.value===' + JSON.stringify(title))
  }
  await tab.eval('window.confirm=()=>true')
  for (const entry of ['新建目标', '掌握 Go 并发']) {
    await click(entry)
    await wait("!!document.querySelector('[aria-label=节点名称]')")
    await tab.eval("document.querySelector('[aria-label=节点名称]').focus()")
    await rename('不应写入的步骤')
    await click('取消')
    await wait("!document.querySelector('[aria-label=节点名称]')")
    assert.deepEqual(await goals(), [])
  }
  await click('掌握 Go 并发')
  await wait("document.body.innerText.includes('核对路线 · 1 个起点 · 2 项验收条件')")
  await click('添加阶段')
  await click('添加章节')
  await wait("document.querySelector('[aria-label=所属章节]')?.options.length===3")
  for (const i of [0, 1]) {
    await tab.eval(
      `(()=>{const el=document.querySelectorAll('[aria-label=所属章节]')[${i}];el.selectedIndex=${i + 1};el.dispatchEvent(new Event('change',{bubbles:true}))})()`,
    )
  }
  await click('确认创建')
  await wait("document.body.innerText.includes('编辑路线')")
  const before = (await goals())[0]
  const goal = before.goal
  const step = goal.nodes[1]
  assert.notEqual(step.chapter, goal.nodes[0].chapter)
  assert.deepEqual(step.requires, [goal.nodes[0].id])
  for (const view of ['目录', '路线图', '进度看板']) {
    await click(view)
    await click(step.title)
    await wait('document.activeElement.value===' + JSON.stringify(step.title))
    await rename(view + '中的修订')
    await click('保存修订')
    step.title = view + '中的修订'
    const restored = `[...document.querySelectorAll('button[aria-pressed=true]')].some(b=>b.innerText===${JSON.stringify(view)}) && document.activeElement.querySelector('button[title=编辑此步骤]')?.innerText===${JSON.stringify(step.title)}`
    await wait(restored)
    assert.deepEqual((await goals())[0].goal, goal)
    await click(step.title)
    await rename('放弃此次编辑')
    await click('取消')
    await wait(restored)
    assert.deepEqual((await goals())[0].goal, goal)
  }
  // 给不同章节的步骤设同名，再加反向边。解除新边后已有边、知识点和进度均须保留。
  await click(step.title)
  await rename(goal.nodes[0].title)
  await tab.eval('document.querySelector(\'[role=group][aria-label*="第 1 步"] details input[type=checkbox]\').click()')
  await wait(`[...document.querySelectorAll('button')].some(b=>b.disabled && b.innerText==='保存修订')`)
  const cycle = await tab.eval("document.querySelector('[aria-label=循环依赖]').innerText")
  assert.match(cycle, /第 1 章.*第 1 步.*→.*第 2 章.*第 2 步.*→.*第 1 章.*第 1 步/)
  await click('解除第 1 步对第 2 步的依赖')
  await wait("!document.querySelector('[aria-label=循环依赖]')")
  assert.deepEqual((await goals())[0].goal, goal)
  await click('保存修订')
  await wait("document.body.innerText.includes('已完成 0/4 步') && document.body.innerText.includes('待学习 · 4')")
  step.title = goal.nodes[0].title
  assert.deepEqual((await goals())[0].goal, goal)
  await tab.eval('location.reload()')
  await wait("document.body.innerText.includes('内置模板 · 掌握 Go 并发') && document.body.innerText.includes('编辑路线')")
  assert.deepEqual((await goals())[0].goal, goal)
  await scenes(app, goal)
  browser.close()
  console.log('通过手动与模板取消、三视图修改及返回、跨章同名环路修正、刷新与两目标专项成绩隔离')
}

try {
  await verify()
} finally {
  for (const child of children) child.kill()
  await sleep(400)
  rmSync(root, { recursive: true, force: true, maxRetries: 3 })
}
