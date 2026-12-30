/** 看板预算独立核对正常保存和版本失效。时间单位为毫秒，计数和时长分别输出，预热样本不混入分位数。 */
import { distribution, ranks } from './project-distribution.mjs'

/** 接收 value（待核对的时长），返回是否有限且非负。空值不替换为零，避免缺失指标误判达标。 */
function valid(value) {
  return Number.isFinite(value) && value >= 0
}

/** 接收 row（单轮原始证据）及 conflict（是否为冲突轮），返回固定失败类别或空字符串。
 * HTTP 状态与最终持久化顺序均须吻合。冲突必须在实际返回前画出待确认位置，否则无法证明曾经复位。 */
export function boardSampleIssue(row, conflict) {
  if (row.failure) return row.failure
  if (row.browserErrors !== 0) return 'browser'
  if (!Number.isSafeInteger(row.requestBytes) || row.requestBytes < 1) return 'payload'
  if (row.status !== (conflict ? 409 : 200) || row.writes !== 1 || row.persisted !== true) return 'receipt'
  if (!valid(row.period) || !row.period || !Number.isInteger(row.missedFrames) || row.missedFrames < 0 ||
      !valid(row.worstGap) || !Array.isArray(row.longTasks) ||
      row.longTasks.some(item => !Number.isFinite(item.start) || !valid(item.duration))) return 'frames'
  const values = [row.layout, row.paint, row.submit, row.receipt, row.settled]
  if (values.some(item => !valid(item?.ms)) || row.layout.ms > row.paint.ms || row.submit.ms > row.receipt.ms ||
      row.paint.ms > row.settled.ms || row.receipt.ms > row.settled.ms) return 'timing'
  if (conflict && (!valid(row.rollback?.ms) || row.paint.ms > row.receipt.ms ||
      row.rollback.ms > row.settled.ms - row.receipt.ms + 0.001)) return 'rollback'
  return ''
}

/** 接收 rounds（含预热的原始样本）、requested（每场景正式轮数）和 names（需要验收的场景名数组），返回各场景统计及合并判断。
 * 超时、漏采、提交与持久化不一致均使该组失败。保留失败前得到的耗时，避免慢样本被后续错误掩盖。
 * 单次超过本地反馈上限也单列并拒绝通过，分位数仅概括分布。 */
export function summarizeBoard(rounds, requested, names = ['commit', 'conflict']) {
  const scenarios = {}
  for (const scenario of names) {
    const conflict = scenario === 'conflict'
    const rows = rounds.filter(row => row.scenario === scenario && row.phase === 'sample')
    const failures = {}
    const metrics = {}
    let excess = 0
    let missedFrames = 0
    let longTasks = 0
    for (const [index, row] of rows.entries()) {
      let reason = boardSampleIssue(row, conflict)
      // 预热三轮后正式首轮反向，必须交替取样。按实测视口高度核对距离，缩放或尺寸变化不能降低覆盖要求。
      if (!reason && (scenario === 'distance' || scenario === 'filtered')) {
        if (row.reverse !== (index % 2 === 0)) reason = 'direction'
        else if (scenario === 'distance' && (!Number.isSafeInteger(row.viewportHeight) || row.viewportHeight <= 0 ||
          !valid(row.scrollPixels) || row.scrollPixels < 100 * row.viewportHeight)) reason = 'distance'
        else if (scenario === 'filtered' && !(Number.isSafeInteger(row.hidden) && row.hidden > 0)) reason = 'filter'
      }
      if (reason) failures[reason] = (failures[reason] ?? 0) + 1
      if (row.paint?.ms > 100) excess++
      if (Number.isSafeInteger(row.missedFrames)) missedFrames += row.missedFrames
      if (Array.isArray(row.longTasks)) longTasks += row.longTasks.length
    }
    const keys = ['layout', 'paint', 'submit', 'receipt', 'settled']
    if (conflict) keys.push('rollback')
    for (const key of keys) {
      metrics[key] = distribution(rows.map(row => row[key] ?? { failure: row.failure || 'missing' }), key === 'paint' ? 100 : undefined)
    }
    metrics.frameGap = distribution(rows.map(row => ({ ms: row.worstGap })))
    // 请求大小以原始字节计，不混入毫秒统计。缺失数据计失败，不能用零字节拉低分位数。
    const bytes = rows.map(row => row.requestBytes).filter(value => Number.isSafeInteger(value) && value > 0)
    metrics.requestBytes = { valid: bytes.length, missing: rows.length - bytes.length, ...ranks(bytes) }
    metrics.longTask = distribution(rows.flatMap(row => (row.longTasks ?? []).map(item => ({ ms: item.duration }))))
    const missing = Math.max(0, requested - rows.length)
    const passed = rows.length === requested && metrics.paint.verdict === 'passed' && !excess && !Object.keys(failures).length
    scenarios[scenario] = { attempts: rows.length, missing, failures, excess, missedFrames, longTasks, metrics, passed }
  }
  return { scenarios, passed: names.length > 0 && names.every(name => scenarios[name].passed) }
}
