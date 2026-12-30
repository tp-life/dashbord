#!/usr/bin/env node
/** Q17、Q19、Q66–Q68 通过临时工作台与浏览器协议验证看板的键盘和触控路径。
 * 仅使用本轮合成的任务。报告不含正文、身份、存储内容或真实工作台地址。 */
import { randomUUID } from 'node:crypto'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { cyclePrerequisite } from './lib/project-lifecycle.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 无参数，在页面安装控件定位器和快捷键读取故障，返回空值。原生下拉菜单由系统绘制，仅向页面交付用户选择后的值。
 * 其他按钮一律通过浏览器命中测试和输入协议触发。元素不可见或被遮挡时不伪造点击。 */
function install() {
  const ui = window.probe = {}
  // 让键位接口先返回不完整的成功响应。直到用户重试前都维持故障，避免并发刷新意外解除故障。
  const original = window.fetch.bind(window)
  ui.broken = true
  ui.reads = 0
  ui.saved = 0
  /** 接收 input（请求或地址）与 init（请求选项），返回真实响应或损坏的键位表。只计成功的读写，不记录正文。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    if (url.origin !== location.origin || url.pathname !== '/api/projects-hub/shortcuts') return original(input, init)
    const read = (init?.method ?? input.method ?? 'GET') === 'GET'
    if (read && ui.broken) return Response.json({ items: [], revisions: {}, pending: false })
    const result = await original(input, init)
    if (result.ok && read) ui.reads++
    if (result.ok && !read) ui.saved++
    return result
  }
  /** 接收 key（候选单键），给下一项下拉框派发原生变更，返回控件是否可用。保存仍由用户输入协议触发。 */
  ui.bindNext = key => {
    const select = ui.node('select[data-project-binding="next"]')
    if (!select || select.disabled) return false
    select.value = key
    select.dispatchEvent(new Event('change', { bubbles: true }))
    return true
  }
  /** 无参数，返回影子树中输入控件及组合控件的按键是否均未被截获。
   * 子元素持有焦点时也要识别祖先角色。焦点失败返回假，页面异常交给联验器并清理临时节点。 */
  ui.shadow = () => {
    const host = document.createElement('div')
    document.querySelector('[data-project-detail]').append(host)
    const tree = host.attachShadow({ mode: 'open' })
    try {
      for (const role of ['input', 'spinbutton', 'slider', 'radiogroup', 'tablist', 'toolbar']) {
        const wrapper = document.createElement(role === 'input' ? 'input' : 'div')
        if (role !== 'input') wrapper.setAttribute('role', role)
        const target = role === 'input' ? wrapper : wrapper.appendChild(document.createElement('span'))
        target.tabIndex = 0
        tree.replaceChildren(wrapper)
        target.focus()
        if (tree.activeElement !== target ||
            !target.dispatchEvent(new KeyboardEvent('keydown', { key: 'p', bubbles: true, composed: true, cancelable: true }))) return false
      }
      return true
    } finally {
      host.remove()
    }
  }
  /** 无参数，仅延迟下一次看板位置的成功回执，无返回值。实际请求仍由宿主核验并落库。
   * 页面没有在十秒内释放时自动解除等待并记录超时，防止故障导致用例误报或长期挂起。 */
  ui.holdMove = () => {
    const send = window.fetch.bind(window)
    /** 接收 input（请求或地址）及 init（可选配置），返回原始响应，宿主拒绝或请求失败照常传播。 */
    window.fetch = async (input, init) => {
      const url = new URL(input instanceof Request ? input.url : input, location.href)
      if (url.origin !== location.origin || url.pathname !== '/api/projects-hub/drafts/v1/positions' ||
          (init?.method ?? input.method) !== 'POST') return send(input, init)
      window.fetch = send
      const response = await send(input, init)
      if (response.ok) {
        await new Promise(resolve => {
          const timer = setTimeout(() => { ui.timedOut = true; resolve() }, 10000)
          /** 无参数，释放挂起的成功回执，不返回正文，重复释放无副作用。 */
          ui.release = () => { clearTimeout(timer); resolve() }
        })
      }
      return response
    }
  }
  /** 接收 selector（选择器字符串）和可选 text（按钮文字），返回唯一可见节点或空值，歧义不继续。 */
  ui.node = (selector, text) => {
    const hits = [...document.querySelectorAll(selector)].filter(el =>
      el.getClientRects().length && (!text || el.textContent.trim() === text))
    return hits.length === 1 ? hits[0] : null
  }
  /** 接收 name（区域或列的值），返回是否找到可操作的下拉框。重复轮询不会重复触发变更。 */
  ui.choose = name => {
    const select = [...document.querySelectorAll('select')].find(el => el.getClientRects().length &&
      (name === 'plan' ? el.closest('label')?.textContent.includes('项目区域') : el.closest('[role=dialog]')) &&
      [...el.options].some(o => o.value === name && !o.disabled))
    if (!select || select.disabled) return false
    if (select.value !== name) {
      select.value = name
      select.dispatchEvent(new Event('change', { bubbles: true }))
    }
    return true
  }
  /** 接收 selector（选择器）与可选 text（按钮文字），返回视口内可触控的中心坐标或空值。
   * 宽度在滚动前另行检查。定位后再次核对可视范围和实际命中，避免遮挡时误触旁边的按钮。 */
  ui.point = (selector, text) => {
    const el = ui.node(selector, text)
    if (!el || el.disabled) return null
    const rect = el.getBoundingClientRect()
    if (rect.top < 0 || rect.bottom > innerHeight || !el.contains(document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2))) {
      el.scrollIntoView({ block: 'center', inline: 'nearest', behavior: 'instant' })
    }
    const { left, top, width, height } = el.getBoundingClientRect()
    const x = left + width / 2
    const y = top + height / 2
    if (left < -1 || left + width > innerWidth + 1 || !el.contains(document.elementFromPoint(x, y))) return null
    return { x, y }
  }
  /** 无参数，检查当前任务按钮是否在视口内且可见，返回布尔值。按钮被抽屉遮挡时不算焦点恢复成功。 */
  ui.focused = () => {
    const el = document.activeElement
    if (!el?.matches('[data-task-return]')) return false
    const rect = el.getBoundingClientRect()
    return el.contains(document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2))
  }
  /** 无参数，返回需求、迭代与时间线是否各自只挂载一次。重复面板会在触摸和点击之间挤走卡片。 */
  ui.unique = () => {
    const page = document.querySelector('[data-task-board]')?.parentElement
    if (!page) return false
    const labels = [...page.querySelectorAll('button')].map(el => el.textContent.trim())
    return ['新建需求', '新建迭代', '计划甘特图'].every(name => labels.filter(label => label.startsWith(name)).length === 1)
  }
}

