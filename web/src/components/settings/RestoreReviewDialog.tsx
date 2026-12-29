/** 模块快照与整机恢复的最终确认。展示来源时间、范围和可核实的差异，阻塞时只允许返回。 */
import { useCallback, useEffect, useState } from 'react'
import { RestorePicker } from './RestorePicker'
import { Dialog, Notice } from '@workbench/ui'
import { registerRestoreReview, type RestoreReview } from '../../shell/restoreReview'

/** 待确认的报告只存在于当前对话框。结束回调接收确认的报告或取消信号，返回空值，不直接发起恢复。 */
interface PendingReview {
  report: RestoreReview
  source: string
  seq: number
  finish: (confirmed?: RestoreReview) => void
}

/** 接收 open（设置页是否打开），返回当前确认弹窗或空值。关闭、卸载和重复请求都会取消旧决定。 */
export function RestoreReviewDialog({ open }: { open: boolean }) {
  const [pending, setPending] = useState<PendingReview>()
  useEffect(() => {
    if (!open) return
    let current: PendingReview | undefined
    let seq = 0
    // 同一次只展示一份报告。先结束旧承诺，防止先前请求在新对话框确认后继续写入。
    const unregister = registerRestoreReview((report, source) => new Promise<RestoreReview | undefined>(resolve => {
      current?.finish()
      const request: PendingReview = {
        report, source, seq: ++seq,
        /** 接收 confirmed（可选的确认报告），仅结束当前请求一次。无返回值，过期回调直接忽略。 */
        finish(confirmed) {
          if (current !== request) return
          current = undefined
          setPending(undefined)
          resolve(confirmed)
        },
      }
      current = request
      setPending(request)
    }))
    return () => {
      unregister()
      current?.finish()
    }
  }, [open])
  if (!pending || !open) return null
  return <ReviewForm key={pending.seq} {...pending} />
}

/** 接收本次请求的报告、原始来源和完成回调，返回确认弹窗。切换选择时隐藏整模块确认，避免提交旧范围。 */
function ReviewForm({ report: original, source, finish }: PendingReview) {
  const [choosing, setChoosing] = useState(false)
  const [report, setReport] = useState(original)
  /** 接收 next（所选范围的报告），只切换预览。保持回调稳定，避免同步状态刷新导致选择器重复下载备份。 */
  const showSelected = useCallback((next: RestoreReview) => {
    setReport(next)
    setChoosing(false)
  }, [])
  const blocked = !report.preview_token || report.modules.some(m => m.missing || m.detail?.blockers?.length)
  return (
    <Dialog
      open wide title={choosing ? '选择要恢复的内容' : report.choice ? '核对局部恢复差异' : report.local ? '核对本机副本差异' : '核对恢复差异'}
      description={new Date(report.created_at).toLocaleString() + ' · 已选择 ' + report.modules.length + ' 个模块'}
      onClose={() => finish()}
      footer={<>
        <button type="button" className="ui-btn" onClick={() => finish()}>取消恢复</button>
        {choosing && <button type="button" className="ui-btn" onClick={() => setChoosing(false)}>返回差异</button>}
        {!choosing && !blocked && <button type="button" className="ui-btn ui-btn-primary" onClick={() => finish(report)}>
          {report.choice ? '仅恢复所选内容' : '确认恢复所选模块'}
        </button>}
      </>}
    >
      {choosing ? <RestorePicker source={source} local={!!original.local} onReview={showSelected} /> : <div className="space-y-4 text-sm">
        {original.selectable && <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="font-medium">{report.choice ? '局部恢复' : '当前范围为整个模块'}</span>
          <div className="flex flex-wrap gap-2">
            {report.choice && <button type="button" className="ui-btn" onClick={() => setReport(original)}>返回整个模块</button>}
            <button type="button" className="ui-btn" onClick={() => setChoosing(true)}>
              {report.choice ? '重新选择' : '选择单个项目、任务或里程碑'}
            </button>
          </div>
        </div>}
        {(report.local || report.choice) && <Notice tone="warn">恢复后会保留原有同步进度，变更将作为本机修改参与后续同步。</Notice>}
        {blocked && <Notice tone="error">当前无法安全恢复，请先处理下列问题或选择其他备份。</Notice>}
        {report.modules.map(m => (
          <section key={m.id} className="space-y-2">
            <h3 className="font-semibold">{m.title || m.id}
              {!m.missing && <span className="ml-2 text-xs font-normal text-muted">来源 {m.records} 条</span>}
            </h3>
            {m.missing ? <Notice tone="error">该备份未包含此模块，请返回调整选择。</Notice>
              : !m.detail ? <p className="text-xs text-muted">仅核对来源记录数，具体恢复规则由该模块执行。</p> : <>
                {!!m.detail.rows?.length && <div className="overflow-x-auto rounded-lg border border-current/10">
                  <table className="w-full whitespace-nowrap text-right text-xs tabular-nums">
                    <caption className="sr-only">{m.title}恢复差异</caption>
                    <thead className="bg-black/[.03] text-muted dark:bg-white/5">
                      <tr>{['类别', '新增', '覆盖', '相同', '本机保留', '跳过'].map(label =>
                        <th key={label} scope="col" className="px-3 py-2 font-medium first:text-left">{label}</th>)}</tr>
                    </thead>
                    <tbody>{m.detail.rows.map(row => <tr key={row.label} className="border-t border-current/10">
                      <th scope="row" className="px-3 py-2 text-left font-medium">{row.label}</th>
                      <td className="px-3 py-2">{row.add}</td>
                      <td className={'px-3 py-2 ' + (row.replace ? 'font-semibold text-amber-700 dark:text-amber-400' : '')}>{row.replace}</td>
                      <td className="px-3 py-2">{row.same}</td>
                      <td className="px-3 py-2">{row.keep}</td>
                      <td className="px-3 py-2">{row.skip}</td>
                    </tr>)}</tbody>
                  </table>
                </div>}
                <p className="text-xs leading-relaxed">{m.detail.apply_credentials
                  ? '将按本机授权恢复 ' + m.detail.apply_credentials + ' 条记录中的凭据字段。'
                  : m.detail.incoming_credentials ? '本机未授权恢复凭据，将保留已有凭据。' : '来源未包含凭据，保留本机已有凭据。'}</p>
                {m.detail.notices?.map(text => <p className="text-xs leading-relaxed text-muted" key={text}>{text}</p>)}
                {m.detail.blockers?.map(text => <Notice key={text} tone="error">{text}</Notice>)}
              </>}
          </section>
        ))}
        {!blocked && <p className="border-t border-current/10 pt-3 text-xs leading-relaxed text-muted">
          确认后会先核对备份和已比较的本机记录，再加密保存本机副本。预览五分钟内有效。
        </p>}
      </div>}
    </Dialog>
  )
}
