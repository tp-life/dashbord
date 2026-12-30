// 当日调度权限在用户确认整版计划时一起保存。修改优先级和权重可以独立预览，不改长期目标。
import type { Allocation, Dispatch, StudyData } from './study'

/** modeNames 使用和服务端相同的三种权限。旧记录未带调度字段时，沿用默认半自动。 */
export const modeNames = { manual: '手动', assist: '半自动', auto: '全自动' }

/** DispatchEditor 接收当前规则、可选目标列表和修改回调，返回授权表单。未授权目标不会自动增删，异常由保存入口展示。 */
export function DispatchEditor({ rules, goals, change, preview, disabled }: {
  rules: Dispatch; goals: StudyData['goals']; change: (value: Dispatch) => void; preview: () => void; disabled: boolean
}) {
  /** update 接收目标字符串标识及新配额，无返回值。复制配置表防止编辑未确认草案时改变旧版本。 */
  function update(id: string, quota: Allocation) {
    change({ ...rules, goals: { ...rules.goals, [id]: quota } })
  }
  return <details className="rounded-lg border border-hairline p-3">
    <summary className="cursor-pointer text-ink">今日调度 · {modeNames[rules.mode]} · 分配学习时间</summary>
    <fieldset className="mt-3 min-w-0 space-y-3" disabled={disabled}>
      <div className="flex flex-wrap gap-2">
        {(Object.keys(modeNames) as Dispatch['mode'][]).map(mode =>
          <button type="button" key={mode} aria-pressed={mode === rules.mode}
            className={'ui-btn ui-btn-sm ' + (mode === rules.mode ? 'ui-btn-primary' : '')}
            onClick={() => change({ ...rules, mode })}>{modeNames[mode]}</button>)}
      </div>
      <p className="text-xs text-muted">{rules.mode === 'manual' ? '只生成建议，每次调整都由你确认。'
        : rules.mode === 'assist' ? '完成任务后，只调整当天尚未开始、未锁定的任务顺序。'
          : '完成任务后，在今日预算内自动增减勾选目标的步骤。未授权目标、手填任务、已开始和锁定项保留。'} 不会自动写入日历。</p>
      {goals.length > 0 && <p className="text-xs text-muted">同等紧急程度下优先安排高优先级目标，再按权重分配。权重默认用每日分钟数，设为 0 暂停今天的新推荐。</p>}
      {goals.map(g => {
        const q = rules.goals?.[g.id] ?? { weight: g.minutes, priority: 1, auto: false }
        return <div className="flex flex-wrap items-center gap-2" key={g.id}>
          <span className="min-w-0 flex-1 basis-36 break-words">{g.title}</span>
          <select className="ui-select" aria-label={g.title + '优先级'} value={q.priority} onChange={e => update(g.id, { ...q, priority: Number(e.target.value) })}>
            <option value={2}>高优先级</option><option value={1}>普通</option><option value={0}>低优先级</option>
          </select>
          <label>权重 <input className="ui-input w-20" aria-label={g.title + '权重'} type="number" min={0} max={1440} value={q.weight}
            onChange={e => update(g.id, { ...q, weight: Math.max(0, Math.min(1440, Math.floor(Number(e.target.value)))) })} /></label>
          {rules.mode === 'auto' && <label className="flex items-center gap-1"><input type="checkbox" checked={q.auto} onChange={e => update(g.id, { ...q, auto: e.target.checked })} />允许自动安排</label>}
        </div>
      })}
      <button type="button" className="ui-btn ui-btn-sm" onClick={preview}>按规则重新推荐</button>
      <p className="text-xs text-muted">重新推荐会替换草案中的可选任务。确认计划后当日生效。</p>
    </fieldset>
  </details>
}