/** 接收 api（临时请求函数）、root（项目路径前缀）和 width（视口宽度），返回看板与单独的跨项目前置样本。
 * 各视口使用不同标题，避免上轮任务造成误判。创建或关联失败中止。 */
async function seed(api, root, width) {
  const project = await request(api, 'POST', root + 'empty', { name: '输入联验', operation_id: randomUUID() })
  const path = root + encodeURIComponent(project.id) + '/'
  const tasks = []
  for (const title of ['核对焦点', '准备一段没有自然折行点的长标题' + 'TaskTitle'.repeat(8)]) {
    tasks.push(await request(api, 'POST', path + 'tasks', {
      title, status: 'todo', remind_minutes: -1, operation_id: randomUUID(),
    }))
  }
  const upstream = await request(api, 'POST', root + 'empty', { name: '依赖核对' + width, operation_id: randomUUID() })
  const owner = { path: root + encodeURIComponent(upstream.id) + '/', project: upstream.id }
  const ready = await request(api, 'POST', owner.path + 'tasks', {
    title: '上游验收' + width, status: 'done', remind_minutes: -1, operation_id: randomUUID(),
  })
  // 两张卡片都指向同一个后继，任意一张先被打开，反向选择都应禁用。
  const follower = await request(api, 'POST', owner.path + 'tasks', {
    title: '后续复核' + width, status: 'todo', remind_minutes: -1, operation_id: randomUUID(),
    dependency_edit: { task_ids: tasks.map(row => row.id), blocked: false, waiting: false },
  })
  return { path, project, tasks, owner, ready, follower }
}

/** 接收 app（临时宿主）、browser（浏览器）、root（项目路径）以及 size（视口配置），返回本轮固定检查项。
 * 每种视口独用项目与浏览器上下文。任一关键前提失败即停止当前路径，确保不会误改另一张卡片。 */
