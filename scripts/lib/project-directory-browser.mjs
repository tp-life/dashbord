/** 仅在临时验收浏览器中执行。所有时间均来自同一文档的单调时钟，不采用调试协议的轮询到达时间。 */

/** 接收 fixture（合成项目的可见标识、归档标识、唯一查询目标及可选的布尔开关 startupOnly），无返回值。
 * 新文档创建时安装，异步结果写入本页内存。只回传时长、数值和固定错误码，不采集 DOM、请求内容或查询字符串。
 * 函数以源码形式注入干净标签页，内部不可引用模块外部变量。 */
export function measureDirectory(fixture) {
  if (window !== window.top) return
  const live = new Set(fixture.live)
  const archived = new Set(fixture.archived)
  // 仅保留浏览器内核版本，便于比较分布；不保存完整用户代理、站点信息或机器标识。
  const report = { browser: navigator.userAgent.match(/(?:HeadlessChrome|Chrome)\/([\d.]+)/)?.[1] }
  let stage = 'ready'
  const deadline = 12000
  // 原版没有行标识，名称在建库阶段已核对为一对一。映射只建立一次，不在绘制回调中扫描整份目录。
  const baseline = fixture.baseline
  const byName = new Map()
  if (baseline) for (const [id, name] of Object.entries(fixture.names)) byName.set(name, id)
  const rowSelector = baseline ? '.ui-vivid .ui-card > button' : 'button[data-project-row]'
  const resultSelector = '[data-project-results] ' + rowSelector

  /** 接收 row（按钮或空值），返回样本标识。缺少名称或行标记时返回空值，交由稳定性判断重试。 */
  function identity(row) {
    return baseline ? byName.get(row?.querySelector('.truncate')?.textContent) : row?.dataset.projectRow
  }

  /** 接收 row（项目按钮或空值）和 ids（允许的标识集合），返回是否可看见并可用键盘操作，无异常。
   * 排除隐藏文档、被遮住的列表、侧栏、禁用行与不可聚焦的骨架。实际焦点转移由采样终点执行。 */
  function actionable(row, ids) {
    if (!row || !ids.has(identity(row)) || row.disabled || row.tabIndex < 0 ||
        row.closest('[inert],[aria-hidden=true]') || !row.checkVisibility({ opacityProperty: true, visibilityProperty: true })) return false
    const rect = row.getBoundingClientRect()
    const x = (Math.max(0, rect.left) + Math.min(innerWidth, rect.right)) / 2
    const y = (Math.max(0, rect.top) + Math.min(innerHeight, rect.bottom)) / 2
    return rect.width > 0 && rect.height > 0 && row.contains(document.elementFromPoint(x, y))
  }

  /** 接收 probe（无参函数，返回目标节点或空值）、start（计时原点）和 focus（是否验证焦点）。
   * 连续两次绘制前命中同一目标才算稳定，返回毫秒记录。丢焦或虚拟窗口替换时重新等待，超时抛出固定错误。 */
  async function stable(probe, start, focus = true) {
    let previous
    while (performance.now() - start < deadline) {
      await new Promise(requestAnimationFrame)
      if (performance.now() - start >= deadline) break
      const node = probe()
      if (node && previous === node) {
        if (focus) node.focus({ preventScroll: true })
        if (!focus || document.activeElement === node) return { ms: performance.now() - start }
      }
      previous = node
    }
    throw new Error('timeout')
  }

  /** 接收 ids（本次预期的完整结果标识集合），返回可操作首行或明确的空结果节点，未收齐时返回空值，无异常。
   * 分组折叠和延迟挂载会改变 DOM 数量，因此使用目录实际匹配数，并校验所见首条确属本次结果。 */
  function result(ids) {
    // 原版一次渲染全部行，读取卡片容器子元素个数即可。无结果时唯一子元素必须是可见的空提示。
    if (baseline) {
      const card = document.querySelector('.ui-vivid .ui-card')
      const row = card?.firstElementChild
      if (!row || card.childElementCount !== Math.max(ids.size, 1)) return null
      if (ids.size) return row.matches('button') && actionable(row, ids) ? row : null
      return row.textContent === '没有符合条件的项目' && row.checkVisibility() ? row : null
    }
    const total = document.querySelector('[data-project-count]')?.dataset.projectCount
    if (total !== String(ids.size)) return null
    const row = document.querySelector(resultSelector)
    if (ids.size) return actionable(row, ids) ? row : null
    const empty = document.querySelector('[data-project-results] [role=status]')
    return !row && empty?.textContent.includes('没有符合条件的项目') && empty.checkVisibility() ? empty : null
  }

  /** 接收 value（筛选词）和 ids（预期标识集合），返回从输入事件到正确结果可操作的毫秒记录。
   * 通过原生 setter 触发真实页面受控输入的事件处理，避免直接改 React 状态。输入框不可用或内容未被接受时失败。 */
  async function search(value, ids) {
    const input = document.querySelector(baseline ? 'input[placeholder="搜索名称、简介、标签、路径"]' : '[data-project-search] input')
    if (!input || input.disabled || input.value === value) throw new Error('input')
    input.focus()
    if (document.activeElement !== input) throw new Error('input')
    const setValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set
    const start = performance.now()
    setValue.call(input, value)
    input.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText', data: value }))
    // 接收零个参数，仅在控件已接纳新词时返回本次结果节点，否则继续等待，无异常。
    return stable(() => input.value === value && result(ids), start, ids.size > 0)
  }

  /** 接收 archivedOnly（布尔值），返回从切换归档范围到正确项目可选的耗时。按钮或选项不存在时拒绝本轮。 */
  async function switchRange(archivedOnly) {
    const ids = archivedOnly ? archived : live
    if (baseline) {
      const label = archivedOnly ? '已归档' : '全部'
      const buttons = document.querySelectorAll('.ui-vivid button')
      // 原版分段控件附带计数，只匹配完整的标签和数量，排除同名导航项。
      const button = Array.from(buttons).find(node => node.textContent.replace(/\s/g, '') === label + ids.size)
      if (!button || button.disabled) throw new Error('filter')
      const start = performance.now()
      button.click()
      // 无参探针仅在列表数量与项目身份均切换后返回首行，等待超时由稳定性检查报告。
      return stable(() => result(ids), start)
    }
    const select = document.querySelector('select[aria-label="归档范围"]')
    const value = archivedOnly ? 'archived' : 'live'
    if (!select || select.disabled || select.value !== (archivedOnly ? 'live' : 'archived')) throw new Error('filter')
    const start = performance.now()
    select.value = value
    select.dispatchEvent(new Event('change', { bubbles: true }))
    // 无参探针同时匹配筛选值、归档总量和真实行标识，尚未切换时不结束采样，无异常。
    return stable(() => select.value === value && result(ids), start)
  }

  /** 无参数，返回异步完成信号。冷、热两类导航采用同一组行为，首次、重复和无结果输入分别计时。
   * 前置条件不成立时中止当轮，不能让后续步骤误用先前结果。阶段异常交给外层统一记账。 */
  async function run() {
    // 无参探针只接受本页首次可操作的项目按钮，含首批入口。未加载时返回空值，无异常。
    report.ready = await stable(() => {
      const row = document.querySelector(rowSelector)
      return actionable(row, live) ? row : null
    }, 0)
    const first = identity(document.activeElement)
    stage = 'directory'
    // 无参探针仅在未归档项目已全部可检索时返回首行，无异常。
    report.directory = await stable(() => result(live), 0)
    // 进程冷启动只测到目录可用。返回导航时间原点以对齐启动时钟，禁止用调试协议轮询完成时刻代替绘制。
    // 此处结束也避免搜索和详情访问改变下一轮要重启的目录状态。
    if (fixture.startupOnly) {
      report.navigationOrigin = performance.timeOrigin
      return
    }
    stage = 'first'
    const target = new Set([fixture.target])
    report.first = await search(fixture.term, target)
    stage = 'empty'
    report.empty = await search('q69-does-not-exist', new Set())
    stage = 'repeat'
    report.repeat = await search(fixture.term, target)
    stage = 'reset'
    await search('', live)
    stage = 'filter'
    report.filter = await switchRange(true)

    // 测量后再回到首屏命中的同一项目。原入口可能已随分页消失，搜索定位后将实际按键交给外层浏览器驱动。
    stage = 'keyboard'
    await switchRange(false)
    await search(fixture.names[first], new Set([first]))
    window.__directoryTarget = first
    window.__directoryName = fixture.names[first]
  }

  /** 接收 error（阶段异常），记录固定分类，无返回值，不向外暴露异常正文。 */
  function failed(error) {
    report[stage] = { failure: error?.message === 'timeout' ? 'timeout' : 'interaction' }
  }

  /** 无参数，将目录请求分解为发起时刻、响应等待、接收、服务端读取与字节数，保存本轮快照，无返回值。
   * 服务端读取属于等待时间的一部分。请求和绘制可以重叠，禁止直接相减猜测渲染耗时。 */
  function finish() {
    report.pages = []
    for (const entry of performance.getEntriesByType('resource')) {
      if (new URL(entry.name, location.href).pathname !== (baseline ? '/api/projects-hub' : '/api/projects-hub/list-page')) continue
      const read = entry.serverTiming.find(item => item.name === 'project_read')
      report.pages.push({
        start: entry.startTime, wait: entry.responseStart - entry.startTime,
        receive: entry.responseEnd - entry.responseStart, bytes: entry.decodedBodySize,
        read: read?.duration ?? null, status: entry.responseStatus,
      })
    }
    window.__directorySample = report
  }
  run().catch(failed).finally(finish)
}
