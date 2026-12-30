/** 学习内部首页的附加内容。只保存区块编号和显示偏好，不持久化统计值、草稿或功能权限。 */
import { Fragment, useState, type ReactNode } from 'react'
import { ArrowDown, ArrowUp, Settings2 } from 'lucide-react'
import { api, Dialog } from './runtime'
import { newID } from './shared'
import type { Fields, Navigation } from './StudyNavigation'

const labels = { advice: '学习建议', progress: '进度与到期量', week: '学习趋势与成果', pending: '待确认卡片', problems: '今日推荐', reading: '继续阅读源码' }
type Block = keyof typeof labels
const blocks = Object.keys(labels) as Block[]
type Draft = { order: Block[]; hidden: Set<Block> }

/** layout 接收已保存字段 fields，返回去重并补齐的顺序和隐藏集合。缺少旧偏好时按出厂次序，未知区块不会渲染。 */
function layout(fields: Fields): Draft {
  const saved = fields['today.order']?.value.split(',') ?? []
  const order = new Set<Block>()
  for (const id of saved) if (Object.hasOwn(labels, id)) order.add(id as Block)
  for (const id of blocks) order.add(id)
  return { order: [...order], hidden: new Set(blocks.filter(id => fields['today.' + id]?.value === 'hidden')) }
}

/** TodaySections 接收学习偏好 navigation 和各区块内容 sections，返回可见内容。
 * 隐藏项不挂载也不请求数据。简洁、休假或功能停用时由调用方传空内容，原顺序和显隐仍保留。
 */
export function TodaySections({ navigation, sections }: { navigation: Navigation; sections: Record<Block, ReactNode> }) {
  // 首次读取尚未完成时先不挂载附加区块，防止已隐藏的建议、来源或趋势提前发出请求。
  if (!navigation.data && !navigation.error) return null
  const { order, hidden } = layout(navigation.data?.fields ?? {})
  return <>{order.map(id => !hidden.has(id) && <Fragment key={id}>{sections[id]}</Fragment>)}</>
}

/** TodayEditor 接收共享偏好 navigation 和关闭回调 close，返回局部草稿编辑器。只提交变动字段，冲突或超时保留草稿。 */
function TodayEditor({ navigation, close }: { navigation: Navigation; close: () => void }) {
  const [original, remember] = useState(navigation.data?.fields ?? {})
  const [draft, show] = useState(() => layout(original))
  const [id, identify] = useState(newID)
  const [failed, warn] = useState(false)
  const [reading, setReading] = useState(false)
  const [readError, setReadError] = useState('')
  const disabled = navigation.busy || reading
  // 实时更新不替换编辑中的顺序。对无关的侧栏修改不提示冲突，保存时仍由服务端逐项校验原修订号。
  const changed = Object.entries(navigation.data?.fields ?? {}).some(([key, field]) =>
    key.startsWith('today.') && original[key]?.base !== field.base)

  /** edit 接收下一版草稿 next，无返回值。每次修改后才更换操作号，超时重试沿用上次编号。 */
  function edit(next: Draft) {
    show(next)
    identify(newID())
    warn(false)
    setReadError('')
  }

  /** move 接收列表下标 from 和移动方向 delta，无返回值。首尾禁止越界，隐藏项保留位置以便恢复。 */
  function move(from: number, delta: number) {
    const to = from + delta
    const order = [...draft.order]
    if (!order[to]) return
    order.splice(to, 0, ...order.splice(from, 1))
    edit({ ...draft, order })
  }

  /** toggle 接收区块编号 block，无返回值。仅编辑当前页副本，取消操作不影响已保存值。 */
  function toggle(block: Block) {
    const hidden = new Set(draft.hidden)
    if (hidden.has(block)) hidden.delete(block)
    else hidden.add(block)
    edit({ ...draft, hidden })
  }

  /** save 无参数，异步保存当前页偏好，成功关闭，失败留在原页，无返回值。
   * 顺序恢复默认时写入有版本的空值。可用性由实际功能开关决定，不能借排序开启未授权内容。
   */
  async function save() {
    const order = draft.order.join(',')
    const values: Record<string, string> = { 'today.order': order === blocks.join(',') ? '' : order }
    for (const block of blocks) values['today.' + block] = draft.hidden.has(block) ? 'hidden' : ''
    if (await navigation.save(original, values, id)) close()
    else warn(true)
  }

  /** restart 无参数，异步放弃当前调整并载入最新布局，无返回值。必须在重读成功后才能覆盖草稿，避免网络故障丢失修改。 */
  async function restart() {
    setReading(true)
    try {
      const result = await api<{ fields: Fields }>('/api/practice/navigation', { cache: 'no-store' })
      remember(result.fields)
      edit(layout(result.fields))
      navigation.refresh()
    } catch {
      setReadError('无法读取最新布局，当前调整仍保留。')
    } finally {
      setReading(false)
    }
  }

  return <div className="space-y-3">
    <p className="text-sm text-muted">今日任务固定在顶部。勾选要显示的区块，使用箭头调整顺序。简洁模式、休假和功能开关会影响实际显示。</p>
    {draft.order.map((block, index) => <div key={block} className="flex items-center gap-2 border-b border-hairline text-sm">
      <label className="flex min-h-11 flex-1 items-center gap-2">
        <input type="checkbox" disabled={disabled} checked={!draft.hidden.has(block)} onChange={() => toggle(block)} />
        {labels[block]}
      </label>
      <button className="ui-icon-btn h-11 w-11" aria-label={'上移' + labels[block]} disabled={disabled || index === 0} onClick={() => move(index, -1)}><ArrowUp className="h-4 w-4" /></button>
      <button className="ui-icon-btn h-11 w-11" aria-label={'下移' + labels[block]} disabled={disabled || index === blocks.length - 1} onClick={() => move(index, 1)}><ArrowDown className="h-4 w-4" /></button>
    </div>)}
    {(failed || changed || readError) && <p role="alert" className="text-sm text-tone-error">
      {readError || (failed ? navigation.error || '布局未保存，请重试或载入最新布局。' : '其他页面已调整布局。当前修改仍保留，保存时仅提交改动项。')}
      <button className="ml-2 underline" disabled={disabled} onClick={restart}>放弃调整，载入最新</button></p>}
    <div className="flex flex-wrap items-center justify-end gap-2">
      <button disabled={disabled} className="ui-btn mr-auto" onClick={() => edit(layout({}))}>恢复默认</button>
      <button disabled={disabled} className="ui-btn" onClick={close}>取消</button>
      <button disabled={disabled} className="ui-btn ui-btn-primary" onClick={save}>{disabled ? '保存中…' : '保存布局'}</button>
    </div>
  </div>
}

/** TodayLayout 接收已授权的导航状态 navigation，返回布局入口。读取失败时允许重试，不以空偏好覆盖远端。 */
export function TodayLayout({ navigation }: { navigation: Navigation }) {
  const [editing, setEditing] = useState(false)
  /** close 无参数，保存中忽略重复关闭，避免回执未到就丢失草稿，无返回值。 */
  function close() { if (!navigation.busy) setEditing(false) }
  if (!navigation.data) return navigation.error ? <button className="ui-btn" onClick={navigation.refresh}>重读布局</button> : null
  return <>
    <button className="ui-btn" disabled={navigation.busy} onClick={() => setEditing(true)}><Settings2 className="h-4 w-4" />整理布局</button>
    <Dialog title="整理今日学习" open={editing} onClose={close}>{editing && <TodayEditor navigation={navigation} close={close} />}</Dialog>
  </>
}
