/** 内置算法演示的纯计算。所有步骤由页面上的输入重算，不读取代码、成绩或题面，重置和切换专题均不产生学习事实。 */
export type Pattern = 'dp' | 'binary' | 'window' | 'sort' | 'bfs' | 'list' | 'tree'
type Guide = {
  title: string; signal: string; boundary: string; example: string; base: string; param?: string; initial?: number
  simple: string; fast: string; template: string; tags: string[]
}

/** 每个专题选一个可验证的问题。复杂度适用于这里展示的算法，不包含为回放保留的画面快照。 */
export const guides: Record<Pattern, Guide> = {
  dp: {
    title: '动态规划', tags: ['动态规划', 'dynamic programming'], signal: '从一排位置选出收益最大的组合，不能选相邻位置。一个前缀只需要保留最佳收益。',
    boundary: '允许一个都不选，空前缀收益为 0。如果必须选择，所有收益为负时不能直接返回 0。',
    example: '按最大值贪心会在 [4, 5, 4] 中选 5，错过两端合计 8。', base: '4 5 4 -2 6',
    simple: '枚举选与不选，递归反复求相同前缀。时间上界 O(2ⁿ)，栈 O(n)。',
    fast: '第 i 项不选就沿用前一项，选就接到前两个位置之前。时间 O(n)，表 O(n)，只求总额可压缩到 O(1)。',
    template: 'best[0] = 0\nbest[i] = max(best[i−1], best[max(0, i−2)] + a[i−1])',
  },
  binary: {
    title: '二分查找', tags: ['二分查找', 'binary search'], signal: '从非递减数组找第一个不小于目标的下标。判断条件从假变真后不再改变。',
    boundary: '保留半开区间 [左, 右)，相等仍向左找。全小于目标时返回数组长度。', example: '在 [1, 2, 2, 2, 4] 遇到 2 立即返回中点，会跳过第一个 2。',
    base: '1 2 2 2 4 8', param: '目标值', initial: 2,
    simple: '从左向右逐个核对，最坏时间 O(n)，空间 O(1)。',
    fast: '每次排除至少一半的候选位置，时间 O(log n)，空间 O(1)。',
    template: '左 = 0，右 = n\n当左 < 右，取中 = 左 + ⌊(右−左)/2⌋\n若 a[中] < 目标，左 = 中+1，否则右 = 中',
  },
  window: {
    title: '滑动窗口', tags: ['滑动窗口', 'sliding window'], signal: '找恰好连续 k 项的最大总和。相邻窗口只有两个位置不同。',
    boundary: '窗口宽度必须在 1 到数组长度之间。允许负数，第一段决定初始值。', example: '[-5, -3, -2] 取两项的答案是 -5。用零初始化会错误允许空窗口。',
    base: '-5 -3 -2 -6 -1', param: '窗口宽度', initial: 2,
    simple: '逐窗从头求和，时间 O(nk)，空间 O(1)。', fast: '只减掉移出值并加上移入值。时间 O(n)，空间 O(1)。',
    template: '和 = 前 k 项之和，最佳 = 和\n从 i = k 开始，和 += a[i] − a[i−k]\n最佳 = max(最佳, 和)',
  },
  sort: {
    title: '插入排序', tags: ['排序', 'sort', 'sorting'], signal: '在线接收新元素，保持已处理前缀有序，要求相同键的相对顺序稳定。',
    boundary: '把新元素放到已有相等项之后。二分缩短查找时间，不能省去连续数组上的移动。',
    example: '给 [2甲, 2乙] 插入 2丙，插在第一项之前将破坏稳定性。', base: '5 2 2 4 1',
    simple: '从右向左比较，直到不大于新元素。已有序时 O(n)，最坏 O(n²)，额外空间 O(1)。',
    fast: '二分定位首个严格大于新元素的位置。比较 O(n log n)，总时间仍为 O(n²)，额外空间 O(1)。',
    template: '从 i = 1 开始，保存 a[i]\n在有序前缀中找第一个严格更大的位置 j\n把 [j, i) 右移一格，再填入保存值',
  },
  list: {
    title: '链表双指针', tags: ['链表', 'linked list'], signal: '只沿下一节点访问无环链表，寻找中点。偶数个节点取后一个中点。',
    boundary: '必须先确认快指针和它的下一节点存在。节点值可以重复，用节点编号区分位置。含环链表不适用。',
    example: '7 → 2 → 8 → 3 的后中点是 8。若快指针从第二项起步，会得到前中点 2。', base: '7 2 8 3 9 4',
    simple: '先数出长度，再从头走 ⌊长度/2⌋ 步。时间 O(n)，额外空间 O(1)。',
    fast: '一次遍历。快指针走两步，慢指针走一步。时间 O(n)，额外空间 O(1)。',
    template: '慢 = 快 = 头\n当 快 和 快.next 都非空\n  慢 = 慢.next，快 = 快.next.next\n返回 慢',
  },
  tree: {
    title: '二叉树路径', tags: ['二叉树', '树', 'tree', 'binary tree'], signal: '在完全二叉树上求从根到叶子的最大路径和。每个节点只需继承一个孩子的结果。',
    boundary: '按层序从左到右连续输入，不含空位。必须在叶子结束，只有一个孩子时不能选不存在的分支。',
    example: '根 5 只有左孩子 −8，答案是 −3。若把缺失的孩子按 0 参与比较，就会错误地停在根。', base: '5 -3 4 8 6 -2 3',
    simple: '从每个叶子回溯到根，反复经过公共祖先。完全二叉树时间 O(n log n)，额外空间 O(1)。',
    fast: '从下到上保存子树最优值，每个节点计算一次。时间 O(n)，表 O(n)。',
    template: '逆层序访问节点 i\n叶子 best[i] = 值[i]\n否则 best[i] = 值[i] + max(现有孩子的 best)',
  },
  bfs: {
    title: '图的广度优先搜索', tags: ['广度优先搜索', '广度优先遍历', 'breadth-first search', 'bfs', '图', 'graph'], signal: '每条边代价相同，要找从顶点 0 到目标的最短距离。按层扩展能让短路径先到达。',
    boundary: '输入有向边，起点为 0，顶点从 0 到 5。入队时标记，避免环路。不可达记为 -1。', example: '若有一条费用 9 的直达边和两条费用 1 的间接边，最少边数就不代表最低费用。',
    base: '0>1 0>2 1>3 2>3 3>4 4>1 2>5', param: '终点', initial: 4,
    simple: '逐层扫描全部有向边，最多扫描 V 轮。时间 O(VE + V)，额外空间 O(V)。',
    fast: '按队列和邻接表访问，每条边最多扫描一次。时间 O(V + E)，额外空间 O(V)，不含邻接表。',
    template: '距离[0] = 0，起点入队\n取出队首 u，遍历每个未访问的邻点 v\n距离[v] = 距离[u]+1，标记并入队',
  },
}

