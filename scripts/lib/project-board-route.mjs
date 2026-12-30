/** 万卡看板的远距离与筛选移动以公开计划为基线，只使用临时样本。原始任务和位置快照不进入采样报告。 */

/**
 * 接收 tasks（完整计划任务数组）、project（样本 ID）、scenario（commit、conflict、distance 或 filtered）与 reverse（是否反向）。
 * 返回起止列、可见下标、移动身份、锚点及全量顺序校验函数。样本规模、列状态或身份不符时拒绝发起拖动。
 * 此函数也在隔离页面执行，不依赖模块全局变量。
 */
export function boardRoute(tasks, project, scenario, reverse) {
  const filtered = scenario === 'filtered'
  const nearby = scenario === 'commit' || scenario === 'conflict'
  if (!filtered && !nearby && scenario !== 'distance') throw new Error('未知看板路径')
  const lanes = ['todo', 'doing', 'done']
  /** 接收 rows（计划中的全部卡片），返回各列按持久化次序排列的副本。缺卡、重复或跨项目混入即报错。 */
  function ordered(rows) {
    const ids = new Set()
    const result = { todo: [], doing: [], done: [] }
    for (const row of rows) {
      if (!row.id || ids.has(row.id) || row.project_id !== project || !lanes.includes(row.column_id) ||
          row.status !== row.column_id || !Number.isSafeInteger(row.sort_order) || !Number.isSafeInteger(row.number)) {
        throw new Error('看板样本身份或列不符')
      }
      ids.add(row.id)
      result[row.column_id].push(row)
    }
    if (ids.size !== 10000) throw new Error('看板样本数量不符')
    for (const lane of lanes) result[lane].sort((a, b) => a.sort_order - b.sort_order || a.number - b.number)
    return result
  }

  const columns = ordered(tasks)
  // 普通轮交换首两张，冲突轮必须完全不变。都要保留其余两列和远端卡片的顺序、编号及归属。
  const numbers = new Map(tasks.map(row => [row.id, row.number]))
  if (new Set(numbers.values()).size !== numbers.size) throw new Error('看板样本编号重复')
  const from = filtered && reverse ? 'doing' : 'todo'
  const to = filtered && !reverse ? 'doing' : 'todo'
  /** 接收 lane（列 ID），返回筛选后的预期画面。过滤只用于选取目标，核对时仍使用完整计划。 */
  function visible(lane) {
    return filtered ? columns[lane].filter(row => row.priority === 3) : columns[lane]
  }
  const source = visible(from)
  const destination = visible(to)
  const hidden = columns[to].length - destination.length
  if (source.length < 3 || destination.length < 3 || (filtered ? hidden < 1 : source.length !== 8000)) {
    throw new Error('看板路径缺少完整的首尾或隐藏任务')
  }
  // 长距离往返取真实首尾两端。跨列时落在列头，所见第一张卡片之前可能存在不满足筛选条件的隐藏任务。
  const after = scenario === 'distance' && !reverse
  const startIndex = scenario === 'distance' && reverse ? source.length - 1 : 0
  const targetIndex = nearby ? 2 : after ? destination.length - 1 : 0
  const card = source[startIndex]
  const anchor = destination[targetIndex]
  const expected = Object.fromEntries(lanes.map(lane => [lane, columns[lane].map(row => row.id)]))
  if (scenario !== 'conflict') {
    expected[from].splice(expected[from].indexOf(card.id), 1)
    const slot = expected[to].indexOf(anchor.id)
    if (slot < 0) throw new Error('待移动任务与目标重复')
    expected[to].splice(slot + Number(after), 0, card.id)
  }

  /** 接收 next（重读的全量任务数组），返回三列状态及每个位置是否与单卡移动一致。非法快照由 ordered 拒绝。 */
  function persisted(next) {
    const actual = ordered(next)
    return lanes.every(lane => actual[lane].length === expected[lane].length &&
      actual[lane].every((row, index) => row.id === expected[lane][index] && numbers.get(row.id) === row.number))
  }
  return { from, to, startIndex, targetIndex, after, hidden, card: card.id, anchor: anchor.id, persisted }
}
