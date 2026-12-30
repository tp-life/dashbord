// 离线预览沿用正式统计的半开区间和学习优先规则。只计算显示值，不改动待交内容、预算、成绩或跨端结算。
import type { Session, SessionClock } from './study'
import type { Point } from './studyProgress'

/** duration 接收待合并的秒数区间副本 ranges，返回其并集长度。过滤无效值，不修改服务端原数组。 */
function duration(ranges: [number, number][]) {
  let end = 0
  let seconds = 0
  for (const [from, to] of ranges.sort((a, b) => a[0] - b[0])) {
    if (!Number.isSafeInteger(from) || !Number.isSafeInteger(to) || to <= from || to <= end) continue
    seconds += to - Math.max(from, end)
    end = to
  }
  return seconds
}

/** previewClock 接收会话 session 和同一会话的未拒绝操作 points，返回本机合并的学习、休息与前台停留秒数。
 * 服务端汇总已包含某笔停点但回执丢失时，区间仍然只算一次。旧缓存只有合计数时无法判定重叠，保留已确认值等待重连。
 */
export function previewClock(session: Session, points: Point['point'][]) {
  if (!points.length || (!session.clock && (session.seconds || session.break || session.visible_seconds))) return
  const merged: SessionClock = {
    work: [...(session.clock?.work ?? [])],
    counted: [...(session.clock?.counted ?? [])],
    visible: [...(session.clock?.visible ?? [])],
  }
  const end = session.mode === 'timed' ? session.started + session.work * 60 : Infinity
  for (const point of points) {
    // 限时到点仍可记笔记或查看资料，前台停留不能被训练截止时间截断。
    if (point.visible) merged.visible.push([Math.max(session.started, point.visible.from), point.visible.to])
    for (const span of point.spans ?? []) {
      const range: [number, number] = [Math.max(session.started, span.from), Math.min(end, span.to)]
      merged.counted.push(range)
      if (!span.rest) merged.work.push(range)
    }
  }
  const seconds = duration(merged.work)
  return { seconds, break: duration(merged.counted) - seconds, visible_seconds: duration(merged.visible) }
}

/** cycleLeft 接收当前会话 session、是否休息 rest 与这一类已累计的秒数 elapsed，返回本轮尚余秒数。非番茄模式没有分轮截止点。 */
export function cycleLeft(session: Session, rest: boolean, elapsed: number) {
  if (session.mode !== 'pomodoro') return Infinity
  const duration = (rest ? session.rest : session.work) * 60
  return duration - (elapsed % duration)
}