async function sample(app, browser, root, size) {
  const { path, project, tasks, owner, ready, follower } = await seed(app.api, root, size.width)
  const tab = await browser.tab(app.base + '/#projects/' + encodeURIComponent(project.id), {
    ...size, wait: 0, isolated: true, before: '(' + install.toString() + ')()',
  })
  const report = { ...size, checks: {} }
  const modal = '[role=dialog]'
  const input = modal + ' input[data-autofocus]'
  const cards = '[data-task-board] [data-task-return]'
  const first = '[data-board-index="0"] [data-task-return]'
  const selected = 'document.activeElement === probe.node(' + JSON.stringify(first) + ')'
  /** 接收 name（固定检查名称）、condition（页面表达式）和可选 limit（毫秒数），无返回值。
   * 只认可布尔真，协议错误对象不得作为成功结果。失败时报告检查名，不透传页面异常。 */
  async function check(name, condition, limit = 5000) {
    report.checks[name] = await tab.until(condition, limit) === true
    if (!report.checks[name]) throw new Error(name)
  }
  /** 接收 name（检查名称）、selector（目标选择器）和可选 label（文字），返回输入完成信号。
   * 不可达时中止当前样本，不改用代码点击。 */
  async function press(name, selector, label = '') {
    // 抽屉打开时仍会定位焦点并滚动。跨两帧复核中心坐标，避免在布局移动时误点相邻控件。
    const locate = 'probe.point(' + JSON.stringify(selector) + ',' + JSON.stringify(label) + ')'
    const point = await tab.until(`(async () => {
      const first = ${locate}
      if (!first) return null
      await new Promise(requestAnimationFrame)
      await new Promise(requestAnimationFrame)
      const last = ${locate}
      return last && last.x === first.x && last.y === first.y ? last : null
    })()`, 3000)
    report.checks[name] = Number.isFinite(point?.x) && Number.isFinite(point?.y)
    if (!report.checks[name]) throw new Error(name)
    if (size.touch) await tab.tap(point.x, point.y)
    else await tab.click(point.x, point.y, 50)
  }
  try {
    await check('detail', '!!document.querySelector("[data-project-detail]") && innerWidth === ' + size.width +
      (size.touch ? ' && navigator.maxTouchPoints > 0' : ''), 15000)
    await check('navigation', 'probe.choose("plan") || !!probe.node("button","计划") || !!document.querySelector("[data-task-board]")')
    if (await tab.eval('!document.querySelector("[data-task-board]") && !probe.choose("plan")') === true) {
      await press('plan', 'button', '计划')
    }
    await check('board', 'document.querySelectorAll(' + JSON.stringify(cards) + ').length === 2')
    await press('shortcutFailure', 'button', '快捷键设置')
    await tab.eval('probe.broken = false')
    await press('retryShortcuts', modal + ' button', '重试')
    await check('bindings', 'probe.reads > 0 && document.querySelectorAll("select[data-project-binding]").length === 9')
    if (size.touch) {
      await check('bindingSize', '[...document.querySelectorAll("select[data-project-binding]")].every(node => node.getBoundingClientRect().height >= 40)')
      await press('cancelShortcuts', modal + ' button', '取消')
    } else {
      await check('collision', 'probe.bindNext("k") && !!document.querySelector("[aria-invalid=true][data-project-binding]") && probe.node("[role=dialog] button","保存")?.disabled')
      await check('remap', 'probe.bindNext("x") && probe.node("[role=dialog] button","保存")?.disabled === false')
      await tab.eval('probe.beforeSave = probe.reads')
      await press('saveKey', modal + ' button', '保存')
      await check('reloaded', 'probe.saved === 1 && probe.reads > probe.beforeSave')
    }
    await check('shortcutClosed', '!document.querySelector("[role=dialog]")')
    report.checks.unique = await tab.eval('probe.unique()') === true
    report.checks.width = await tab.eval('document.documentElement.scrollWidth <= innerWidth + 1 && ' +
      '[...document.querySelectorAll("[data-board-index]")].every(el=>el.getBoundingClientRect().right <= innerWidth + 1)') === true
    if (size.touch) {
      report.checks.touchControls = await tab.eval(`[...document.querySelectorAll('[data-board-index]')].every(row => {
        const controls = row.querySelectorAll('button[aria-label^="移动任务"],button[title^="快捷移至"]')
        return controls.length === 2 && [...controls].every(btn => btn.getBoundingClientRect().height >= 40 &&
          getComputedStyle(btn).visibility === 'visible' && Number(getComputedStyle(btn).opacity) > 0)
      })`) === true
      await press('open', first)
    } else {
      await check('editorScope', 'probe.shadow()')
      await tab.eval('document.activeElement.blur()')
      // 真实按键打开快速切换，核对读屏描述的唯一当前项。退出后不应穿透到卡片或写入页面。
      await tab.key('p', 80)
      await check('switchSelected', `(() => {
        const input = document.activeElement
        if (input?.getAttribute('aria-controls') !== 'projects-switch-results') return false
        const list = document.getElementById('projects-switch-results')
        const options = list?.querySelectorAll('[role=option]')
        const selected = list?.querySelectorAll('[aria-selected=true]')
        return options?.length > 0 && options.length <= 60 && selected?.length === 1 &&
          selected[0].id === input.getAttribute('aria-activedescendant')
      })()`)
      await tab.key('Escape', 100)
      await check('switchClosed', '!document.querySelector("[role=dialog]")')
      await tab.eval('document.activeElement.blur()')
      await tab.key('j', 80)
      await check('oldKeyInactive', '!document.activeElement.closest("[data-board-index]") && !document.querySelector("[role=dialog]")')
      await tab.key('x', 80)
      await check('first', selected + ' && probe.focused()')
      await tab.key('x', 80)
      await check('next', 'document.activeElement.closest("[data-board-index]")?.dataset.boardIndex === "1" && probe.focused()')
      await tab.key('k', 80)
      await check('previous', selected + ' && probe.focused()')
      await tab.key('Enter', 100)
    }
    await check('drawer', '!!probe.node(' + JSON.stringify(input) + ')')
    const before = await tab.eval('probe.node(' + JSON.stringify(input) + ').value')
    const target = tasks.find(row => row.title === before)
    if (!target) throw new Error('target')
    await press('title', input)
    await tab.eval('document.activeElement.select()')
    await tab.type('输入核对')
    await tab.key('p', 80)
    await check('inputScope', 'document.activeElement.matches("input[data-autofocus]") && document.querySelectorAll("[role=dialog]").length === 1')
    await tab.key('Escape', 100)
    await check('dirtyGuard', 'document.activeElement.textContent.trim() === "继续编辑"')
    if (size.touch) await press('continue', modal + ' button', '继续编辑')
    else await tab.key('Enter', 100)
    await check('retained', '!probe.node("[role=dialog] button","继续编辑") && probe.node(' + JSON.stringify(input) + ')?.value === "输入核对"')
    // 保持同一份未保存表单，在控制端回收再恢复前置。只靠真实项目事件刷新，不关闭抽屉或重选任务。
    await press('prerequisites', modal + ' button', '选择前置任务 · 0')
    const options = 'probe.node(' + JSON.stringify('select[aria-label="添加前置任务"]') + ')?.options'
    await check('cycleRejected', 'Array.from(' + options + ' || []).some(o => o.disabled && o.value === ' + JSON.stringify(follower.id) + ')')
    await check('chooseReady', 'probe.choose(' + JSON.stringify(ready.id) + ')')
    const selectedTask = '!!probe.node("[role=dialog] button","解除") && document.querySelector("[role=dialog]").innerText.includes(' +
      JSON.stringify(ready.title) + ')'
    await check('selectedReady', selectedTask)
    await press('searchPrerequisites', modal + ' input[aria-label="搜索前置任务"]')
    await tab.type(follower.title)
    await check('independentSelection', selectedTask + ' && ' + options + '?.length === 2')
    await cyclePrerequisite(app.api, owner, ready.id, async () => {
      // 无参数，等待缺失提示和标题清除。原关系仍可手动解除，超时由检查函数中止。
      await check('removedTarget', '!!probe.node("[role=dialog] button","解除") && ' +
        'document.querySelector("[role=dialog]").innerText.includes("无法读取前置任务 1") && !(' + selectedTask + ')')
    })
    await check('restoredTarget', selectedTask + ' && probe.node(' + JSON.stringify(input) + ')?.value === "输入核对"')
    await press('save', modal + ' button', '保存')
    await check('saved', '!document.querySelector("[role=dialog]") && probe.node(' + JSON.stringify(first) + ')?.textContent === "输入核对"')
    report.checks.focusReturn = await tab.until(selected + ' && probe.focused()', 1800) === true
    const move = '[data-board-index="0"] button[aria-label^="移动任务"]'
    if (size.touch) await press('move', move)
    else {
      await tab.key('Tab', 120)
      await check('moveTab', 'document.activeElement === probe.node(' + JSON.stringify(move) + ')')
      await tab.key('Enter', 80)
    }
    if (size.touch) {
      await check('moveControls', `(() => {
        const controls = document.querySelectorAll('[role=dialog] select, [role=dialog] button.ui-btn-primary')
        return controls.length >= 3 && [...controls].every(node => {
          const rect = node.getBoundingClientRect()
          return rect.height >= 40 && rect.left >= 0 && rect.right <= innerWidth + 1
        })
      })()`)
    }
    await check('destination', 'probe.choose("doing")')
    await press('confirm', modal + ' button', '确认移动')
    await check('moved', 'document.querySelector(\'[data-board-column="doing"] [data-task-return]\')?.textContent === "输入核对" && ' +
      'document.querySelector("[data-task-board]")?.getAttribute("aria-busy") === "false"')
    const saved = (await request(app.api, 'GET', path + 'plan')).tasks
    const other = tasks.find(row => row.id !== target.id)
    report.checks.persisted = saved.length === 2 &&
      saved.some(row => row.id === target.id && row.title === '输入核对' && row.status === 'doing' &&
        row.work?.dependencies?.[ready.id] === 1 && Object.keys(row.work.dependencies).length === 1) &&
      saved.some(row => row.id === other.id && row.title === other.title && row.status === 'todo')
    report.checks.afterMove = await tab.until('probe.focused() && document.activeElement.textContent === "输入核对"', 1500) === true
    report.checks.uniqueAfterMove = await tab.eval('probe.unique()') === true
    if (!size.touch) {
      // 第二次明确移动时延迟成功回执。用户在此期间已用快捷键切到输入框，不能再把焦点拉回卡片。
      await tab.eval('probe.holdMove()')
      await press('moveBack', '[data-board-column="doing"] button[aria-label^="移动任务"]')
      await check('backDestination', 'probe.choose("todo")')
      await press('backConfirm', modal + ' button', '确认移动')
      await check('delayed', '!!probe.release && !document.querySelector("[role=dialog]")')
      await tab.key('n', 100)
      await check('quick', 'document.activeElement.matches("[data-project-quick]")')
      await tab.eval('probe.release()')
      await check('settled', 'document.querySelector("[data-task-board]")?.getAttribute("aria-busy") === "false" && ' +
        'document.querySelectorAll(\'[data-board-column="todo"] [data-task-return]\').length === 2')
      report.checks.noFocusTheft = await tab.eval('!probe.timedOut && document.activeElement.matches("[data-project-quick]")') === true
      const latest = (await request(app.api, 'GET', path + 'plan')).tasks
      report.checks.returned = latest.length === 2 && latest.some(row => row.id === target.id && row.status === 'todo')
    }
    // 通过真实选择器挂接另一张卡片。搜索仅限本项目且排除自身，不能将跨项目前置误作父级。
    await press('openChild', cards, other.title)
    await press('openParents', modal + ' button', '选择父任务')
    await press('searchParents', modal + ' input[aria-label="搜索父任务"]')
    await tab.type('输入核对')
    const parentSelect = 'probe.node(' + JSON.stringify(modal + ' select[aria-label="父任务候选"]') + ')'
    await check('parentScope', parentSelect + '?.options.length === 2 && ' + parentSelect +
      '.options[1].value === ' + JSON.stringify(target.id))
    await check('selectParent', 'probe.choose(' + JSON.stringify(target.id) + ')')
    await check('parentPreview', '!!probe.node("[role=dialog] button","更换父任务") && ' +
      'document.querySelector("[role=dialog]").innerText.includes("输入核对")')
    await press('saveChild', modal + ' button', '保存')
    await check('childSaved', '!document.querySelector("[role=dialog]") && ' +
      'document.querySelector("[data-task-board]")?.getAttribute("aria-busy") === "false"')
    const child = (await request(app.api, 'GET', path + 'plan')).tasks.find(row => row.id === other.id)
    report.checks.attached = child?.work?.parent_task_id === target.id && child.status === 'todo'
    if (!report.checks.attached) throw new Error('attached')

    // 仍打开原父任务时由控制端更新子项。等待新标题出现，排除重新读取期间暂时移除勾选框造成的误报。
    await press('openParent', cards, '输入核对')
    await check('finishParent', 'probe.choose("done")')
    const approval = modal + ' input[aria-label="确认保留未完事项"]'
    const checked = 'probe.node(' + JSON.stringify(approval) + ')?.checked'
    await press('approveChild', approval)
    await check('approvalRecorded', checked + ' === true')
    await request(app.api, 'PUT', root + 'tasks/' + encodeURIComponent(child.id), {
      ...child, expected_updated_at: child.updated_at, title: '子任务版本已更新',
    })
    await check('approvalRevoked', checked + ' === false && document.querySelector("[role=dialog]").innerText.includes("子任务 · 子任务版本已更新")')
    await press('approveAgain', approval)
    await check('freshApproval', checked + ' === true')
    await press('saveParent', modal + ' button', '保存')
    await check('parentSaved', '!document.querySelector("[role=dialog]")')
    const family = (await request(app.api, 'GET', path + 'plan')).tasks
    report.checks.onlyParentDone = family.some(row => row.id === target.id && row.status === 'done' && !row.end_reason) &&
      family.some(row => row.id === child.id && row.title === '子任务版本已更新' && row.status === 'todo' &&
        row.work?.parent_task_id === target.id)

    // 在同一批目录条目上切换主题与密度。只在临时页面设置主题属性，避免写入宿主偏好或触发跨端同步。
    await tab.eval('location.hash = "#projects/all"')
    const modes = '[aria-label="项目视图"] button'
    const row = JSON.stringify('[data-project-row="' + project.id + '"]')
    await check('directory', '!!probe.node(' + row + ') && !!document.querySelector("[data-project-results][aria-busy=false]")')
    const colors = new Map()
    for (const theme of ['light', 'dark']) {
      await tab.eval('document.documentElement.dataset.theme = ' + JSON.stringify(theme))
      let regular
      for (const [mode, label] of [['list', '列表'], ['compact', '紧凑']]) {
        const name = theme + '-' + mode
        await press(name + '-tap', modes, label)
        await check(name, 'probe.node(' + JSON.stringify(modes) + ',' + JSON.stringify(label) + ')?.getAttribute("aria-pressed") === "true" && ' +
          'document.documentElement.scrollWidth <= innerWidth + 1 && !!probe.point(' + row + ')')
        // 读取实际行内边距及文字色。仅切换按钮或主题属性但样式未生效时不能通过。
        const metrics = await tab.eval('(() => { const row = probe.node(' + row + '); return {' +
          'padding: parseFloat(getComputedStyle(row).paddingTop), color: getComputedStyle(row.querySelector(".text-ink")).color } })()')
        if (mode === 'list') regular = metrics?.padding
        else report.checks[theme + '-density'] = Number.isFinite(regular) && metrics?.padding < regular
        if (theme === 'light') colors.set(mode, metrics?.color)
        else report.checks[mode + '-theme'] = !!metrics?.color && !!colors.get(mode) && metrics.color !== colors.get(mode)
      }
    }

  } catch (err) {
    report.failure = Object.hasOwn(report.checks, err.message) ? err.message : 'unexpected'
  } finally {
    await tab.close()
  }
  report.passed = !report.failure && Object.values(report.checks).every(Boolean)
  return report
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-input-'))
const children = []
let browser
try {
  const app = await startDashbord(binary, join(dir, 'data'), children)
  const root = await emptyWorkspace(app.api)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  const samples = []
  for (const size of [{ width: 360, height: 740, touch: true }, { width: 768, height: 1024, touch: true }, { width: 1366, height: 820, touch: false }]) {
    samples.push(await sample(app, browser, root, size))
  }
  const passed = samples.every(row => row.passed)
  console.log(JSON.stringify({ version: 1, build, samples, passed }))
  if (!passed) process.exitCode = 1
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
