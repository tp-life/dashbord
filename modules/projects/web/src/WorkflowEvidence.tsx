/** 只读的本机工作流证据。进入详情不会运行、重试或续办命令，换项目后销毁原始请求和状态。 */
import { useEffect, useState } from 'react'
import { api, Card, useLiveEvent } from './runtime'

type Snapshot = { name: string; state: string; at: string; totals: Record<string, number> }
const states: Record<string, string> = {
  running: '执行中', interrupted: '已中断', success: '成功', cancelled: '已取消', error: '失败',
  cleanup_required: '待清理', reused: '已复用', skipped: '已跳过', pending: '待执行', waiting: '等待中',
}

/** 接收 project（可见项目标识）和 run（本机运行标识），返回最近检查点与步骤统计。读取失败清空旧值，允许手动重读。 */
export function WorkflowEvidence({ project, run }: { project: string; run: string }) {
  const [snapshot, setSnapshot] = useState<Snapshot | null>()
  const [revision, setRevision] = useState(0)

  /** 无参数或返回值。立即移除过期记录，重挂读取前的迟到响应由取消信号丢弃。 */
  function refresh() {
    setSnapshot(undefined)
    setRevision(value => value + 1)
  }
  useLiveEvent(event => {
    if (event.type === 'reset' || event.type === 'projects.changed') refresh()
  })
  useEffect(() => {
    const controller = new AbortController()
    const path = '/api/projects-hub/' + encodeURIComponent(project) + '/workflows/' + encodeURIComponent(run) + '/evidence'
    void api<Snapshot>(path, { signal: controller.signal, cache: 'no-store' })
      .then(item => { if (!controller.signal.aborted) setSnapshot(item) })
      .catch(() => { if (!controller.signal.aborted) setSnapshot(null) })
    return () => controller.abort()
  }, [project, run, revision])

  return <Card title="本机工作流检查点" description="显示最近一次记录，运行状态可能已变化。">
    {snapshot ? <div className="space-y-2 text-sm">
      <p className="break-words">{snapshot.name} · {states[snapshot.state] || '状态待核对'}</p>
      <time className="text-xs text-muted" dateTime={snapshot.at}>{new Date(snapshot.at).toLocaleString()}</time>
      <ul>{Object.entries(snapshot.totals).map(([key, count]) =>
        <li key={key}>{states[key] || '状态待核对'} · {count} 步</li>)}</ul>
    </div> : <p>{snapshot === null ? '记录不可用，请核对项目和当前设备。' : '读取中…'}</p>}
    <button type="button" className="ui-btn ui-btn-sm mt-3" disabled={snapshot === undefined} onClick={refresh}>
      {snapshot === null ? '重试' : '刷新记录'}
    </button>
  </Card>
}

