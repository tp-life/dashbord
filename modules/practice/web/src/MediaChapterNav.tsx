// 学习目录按时间轴呈现。章末只提示下一步选择，未确认开卷前不会写训练记录或更改掌握度。
import { intervalText } from './mediaTimeline'
import type { MediaChapter } from './mediaChapters'

type Props = {
  rows: MediaChapter[]; at: number; ended?: MediaChapter; disabled: boolean
  play: (row: MediaChapter, repeat: boolean) => void; quiz?: (row: MediaChapter) => void; edit?: () => void
}

/** MediaChapterNav 接收已确认目录、当前毫秒、播放结束章、禁用标记和播放回调，以及可选的自测和编辑回调。专注面板保留播放与循环，避免弹出遮挡任务的编辑窗口。
 * 返回可定位的章节列表。停在两章交界时优先保留上一章的自测入口，未进入任意章节时不推测当前章。
 */
export function MediaChapterNav({ rows, at, ended, disabled, play, quiz, edit }: Props) {
  const index = ended ? rows.findIndex(row => row.id === ended.id) : rows.findIndex(row => row.start_ms <= at && row.end_ms > at)
  const current = rows[index]
  const next = rows[index + 1]
  return <section className="min-w-0 space-y-2">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <span className="text-xs text-muted">{rows.length ? '课程目录 · ' + rows.length + ' 章' : '未保存课程目录'}</span>
      {edit && <button className="ui-btn ui-btn-sm" disabled={disabled} onClick={edit}>{rows.length ? '编辑章节' : '识别或添加章节'}</button>}
    </div>
    {ended && current && <div role="status" className="space-y-2 rounded-lg border border-primary/30 bg-surface-sunken p-3">
      <p>已到章末 · {current.title}</p>
      <div className="flex flex-wrap gap-2">
        {quiz && <button className="ui-btn ui-btn-sm ui-btn-primary" disabled={disabled} onClick={() => quiz(current)}>本章自测</button>}
        <button className="ui-btn ui-btn-sm" onClick={() => play(current,false)}>重听本章</button>
        {next && <button className="ui-btn ui-btn-sm" onClick={() => play(next,false)}>学习下一章</button>}
      </div>
    </div>}
    {!!rows.length && <details className="rounded-lg border border-hairline p-2">
      <summary className="cursor-pointer text-sm">{current ? (index+1) + '. ' + current.title : '选择章节'}</summary>
      <div className="max-h-48 overflow-y-auto">
        {rows.map((row,i) => <div key={row.id} className="flex items-center gap-1 border-b border-hairline py-1">
          <button className="min-h-11 min-w-0 flex-1 break-words text-left text-sm" aria-current={row === current ? 'true' : undefined} aria-label={'播放第 '+(i+1)+' 章'} onClick={() => play(row,false)}>
            <span className={row === current ? 'font-medium text-primary' : ''}>{i+1}. {row.title}</span>
            <small className="block text-muted">{intervalText(row)}</small>
          </button>
          <button className="ui-btn ui-btn-sm" aria-label={'循环第 '+(i+1)+' 章'} onClick={() => play(row,true)}>循环</button>
          {quiz && <button className="ui-btn ui-btn-sm" disabled={disabled} aria-label={'第 '+(i+1)+' 章自测'} onClick={() => quiz(row)}>自测</button>}
        </div>)}
      </div>
    </details>}
  </section>
}
