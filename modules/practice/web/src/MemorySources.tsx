/** 记忆来源只携带学习操作号与版本摘要。用户主动展开核对时才查询当前原件，失效来源不展示旧标题。 */
import { useState } from 'react'
import { description, RecordPicker, useRecords, type RecordRef } from './GoalRecords'
import { PermissionChanges } from './PermissionChanges'
import { Notice } from './runtime'

export type EvidenceRef = RecordRef & { version: string }
const kinds = { attempt: '刷题作答', card_review: '卡片评分', submission: '专项训练', session: '专注会话' }

/** VerifyRecord 接收待核对的原始引用、刷新序号和可选授权操作，返回最新版本一致的摘要。读取失败或原件已变更时不能授权。 */
function VerifyRecord({ record, rev, grant }: { record: EvidenceRef; rev: number; grant?: () => void }) {
  const state = useRecords([{ record }], rev)
  const row = state.records.get(record.kind + ':' + record.id)
  if (state.loading) return <p>正在核对…</p>
  if (!row || row.stamp !== record.version) return <p>{state.failure || '原记录已更新、已撤回或尚未同步。请在复核时移除或重新选择。'}</p>
  return <div className="space-y-1 break-words rounded-lg bg-surface-subtle p-2">
    <p>{row.title} · {description(row)}</p>
    {grant && <button className="ui-btn ui-btn-sm" type="button" onClick={grant}>确认允许本机统计这一条</button>}
  </div>
}

/** SourceEditor 接收当前草案的引用、用户勾选的授权、刷新序号及修改回调，返回独立编辑区域。移除关联不删除原始证据。 */
export function SourceEditor({ refs, allow, rev, change, previous }: {
  refs: EvidenceRef[]; previous: string[]; allow: string[]; rev: number; change: (refs: EvidenceRef[], allow: string[]) => void
}) {
  const [picker, setPicker] = useState(false)
  const [checked, setChecked] = useState<string[]>([])
  return <div className="space-y-2 rounded-xl border border-hairline p-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <strong>学习记录依据 · {refs.length} / 10</strong>
      <button type="button" className="ui-btn ui-btn-sm" disabled={refs.length >= 10} onClick={() => setPicker(true)}>从学习记录选择依据</button>
    </div>
    <p className="text-xs text-muted">关联会随记忆同步。单独勾选允许本机统计的记录，保存后取代原许可。原始记录不会复制到正文。</p>
    {refs.map((ref, index) => <div key={ref.version} className="space-y-1 border-t border-hairline pt-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <label className="flex items-center gap-2"><input type="checkbox" disabled={!checked.includes(ref.version)} checked={allow.includes(ref.version)} onChange={e => change(refs, e.target.checked ? [...allow, ref.version] : allow.filter(id => id !== ref.version))} />
          允许本机统计第 {index + 1} 条 · {kinds[ref.kind]}
        </label>
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => change(refs.filter(r => r !== ref), allow.filter(v => v !== ref.version))}>移除关联</button>
      </div>
      {checked.includes(ref.version) ? <VerifyRecord record={ref} rev={rev} /> :
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => setChecked([...checked, ref.version])}>读取并核对这条依据</button>}
    </div>)}
    {refs.length > 0 && <p className="text-xs text-muted">只按有效记录重算困难项数量和练习建议。没有可用依据时保留手写内容，暂停整条引用。移除全部关联并保存可改为独立记忆。</p>}
    <PermissionChanges entries={[...new Set([...previous, ...allow])].map(stamp => {
      // 移除关联后新列表下标会变化。已移除的许可单独计数，避免把旧位置当成新表单中的另一条依据。
      const index = refs.findIndex(r => r.version === stamp)
      return { label: index < 0 ? '已移除的关联（原许可 ' + (previous.indexOf(stamp) + 1) + '）' : '第 ' + (index + 1) + ' 条依据', saved: previous.includes(stamp), selected: allow.includes(stamp) }
    })} />
    {picker && <RecordPicker memory nodes={refs.map(record => ({ record }))} rev={rev} limit={10 - refs.length} close={() => setPicker(false)}
      accept={rows => {
        setChecked([...checked, ...rows.map(r => r.stamp)])
        change([...refs, ...rows.map(r => ({ kind: r.kind, id: r.id, version: r.stamp }))], allow)
        setPicker(false)
      }} />}
  </div>
}

/** MemorySources 接收已复核分支的来源、有效许可、统计建议及控制操作，返回来源管理区。撤回直接按版本执行，即便原件不可用也能停止引用。 */
export function MemorySources({ refs, allowed, valid, insight, rev, busy, expired, act }: {
  refs: EvidenceRef[]; allowed: string[]; valid: string[]; insight?: string; rev: number; busy: boolean; expired: boolean
  act: (action: 'grant' | 'revoke', stamp: string) => void
}) {
  const [inspect, setInspect] = useState('')
  return <fieldset className="space-y-2 rounded-xl border border-hairline p-3" disabled={busy}>
    <strong>本机有效依据 · {valid.length} / {refs.length}</strong>
    {insight ? <p>学习记录推断（不确定）· {insight}</p> : <Notice>暂无可用依据，已停止引用这条记忆。手写内容仍然保留。</Notice>}
    {refs.map((r, index) => {
      const enabled = allowed.includes(r.version)
      const visible = inspect === r.version
      return <div key={r.version} className="space-y-1">
        <div className="flex flex-wrap items-center gap-2">
          <span>{index + 1}. {kinds[r.kind]} · {valid.includes(r.version) ? '已采用' : enabled ? '暂不可用' : '本机未授权'}</span>
          <button className="ui-btn ui-btn-sm" onClick={() => setInspect(visible ? '' : r.version)}>{visible ? '收起依据' : '核对原记录'}</button>
          {enabled && <button className="ui-btn ui-btn-sm" onClick={() => { setInspect(''); act('revoke', r.version) }}>撤回本机依据许可</button>}
        </div>
        {visible && <VerifyRecord record={r} rev={rev} grant={enabled || expired ? undefined : () => { setInspect(''); act('grant', r.version) }} />}
      </div>
    })}
    <p className="text-xs text-muted">撤回只影响本机，其他依据会重新统计。要跨端移除关联，请复核并更正。已发出的内容无法撤回。</p>
  </fieldset>
}
