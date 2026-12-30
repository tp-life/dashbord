/** 项目交互采样共用最近秩统计，保留空值及失败证据。 */
/** 接收 samples（单一场景的原始记录数组）、budget（可选毫秒上限）与 minimum（最少有效样本）。
 * 返回最近秩分位数、失败分类和达标判断。初次冷启动只有观测值；不足量、超时和测量错误均不算通过。
 * 缺失或非有限时长列入失败，错误样本禁止用零填充，也不能用成功分布掩盖失败。无外部副作用。 */
export function distribution(samples, budget, minimum = 100) {
  const values = []
  let timeouts = 0
  let errors = 0
  for (const sample of samples) {
    if (sample?.failure === 'timeout') timeouts++
    else if (sample?.failure || !Number.isFinite(sample?.ms) || sample.ms < 0) errors++
    else values.push(sample.ms)
  }
  values.sort((a, b) => a - b)
  /** 接收 fraction（0 到 1 之间的分位点），返回该秩的原始毫秒数，空组返回空值，无异常。 */
  const rank = fraction => values[Math.ceil(fraction * values.length) - 1] ?? null
  const p95 = rank(0.95)
  const verdict = !Number.isFinite(budget) ? 'observed'
    : errors + timeouts ? 'failed'
    : values.length < minimum ? 'insufficient'
    : p95 <= budget ? 'passed' : 'over-budget'
  return { attempts: samples.length, valid: values.length, timeouts, errors, p50: rank(0.5), p95, max: rank(1), budget, verdict }
}