/** suggestPattern 接收本机题库标签。只匹配已知标签，缺失时留给本人选择，不用错因或题名猜测知识点。 */
export function suggestPattern(tags: string[] = []) {
  return (Object.keys(guides) as Pattern[]).find(key => tags.some(tag => guides[key].tags.includes(tag.trim().toLowerCase())))
}

/** Frame 在每步固定数值、当次访问、已处理范围和解释。图使用顶点下标，其他模式使用数组下标。 */
export type Frame = { values: number[]; active: number[]; marked: number[]; note: string; detail?: string; state?: (number | null)[] }
export type Trace = { frames: Frame[]; edges?: number[][]; result: string }

/** range 接收首个位置和排他终点，返回高亮下标。相遇时产生空集合，以表示搜索区间为空。 */
function range(from: number, end: number) {
  return Array.from({ length: Math.max(end - from, 0) }, (_, i) => i + from)
}

/** graphTrace 接收有向边文本、终点和算法选择，返回逐层或队列轨迹。非法顶点、缺边和过多边抛出可展示错误。 */
function graphTrace(text: string, target: number, fast: boolean): Trace {
  const pairs = text.trim().split(/[\s,，]+/)
  if (target < 0 || target > 5 || pairs.length > 16 || pairs.some(item => !/^[0-5]>[0-5]$/.test(item)))
    throw Error('请用 0>1 这样的格式输入 1 至 16 条有向边，顶点为 0 至 5。')
  const edges = pairs.map(pair => pair.split('>').map(Number))
  const links = Array.from({ length: 6 }, () => [] as number[])
  for (const [u, v] of edges) links[u].push(v)
  const dist = [0, -1, -1, -1, -1, -1]
  const frames: Frame[] = []
  /** record 接收本步解释、当前顶点和待访问顶点，无返回值。复制距离快照，避免后续入队修改旧画面。 */
  function record(note: string, active: number[], queue: number[]) {
    frames.push({ values: dist.slice(), note, active, marked: range(0, 6).filter(i => dist[i] >= 0),
      detail: (fast ? '队列' : '下一层') + ' · ' + (queue.join(' → ') || '空') })
  }
  const queue = [0]
  record('起点距离为 0，其他顶点尚未到达。', [0], queue)
  if (fast) {
    // 用游标前进，避免反复搬移数组。先标记再入队，同一层的多条边只会发现一次同一顶点。
    for (let head = 0; head < queue.length; head++) {
      const u = queue[head]
      record('取出顶点 ' + u + '，检查它的出边。', [u], queue.slice(head + 1))
      for (const v of links[u]) {
        const known = dist[v] >= 0
        if (!known) { dist[v] = dist[u] + 1; queue.push(v) }
        record(u + ' → ' + v + (known ? ' 已访问，跳过。' : ' 首次到达，距离为 ' + dist[v] + '。'), [u, v], queue.slice(head + 1))
      }
    }
  } else {
    for (let level = 0; level < 6; level++) {
      const next: number[] = []
      // 只扩展当前距离的点，禁止同一轮把刚发现的下一层继续扩展，避免结果受边的输入顺序影响。
      for (const [u, v] of edges) {
        if (dist[u] !== level || dist[v] >= 0) continue
        dist[v] = level + 1
        next.push(v)
      }
      record('扫描第 ' + level + ' 层的所有出边。', next, next)
      if (!next.length) break
    }
  }
  return { frames, edges, result: dist[target] < 0 ? '目标不可达（-1）' : '最少边数 ' + dist[target] }
}

