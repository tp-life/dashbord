// 同一组假设并排演算独立和叠加故障场景。比较的是推演结果，未连接生产系统，不把估算写成压测或学习成绩。
import { estimate, type Inputs } from './designModel'

const metrics = { avg:'平均 QPS', top:'峰值 QPS', reads:'峰值读 QPS', writes:'峰值写 QPS', db:'回源 QPS', spare:'库余量 QPS', capacity:'存储 GiB', cost:'存储元/月' }

/** amount 接收可缺省的数值，返回紧凑显示文本。极小非零值保留符号和有效位，避免余量为负时被误认为刚好够用。 */
function amount(n?: number) {
  if (n === undefined) return '待补'
  if (n !== 0 && (Math.abs(n) < 0.01 || Math.abs(n) >= 1e7)) return n.toExponential(2)
  return n.toLocaleString('zh-CN', { maximumFractionDigits: 3 })
}

/** hitFloor 接收容量假设 Inputs 和流量倍数 1 或 10，返回不超出数据库上限的最低读命中率文字。
 * 缺少读写比例时仍能判断总量未超限。若仅写入就超过承载上限，命中率再高也不能消除缺口。
 */
function hitFloor(input: Inputs, scale: 1 | 10) {
  const { top, reads, writes } = estimate(input, scale, false)
  if (top === undefined || input.budget === undefined) return '待补'
  if (input.budget >= top) return '0%'
  if (reads === undefined || writes === undefined) return '待补'
  if (!reads || writes > input.budget) return '写入已超限'
  // 百分比保留两位并向上取整，避免把仍会超限的截断值当作目标。
  return Math.min(100, Math.ceil(10000 * (top - input.budget) / reads) / 100) + '%'
}

/** DesignCapacity 接收当前假设及可选对照方案，返回按相同单位展示的估算表。窄屏独立滚动，错误输入由外层剔除。 */
export function DesignCapacity({ input, other }: { input: Inputs; other?: Inputs }) {
  const columns = [
    { title: '基准', data: estimate(input, 1, false) }, { title: '流量十倍', data: estimate(input, 10, false) },
    { title: '缓存失效', data: estimate(input, 1, true) }, { title: '十倍且缓存失效', data: estimate(input, 10, true) },
  ]
  // 对照方案也要承受同一组故障。仅有基准列容易把不同负载下的回源压力直接比较。
  if (other) columns.push(
    { title: '对照基准', data: estimate(other, 1, false) }, { title: '对照十倍', data: estimate(other, 10, false) },
    { title: '对照缓存失效', data: estimate(other, 1, true) }, { title: '对照十倍且缓存失效', data: estimate(other, 10, true) },
  )
  return <div className="min-w-0 space-y-2">
    <div className="overflow-x-auto">
      <table aria-label="容量与故障推演" className="w-full whitespace-nowrap text-right text-xs tabular-nums">
        <thead><tr><th className="py-2 text-left">估算指标</th>{columns.map(c => <th key={c.title} className="pl-3">{c.title}</th>)}</tr></thead>
        <tbody>{(Object.keys(metrics) as (keyof typeof metrics)[]).map(key => <tr key={key} className="border-t border-hairline">
          <th scope="row" className="py-2 text-left font-normal">{metrics[key]}</th>
          {columns.map(c => <td className="pl-3" key={c.title}>{key === 'spare' && (c.data.spare ?? 0) < 0 ?
            <strong className="text-tone-error">超出 {amount(-c.data.spare!)}</strong> : amount(c.data[key])}</td>)}
        </tr>)}</tbody>
      </table>
    </div>
    <p className="text-xs">满足数据库上限所需的最低读命中率 · 基准 {hitFloor(input, 1)} · 十倍流量 {hitFloor(input, 10)}</p>
    <p className="text-xs leading-5 text-muted">估算 v1 · 平均 QPS = 日请求量 ÷ 86,400，峰值再乘倍率。回源 = 峰值写 + 峰值读 × 未命中率。库余量 = 承载上限 − 回源。最低读命中率按（峰值请求 − 库上限）÷ 峰值读请求计算，负值取零。</p>
    <p className="text-xs leading-5 text-muted">稳态 GiB = 日写请求 × 每次净新增 KiB × 保留天数 × 总副本数 ÷ 1,048,576。月费只计存储，不含索引、流量与计算。结果未经压测。</p>
  </div>
}
