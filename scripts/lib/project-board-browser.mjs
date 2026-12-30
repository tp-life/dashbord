/** 看板交互采样只在本轮独立 Chrome 上下文中执行。计时使用页面时钟，不包含建库、导航与控制协议轮询。 */

/** 接收 project（项目标识）和 baseline（是否原版），在详情定位计划入口。返回页面是否准备好，加载时返回假，无写入。 */
export function openBoard(project, baseline = false) {
  if (baseline) {
    if (location.hash !== '#projects/' + project) return false
    if (document.querySelector('.ui-vivid [role="button"][draggable="true"]')) return true
  } else {
    if (document.querySelector('[data-project-detail]')?.dataset.projectDetail !== project) return false
    if (document.querySelector('[data-task-board] [data-board-index]')) return true
  }
  if (!window.__boardOpening) {
    const link = [...document.querySelectorAll('button,[role="tab"]')].find(node =>
      node.getClientRects().length && ['计划', '查看项目计划', '打开计划'].includes(node.textContent.trim()))
    if (link) { window.__boardOpening = true; link.click() }
  }
  return false
}

/** 接收 project（样本标识）、conflict（是否发送过期锚点）、pair（对照版本及前三项标识）、
 * route（可选的距离或筛选场景及方向）和 makeRoute（完整顺序计算函数），返回鼠标坐标或延迟定位标志。
 * 对照轮将第二张移到首位，避免两版向下拖动时对移出位置的解释不同。普通轮仍将第一张移至第二张后。前置条件不满足时抛错。 */