/** structureTrace 接收有效的列表或完全二叉树、节点值与算法，返回演算过程。上层限制规模，不生成空树或有环链表。 */
function structureTrace(key: 'tree' | 'list', a: number[], fast: boolean): Trace {
  const frames: Frame[] = []
  const n = a.length
  if (key === 'list') {
    let slow = 0
    // 用编号模拟指针，空指针不参与高亮。快指针从头开始，偶数长度时可落在尾节点之后。
    if (fast) {
      for (let quick = 0; ; quick += 2) {
        const stop = quick + 1 >= n
        frames.push({ values: a, active: [slow], marked: quick < n ? [quick] : [],
          note: stop ? '快指针为空或已到尾节点，返回慢指针。' : '快指针可以前进两步，慢指针随之前进一步。',
          detail: '慢指针 #' + slow + ' · 快指针 ' + (quick < n ? '#' + quick : '空') })
        if (stop) break
        slow++
      }
    } else {
      for (let i = 0; i < n; i++) frames.push({ values: a, active: [i], marked: range(0, i), note: '第一遍，已数到 ' + (i + 1) + ' 个节点。' })
      const middle = Math.floor(n / 2)
      for (let i = 0; i <= middle; i++) frames.push({ values: a, active: [i], marked: [], note: '第二遍，从头走到下标 ' + middle + '，还差 ' + (middle - i) + ' 步。' })
      slow = middle
    }
    return { frames, result: '中点 #' + slow + ' · 值 ' + a[slow] }
  }
  let best = -Infinity
  if (fast) {
    const sums: (number | null)[] = Array(n).fill(null)
    for (let i = n - 1; i >= 0; i--) {
      // 缺失孩子不参与比较，负权场景尤其不能添加值为零的虚拟路径。
      const children = [i * 2 + 1, i * 2 + 2].filter(x => x < n)
      const tail = children.length ? Math.max(...children.map(x => sums[x]!)) : 0
      best = a[i] + tail
      sums[i] = best
      frames.push({ values: a, active: [i], marked: children, state: sums.slice(),
        note: children.length ? '节点 #' + i + ' 选择孩子中的最大路径和 ' + tail + '，加上自身得到 ' + best + '。' : '叶子 #' + i + ' 的路径和就是自身的值。' })
    }
  } else {
    for (let leaf = Math.floor(n / 2); leaf < n; leaf++) {
      let sum = 0
      const route: number[] = []
      for (let i = leaf; i >= 0; i = Math.floor((i - 1) / 2)) {
        sum += a[i]
        if (i === 0) best = Math.max(best, sum)
        frames.push({ values: a, active: [i], marked: route.slice(), note: '从叶子 #' + leaf + ' 回溯到节点 #' + i + '，累计 ' + sum + '。',
          detail: best === -Infinity ? '尚未走到根。' : '完整路径的最大和 ' + best })
        route.push(i)
      }
    }
  }
  return { frames, result: '根到叶最大和 ' + best }
}

