/** 专项抽查只在本页随机取样，服务端按提交时的资格复核。正式会话固定题序，跨端恢复不再重新抽取。 */
import { useState } from 'react'
import { Card, Field } from './runtime'

export type SpotPool = { concept: string; scene: string; items: string[] }
type Props = { pools: SpotPool[]; labels: Map<string, string>; start: (pool: SpotPool) => Promise<void> }

/** shuffle 接收题目版本数组，返回独立打乱的副本。教学抽样无需外部随机服务，逐位交换保证不重复、不改服务端快照。 */
function shuffle(items: string[]) {
  const copy = items.slice()
  for (let i = copy.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1))
    const saved = copy[i]
    copy[i] = copy[j]
    copy[j] = saved
  }
  return copy
}

/** SpotCheck 接收可选抽查池、知识点名称与开卷回调，返回范围和数量选择。刷新后所选范围消失时要求重选，避免错挂知识点。 */
export function SpotCheck({ pools, labels, start }: Props) {
  const [scope, setScope] = useState('')
  const [count, setCount] = useState(3)
  const [pending, setPending] = useState<SpotPool>()
  /** key 接收池子，返回无分隔符歧义的场景键，无异常。 */
  const key = (pool: SpotPool) => JSON.stringify([pool.concept, pool.scene])
  const pool = scope ? pools.find(p => key(p) === scope) : pools[0]
  const size = Math.min(count, pool?.items.length ?? 0)
  /** draw 无参数，返回开卷异步任务。网络中断时沿用同一题序与上层操作号，防止重试产生多份试卷。 */
  async function draw() {
    if (!pool || !size) return
    const paper = pending ?? { ...pool, items: shuffle(pool.items).slice(0, size) }
    setPending(paper)
    await start(paper)
  }
  if (!pools.length) return null
  return <Card title="随机抽查" description="从同一场景已独立通过的当前版本中抽取，排除未交卷和仍需复核或补弱的题。抽查失败会重新进入错题补弱。">
    <div className="flex flex-wrap items-end gap-3 text-sm">
      <Field label="抽查范围"><select className="ui-select max-w-full" value={pool ? key(pool) : ''} onChange={e => { setScope(e.target.value); setPending(undefined) }}>
        {!pool && <option value="">请重新选择</option>}
        {pools.map(p => <option key={key(p)} value={key(p)}>{labels.get(p.concept) || '自由练习'} · {p.scene} · {p.items.length} 题</option>)}
      </select></Field>
      <Field label="抽查题数"><select className="ui-select" value={size} disabled={!size} onChange={e => { setCount(Number(e.target.value)); setPending(undefined) }}>
        {Array.from({ length: Math.min(pool?.items.length ?? 0, 50) }, (_, i) => <option key={i} value={i + 1}>{i + 1} 题</option>)}
      </select></Field>
      <button type="button" className="ui-btn" disabled={!size} onClick={draw}>{pending ? '重试原抽查' : '开始随机抽查'}</button>
      {pending && <button type="button" className="ui-btn" onClick={() => setPending(undefined)}>放弃本次抽题</button>}
    </div>
  </Card>
}
