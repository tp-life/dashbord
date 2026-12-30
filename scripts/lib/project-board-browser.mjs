/** 看板交互采样只在本轮独立 Chrome 上下文中执行。计时使用页面时钟，不包含建库、导航与控制协议轮询。 */

/** 接收 project（项目标识），在详情定位计划入口。返回页面是否准备好，导航或加载尚未完成时返回假，无写入。 */
export function openBoard(project) {
  if (document.querySelector('[data-project-detail]')?.dataset.projectDetail !== project) return false
  if (document.querySelector('[data-task-board] [data-board-index]')) return true
  if (!window.__boardOpening) {
    const link = [...document.querySelectorAll('button,[role="tab"]')].find(node =>
      node.getClientRects().length && ['计划', '查看项目计划', '打开计划'].includes(node.textContent.trim()))
    if (link) { window.__boardOpening = true; link.click() }
  }
  return false
}

/** 接收 project（独立样本项目标识）及 conflict（是否发送过期锚点），返回真实鼠标输入需要的坐标。
 * 仅在待办列将第一张移到第二张之后，用第三张作锚点。前置条件不满足直接抛错，操作结果异步写入本页脱敏记录。 */
export async function armBoard(project, conflict) {
  const board = document.querySelector('[data-task-board]')
  const path = '/api/projects-hub/' + encodeURIComponent(project)
  const original = window.fetch.bind(window)
  const report = { browser: navigator.userAgent, writes: 0, longTasks: [], missedFrames: 0, worstGap: 0 }
  const rawFrames = []
  const long = []
  const observer = new PerformanceObserver(list => long.push(...list.getEntries()))
  if (!PerformanceObserver.supportedEntryTypes.includes('longtask')) throw new Error('浏览器缺少长任务观测')
  observer.observe({ type: 'longtask' })

  /** 接收 index（待办列下标），返回已挂载的卡片外框。缺少目标时由调用方判为样本失效。 */
  function row(index) {
    return board.querySelector('[data-board-column="todo"][data-board-index="' + index + '"]')
  }
  /** 接收 node（卡片外框），返回当前项目中的任务标识。跨项目、无标题或无效复合键均中止采样。 */
  function identity(node) {
    const [owner, id] = JSON.parse(node.querySelector('[data-task-return]').dataset.taskReturn)
    if (owner !== project || !id) throw new Error('任务定位不属于样本项目')
    return id
  }
  /** 无参数，返回下一次绘制机会的时间戳。后台标签不推进采样，外层超时将该轮列为失败。 */
  function frame() {
    return new Promise(resolve => requestAnimationFrame(resolve))
  }
  row(0).scrollIntoView({ block: 'center', inline: 'nearest' })
  // 先让滚动与分段挂载稳定，再按本机刷新间隔估算缺失帧数，避免把 120Hz 设备当作 60Hz。
  let last = await frame()
  for (let i = 0; i < 12; i++) {
    const now = await frame()
    rawFrames.push(now - last)
    last = now
  }
  report.period = rawFrames.sort((a, b) => a - b)[5]
  if (!(report.period > 0 && report.period < 50)) throw new Error('浏览器帧基线不稳定')
  const [first, second, third] = [0, 1, 2].map(index => identity(row(index)))
  if (new Set([first, second, third]).size !== 3) throw new Error('样本卡片标识重复')
  let released
  let responseAt
  let failure
  let readBack = false

  /** 接收 input 和 init（浏览器请求参数），返回真实宿主响应。
   * 只观察当前项目的位置请求与重读。冲突轮仅替换锚点版本，给本地绘制预留可控窗口，真实服务仍执行版本校验。
   * 其他请求及凭据保持原样，报告仅保留耗时、状态码和核验结果，写请求不重试。 */
  window.fetch = async function observe(input, init) {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    if (url.origin !== location.origin) return original(input, init)
    const draft = url.pathname === '/api/projects-hub/drafts/v1/positions'
    if (!draft && url.pathname !== path + '/tasks/position') {
      const refresh = responseAt !== undefined && url.pathname === path + '/plan'
      const result = await original(input, init)
      if (refresh && result.ok) readBack = true
      return result
    }
    report.writes++
    const request = new Request(input, init)
    const body = await request.clone().json()
    const position = draft ? body.position : body
    if (released === undefined || report.writes !== 1 || request.method !== 'POST' ||
        (draft && body.project_id !== project) || position.id !== first || position.anchor_id !== third ||
        position.from_column !== 'todo' || position.to_column !== 'todo' || position.after || !position.anchor_version) {
      failure = 'intent'
      throw new Error('放置请求与目标不符')
    }
    if (conflict) {
      position.anchor_version = '2000-01-01T00:00:00Z'
      await new Promise(resolve => setTimeout(resolve, 200))
    }
    const sent = performance.now()
    const result = await original(conflict ? new Request(request, { body: JSON.stringify(body) }) : request)
    // 计时覆盖响应体读取。只保留回执是否可核对，操作号、工作区标识和错误正文不进入报告。
    const receipt = await result.clone().json()
    responseAt = performance.now()
    report.status = result.status
    if (!conflict && (!Number.isSafeInteger(receipt.changed) || receipt.changed < 1 ||
        (draft && (receipt.project_id !== project || receipt.task_id !== first ||
          receipt.operation_id !== body.operation_id || receipt.scope !== body.scope)))) failure = 'receipt'
    report.submit = { ms: responseAt - sent }
    report.receipt = { ms: responseAt - released }
    if (result.status !== (conflict ? 409 : 200)) failure = 'response'
    return result
  }

  /** 接收 moved（是否期望已交换），返回三张卡片在页面上的真实顺序是否正确。
   * 标识、几何顺序和可见性都要匹配，排除仅有占位或已经滚出视口的情况。读取异常由外层采样统一登记。 */
  function matches(moved) {
    const items = [row(0), row(1), row(2)]
    const expected = moved ? [second, first, third] : [first, second, third]
    let bottom = 0
    return items.every((node, index) => {
      if (!node || identity(node) !== expected[index]) return false
      const rect = node.getBoundingClientRect()
      if (!rect.width || !rect.height || rect.top < bottom - 1 || rect.bottom > innerHeight) return false
      bottom = rect.bottom
      return true
    })
  }

  /** 无参数，等待位置绘制、提交和刷新后，独立读取宿主确认原始顺序或新顺序。超时与错位按失败报告，禁止仅凭 HTTP 成功判定移动。 */
  async function observeFrames() {
    let previous = released
    let correct
    let restored
    let finished
    while (performance.now() - released < 20000) {
      const tick = await frame()
      const now = performance.now()
      if (failure) break
      if (!board.isConnected || document.hidden) { failure = 'detached'; break }
      if (tick > previous) {
        const gap = tick - previous
        report.worstGap = Math.max(report.worstGap, gap)
        report.missedFrames += Math.max(0, Math.round(gap / report.period) - 1)
        previous = tick
      }
      // 连续两帧确认同一位置。首帧记录布局命中，下一次回调给出经过一次绘制机会后的保守上界。
      const moved = matches(true)
      if (!report.paint && moved && correct) report.paint = { ms: now - released }
      if (moved && !correct) report.layout = { ms: now - released }
      correct = moved
      if (responseAt === undefined) continue
      const final = conflict ? matches(false) : moved
      if (conflict && final && restored && !report.rollback) report.rollback = { ms: now - responseAt }
      restored = final
      const idle = final && readBack && board.getAttribute('aria-busy') === 'false'
      if (idle && finished) {
        report.settled = { ms: now - released }
        break
      }
      finished = idle
    }
    const end = performance.now()
    await frame()
    long.push(...observer.takeRecords())
    observer.disconnect()
    report.longTasks = long.filter(item => item.startTime < end && item.startTime + item.duration > released)
      .map(item => ({ start: item.startTime - released, duration: item.duration }))
    if (!report.settled) { report.failure = failure || 'timeout'; return }
    // 核实完整计划的持久化顺序，独立读取不进入渲染或提交计时。已失效草稿不能在关闭时被自动续交。
    const response = await original(path + '/plan', { cache: 'no-store' })
    if (!response.ok) { report.failure = 'readback'; return }
    const plan = await response.json()
    const todo = plan.tasks.filter(task => task.project_id === project && task.column_id === 'todo')
      .sort((a, b) => a.sort_order - b.sort_order || a.number - b.number)
    const expected = conflict ? [first, second, third] : [second, first, third]
    report.persisted = plan.tasks.length === 10000 && todo.length === 8000 && expected.every((id, index) => todo[index]?.id === id)
    if (!report.persisted || !report.paint || (conflict && !report.rollback)) report.failure = 'position'
  }

  /** 接收 event（浏览器原生放置事件），无返回值。使用事件时间戳纳入主线程排队开销，仅记录一次真实释放。 */
  board.addEventListener('drop', event => {
    if (!event.isTrusted || !row(1)?.contains(event.target)) return
    released = event.timeStamp
    observeFrames().catch(() => { report.failure = 'measurement' }).finally(() => {
      window.fetch = original
      observer.disconnect()
      window.__boardResult = report
    })
  }, { capture: true, once: true })

  /** 接收 index（卡片下标）和 ratio（纵向比例），返回卡片左侧非按钮区域的视口坐标。落点被遮挡时拒绝发出输入。 */
  function point(index, ratio) {
    const node = row(index)
    const rect = node.querySelector('[draggable="true"]').getBoundingClientRect()
    const x = Math.round(rect.left + 7)
    const y = Math.round(rect.top + rect.height * ratio)
    if (!node.contains(document.elementFromPoint(x, y))) throw new Error('拖动坐标被遮挡')
    return { x, y }
  }
  if (!matches(false)) throw new Error('看板首段未稳定')
  return { start: point(0, 0.45), end: point(1, 0.78) }
}