/** trace 接收专题、数组或边、整数参数和解法选择，返回可重放快照与结论。输入非法时抛出中文提示，不执行任何用户代码。 */
export function trace(key: Pattern, text: string, input: string, fast: boolean): Trace {
  const k = Number(input)
  if (guides[key].param && (!/^-?\d{1,3}$/.test(input.trim()) || !Number.isInteger(k))) throw Error('请输入 -999 至 999 的整数参数。')
  if (key === 'bfs') return graphTrace(text, k, fast)
  const parts = text.trim().split(/[\s,，]+/)
  // 限制到九项，保证枚举分支和快照数有界，用户切换输入时可即时重算。
  if (parts.length > 9 || parts.some(v => !/^-?\d{1,3}$/.test(v))) throw Error('请输入 1 至 9 个整数，取值 -999 至 999，用逗号或空格分隔。')
  const a = parts.map(Number), n = a.length
  if (key === 'tree' && n > 7) throw Error('完全二叉树演示最多输入 7 个节点。')
  if (key === 'list' || key === 'tree') return structureTrace(key, a, fast)
  const frames: Frame[] = []
  /** add 接收解释、当前下标、已处理范围和可选状态，保存数组副本。无返回值和副作用外溢。 */
  function add(note: string, active: number[], marked: number[] = [], detail?: string) {
    frames.push({ values: a.slice(), note, active, marked, detail })
  }
  add('从下标 0 开始，先观察输入。', [])
  if (key === 'dp') {
    if (!fast) {
      /** best 接收前缀长度 i，返回不取相邻项的最大值。每次缩短前缀，负下标视为空，不访问越界项。 */
      function best(i: number): number {
        if (i <= 0) return 0
        const skip = best(i - 1), take = best(i - 2) + a[i - 1]
        add('前 ' + i + ' 项，跳过得 ' + skip + '，选取得 ' + take + '。', [i - 1], range(0, i - 1), '本次返回 ' + Math.max(skip, take))
        return Math.max(skip, take)
      }
      return { frames, result: '最大收益 ' + best(n) }
    }
    const dp = [0]
    for (let i = 1; i <= n; i++) {
      const take = dp[Math.max(0, i - 2)] + a[i - 1]
      dp.push(Math.max(dp[i - 1], take))
      add('第 ' + i + ' 项，比较跳过 ' + dp[i - 1] + ' 与选取 ' + take + '。', [i - 1], range(0, i - 1))
      frames[frames.length - 1].state = dp.slice()
    }
    return { frames, result: '最大收益 ' + dp[n] }
  }
  if (key === 'binary') {
    if (a.some((v, i) => i > 0 && v < a[i - 1])) throw Error('二分需要非递减数组，请先调整逆序项。')
    let l = 0, r = n
    while (l < r) {
      const mid = fast ? Math.floor((l + r) / 2) : l
      const next = a[mid] < k
      add('检查下标 ' + mid + '，' + a[mid] + (next ? ' 小于目标，左端移至 ' + (mid + 1) : fast ? ' 达到目标，右端收至 ' + mid : ' 是首个满足值。'), [mid], range(l, r), '候选区间 [' + l + ', ' + r + ')')
      if (next) l = mid + 1
      else r = mid
    }
    return { frames, result: '首个满足位置 ' + l + (l === n ? '（未找到，返回长度）' : '') }
  }
  if (key === 'window') {
    if (k < 1 || k > n) throw Error('窗口宽度须在 1 到数组长度之间。')
    let sum = 0, max = -Infinity
    for (let i = 0; i <= n - k; i++) {
      const slide = fast && i > 0
      sum = slide ? sum - a[i - 1] + a[i + k - 1] : a.slice(i, i + k).reduce((x, v) => x + v, 0)
      max = Math.max(max, sum)
      add(slide ? '移出 ' + a[i - 1] + '，移入 ' + a[i + k - 1] : '逐个累加窗口内的值。', slide ? [i + k - 1] : [], range(i, i + k), '当前和 ' + sum + ' · 最佳 ' + max)
    }
    return { frames, result: '最大连续和 ' + max }
  }
  let moves = 0, comparisons = 0
  for (let i = 1; i < n; i++) {
    const v = a[i]
    let left = 0, right = i
    while (left < right) {
      const at = fast ? Math.floor((left + right) / 2) : right - 1
      comparisons++
      add('将 ' + v + ' 与下标 ' + at + ' 的值比较，' + (a[at] > v ? '需要右移。' : '保留相等项顺序。'), [i, at], range(0, i))
      if (a[at] > v) right = at
      else left = at + 1
    }
    // 先保存待插入值再从右向左搬移，不能在移动时覆盖尚未读取的元素。
    for (let j = i; j > left; j--) { a[j] = a[j - 1]; moves++ }
    a[left] = v
    add('插入下标 ' + left + '，已有序前缀扩展到 ' + (i + 1) + ' 项。', [left], range(0, i + 1), '比较 ' + comparisons + ' 次 · 右移 ' + moves + ' 次')
  }
  return { frames, result: '升序 ' + a.join('，') }
}