export async function armBoard(project, conflict, pair, route, makeRoute) {
  const baseline = pair?.baseline
  const board = baseline
    ? document.querySelector('.ui-vivid [role="button"][draggable="true"]')?.parentElement?.parentElement
    : document.querySelector('[data-task-board]')
  if (baseline && board?.childElementCount !== 8000) throw new Error('未找到完整的原版待办列')
  const path = '/api/projects-hub/' + encodeURIComponent(project)
  const original = window.fetch.bind(window)
  const report = { browser: navigator.userAgent, writes: 0, longTasks: [], missedFrames: 0, worstGap: 0 }
  const rawFrames = []
  const long = []
  const observer = new PerformanceObserver(list => long.push(...list.getEntries()))
  if (!PerformanceObserver.supportedEntryTypes.includes('longtask')) throw new Error('浏览器缺少长任务观测')
  observer.observe({ type: 'longtask' })

  /** 接收 index（可见下标）与 lane（列标识，默认待办），返回已挂载的卡片外框。缺少目标时由调用方判为样本失效。 */
  function row(index, lane = 'todo') {
    if (baseline) return board.children[index]
    return board.querySelector('[data-board-column="' + lane + '"][data-board-index="' + index + '"]')
  }
  /** 接收 node（卡片外框），返回当前项目中的任务标识。跨项目、无标题或无效复合键均中止采样。 */
  function identity(node) {
    if (baseline) {
      // 原版只展示项目内编号。仅在受控的固定标题样本中用编号映射，移动请求和落盘再用完整标识核对。
      const title = node.querySelector('[draggable="true"]')?.firstElementChild
      const number = Number(title?.firstElementChild?.textContent.slice(1))
      if (!pair.ids[number - 1] || title.children[1]?.textContent !== '任务 q69-' + number) throw new Error('旧版任务身份不符')
      return pair.ids[number - 1]
    }
    const [owner, id] = JSON.parse(node.querySelector('[data-task-return]').dataset.taskReturn)
    if (owner !== project || !id) throw new Error('任务定位不属于样本项目')
    return id
  }
  /** 无参数，返回下一次绘制机会的时间戳。后台标签不推进采样，外层超时将该轮列为失败。 */
  function frame() {
    return new Promise(resolve => requestAnimationFrame(resolve))
  }
  let move
  let baselineOrder
  if (!pair) {
    // 读取和排序一万条记录都放在校准帧间隔之前。跨版本旧库没有列标识，另用固定编号序列核对。
    const response = await original(path + '/plan', { cache: 'no-store' })
    if (!response.ok) throw new Error('无法读取初始顺序')
    baselineOrder = makeRoute((await response.json()).tasks, project, route?.scenario ?? (conflict ? 'conflict' : 'commit'), route?.reverse)
  }
  if (route) {
    move = baselineOrder
    report.reverse = route.reverse
    report.hidden = move.hidden
    if (route.scenario === 'filtered') {
      // 通过界面的优先级条件改变真实可见范围。不能直接筛掉 DOM 节点，否则页面的锚点仍然来自完整列。
      const select = document.querySelector('select[aria-label="筛选任务优先级"]')
      if (!select?.getClientRects().length) throw new Error('找不到优先级筛选')
      select.value = '3'
      select.dispatchEvent(new Event('change', { bubbles: true }))
      await frame()
      await frame()
    }
  }
  const origin = move ? row(move.startIndex, move.from) : row(0)
  origin.scrollIntoView({ block: 'center', inline: 'nearest' })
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
  if (pair && (third !== pair.ids[2] || !pair.ids.includes(first) || !pair.ids.includes(second))) throw new Error('对照项目首段不符')
  if (baselineOrder && (identity(origin) !== baselineOrder.card || identity(row(baselineOrder.targetIndex, baselineOrder.to)) !== baselineOrder.anchor)) {
    throw new Error('当前筛选和完整顺序不一致')
  }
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
    const legacy = url.pathname === path + '/tasks/move'
    if (!draft && !legacy && url.pathname !== path + '/tasks/position') {
      const refresh = responseAt !== undefined && url.pathname === path + '/plan'
      const result = await original(input, init)
      if (refresh && result.ok) {
        // 对照含无忙碌标记的旧版，须等重读正文下载完。新版常规采样另有看板忙碌状态约束。
        if (pair) result.clone().arrayBuffer().then(() => { readBack = true }, () => { failure = 'readback' })
        else readBack = true
      }
      return result
    }
    report.writes++
    const request = new Request(input, init)
    const raw = await request.clone().arrayBuffer()
    report.requestBytes = raw.byteLength
    const body = JSON.parse(new TextDecoder().decode(raw))
    const position = draft ? body.position : body
    // 对照轮先核对旧版整列或新版交换意图。其他场景同样只允许提交一张卡，起止列和相对方向都要吻合。
    const intent = move || { card: pair ? second : first, anchor: pair ? first : third, from: 'todo', to: 'todo', after: false }
    const valid = baseline
      ? legacy && body.status === 'todo' && body.ids?.length === 8000 &&
        body.ids[0] === second && body.ids[1] === first && body.ids[2] === third
      : !legacy && (!draft || body.project_id === project) && position.id === intent.card &&
        position.anchor_id === intent.anchor && position.from_column === intent.from && position.to_column === intent.to &&
        !!position.after === intent.after && position.anchor_version
    if (!valid || released === undefined || report.writes !== 1 || request.method !== 'POST') {
      failure = 'intent'
      throw new Error('放置请求与目标不符')
    }
    let outgoing = request
    if (conflict) {
      position.anchor_version = '2000-01-01T00:00:00Z'
      // 过期时间可能比原版本少小数秒。按实际发出的 UTF-8 正文计量，避免把替换前的长度写进冲突报告。
      const payload = JSON.stringify(body)
      report.requestBytes = new TextEncoder().encode(payload).byteLength
      outgoing = new Request(request, { body: payload })
      await new Promise(resolve => setTimeout(resolve, 200))
    }
    const sent = performance.now()
    const result = await original(outgoing)
    // 计时覆盖响应体读取。只保留回执是否可核对，操作号、工作区标识和错误正文不进入报告。
    const receipt = await result.clone().json()
    responseAt = performance.now()
    report.status = result.status
    if (baseline && receipt.ok !== true) failure = 'receipt'
    if (!baseline && !conflict && (!Number.isSafeInteger(receipt.changed) || receipt.changed < 1 ||
        (draft && (receipt.project_id !== project || receipt.task_id !== position.id ||
          receipt.operation_id !== body.operation_id || receipt.scope !== body.scope)))) failure = 'receipt'
    report.submit = { ms: responseAt - sent }
    report.receipt = { ms: responseAt - released }
    if (result.status !== (conflict ? 409 : 200)) failure = 'response'
    return result
  }

  /** 接收 moved（是否期望已交换），返回目标卡片与邻居在页面上的真实顺序是否正确。
   * 标识、几何顺序和可见性都要匹配，排除仅有占位或已经滚出视口的情况。读取异常由外层采样统一登记。 */
  function matches(moved) {
    // 远距离拖动只要求落点和其邻居同时可见。起点跨越数百个虚拟段，释放后不能要求起点仍在视口。
    const offset = move?.after ? move.targetIndex - 1 : 0
    const items = move ? [row(offset, move.to), row(offset + 1, move.to)] : [row(0), row(1), row(2)]
    const expected = move ? (move.after ? [move.anchor, move.card] : [move.card, move.anchor])
      : moved ? [second, first, third] : [first, second, third]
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
      if (moved && !report.layout) report.layout = { ms: now - released }
      correct = moved
      if (responseAt === undefined) continue
      const final = conflict ? matches(false) : moved
      if (conflict && final && restored && !report.rollback) report.rollback = { ms: now - responseAt }
      restored = final
      const idle = final && readBack && (baseline || board.getAttribute('aria-busy') === 'false')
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
    if (baselineOrder) {
      report.persisted = baselineOrder.persisted(plan.tasks)
      if (!report.persisted || !report.paint || (conflict && !report.rollback)) report.failure = 'position'
      return
    }
    // 旧任务升级后保持列标识为空，跨版本对照按状态归列。此处只处理两版共享的同列交换路径。
    const todo = plan.tasks.filter(task => task.project_id === project && (task.column_id || task.status) === 'todo')
      .sort((a, b) => a.sort_order - b.sort_order || a.number - b.number)
    const expected = [second, first, third]
    report.persisted = plan.tasks.length === 10000 && todo.length === 8000 && expected.every((id, index) => todo[index]?.id === id)
    // 逐项核对整列其余编号，避免整列提交造成的隐藏错位被前缀检查遗漏。
    report.persisted &&= todo.every((task, index) => index < 2 || task.number === index + 1 + Math.floor(index / 4))
    if (!report.persisted || !report.paint) report.failure = 'position'
  }

  /** 无参数，返回当前目标行或列头。按释放时的节点核对，防止滚动造成旧引用与真实命中不一致。 */
  function destination() {
    if (route?.scenario === 'filtered') return board.querySelector('[data-board-lane="' + move.to + '"] [data-board-edge="head"]')
    return move ? row(move.targetIndex, move.to) : row(pair ? 0 : 1)
  }

  /** 接收 event（浏览器原生放置事件），无返回值。使用事件时间戳纳入主线程排队开销，仅记录一次真实释放。 */
  board.addEventListener('drop', event => {
    if (!event.isTrusted || !destination()?.contains(event.target)) return
    released = event.timeStamp
    observeFrames().catch(() => { report.failure = 'measurement' }).finally(() => {
      window.fetch = original
      observer.disconnect()
      window.__boardResult = report
    })
  }, { capture: true, once: true })

  /** 接收 node（已挂载卡片或列头）和 ratio（纵向比例），返回视口像素坐标。落点被遮挡时拒绝输入。 */
  function point(node, ratio) {
    const rect = (node.querySelector('[draggable="true"]') || node).getBoundingClientRect()
    const x = Math.round(rect.left + 7)
    const y = Math.round(rect.top + rect.height * ratio)
    if (!node.contains(document.elementFromPoint(x, y))) throw new Error('拖动坐标被遮挡')
    return { x, y }
  }
  if (move) {
    const start = point(origin, 0.45)
    if (route.scenario === 'filtered') return { start, end: point(destination(), 0.5) }
    let grabbed = false
    // 拖动开始必须由浏览器确认，先滚动再按下会测到另一张卡。最后一段始终固定，滚动后等待临近段挂载。
    board.addEventListener('dragstart', event => { grabbed = event.isTrusted && origin.contains(event.target) },
      { capture: true, once: true })
    /** 无参数，异步返回滚动稳定后的坐标。源卡卸载、目标变化、滚动过短或未拖起时拒绝释放。 */
    window.__boardScroll = async () => {
      // 浏览器接受鼠标输入和派发拖起事件可能跨帧。只等有限帧，避免始终没有拖起时误滚动。
      for (let i = 0; i < 6 && !grabbed; i++) await frame()
      if (!grabbed) throw new Error('没有拖起原卡片')
      const target = destination()
      const before = target.getBoundingClientRect().top
      target.scrollIntoView({ block: 'center', inline: 'nearest' })
      for (let i = 0; i < 6; i++) await frame()
      report.scrollPixels = Math.abs(target.getBoundingClientRect().top - before)
      report.viewportHeight = innerHeight
      if (report.scrollPixels < 100 * report.viewportHeight || !origin.isConnected || identity(target) !== move.anchor) {
        throw new Error('远端落点或虚拟窗口不符')
      }
      return point(target, move.after ? 0.78 : 0.25)
    }
    return { start, scroll: true }
  }
  if (!matches(false)) throw new Error('看板首段未稳定')
  return pair ? { start: point(row(1), 0.45), end: point(row(0), 0.25) } : { start: point(row(0), 0.45), end: point(row(1), 0.78) }
}
