import { useEffect, useMemo, useRef, useState } from 'react'
import { AlertTriangle, Copy, Download, Globe, Loader2 } from 'lucide-react'
import { formatBytes } from '../../api'
import { useShell } from '../../shell/context'
import { copyText, COPY_FAILED } from '../../ui/clipboard'
import { Notice, Pill, Segmented, Tag } from '../../ui/kit'
import type { SendResponse, SSEEvent } from './api'
import { MAX_EVENTS, type Tab } from './sessions'
import { bytesOf, download, prettyJSON } from './shared'

/** Scrolls to the newest row while the reader is at the bottom; scrolling up pauses that. */
export function useFollow(dep: unknown) {
  const ref = useRef<HTMLDivElement | null>(null)
  const [follow, setFollow] = useState(true)
  useEffect(() => {
    if (follow && ref.current) ref.current.scrollTop = ref.current.scrollHeight
  }, [dep, follow])
  const onScroll = () => {
    const el = ref.current
    if (el) setFollow(el.scrollHeight - el.scrollTop - el.clientHeight < 40)
  }
  return { ref, onScroll, follow, setFollow }
}

const IMAGE_RE = /^image\/(png|jpe?g|gif|webp|avif|bmp|x-icon|vnd\.microsoft\.icon)/i

function fileName(resp: SendResponse, url: string): string {
  const last = url.split(/[?#]/)[0].split('/').pop() || ''
  if (/\.\w{1,8}$/.test(last)) return last.replace(/[^\w.-]/g, '_')
  const ext = resp.content_type.split(';')[0].split('/')[1]?.replace(/^.*\+/, '').replace(/[^\w]/g, '') || 'txt'
  return `response.${ext === 'plain' ? 'txt' : ext === 'jpeg' ? 'jpg' : ext === 'octetstream' ? 'bin' : ext}`
}

export function ResponseView({ tab }: { tab: Tab }) {
  const { notify } = useShell()
  const { resp } = tab
  const [view, setView] = useState<'body' | 'headers' | 'timing'>('body')

  const text = useMemo(() => (!resp || resp.is_base64 ? '' : prettyJSON(resp.body) ?? resp.body), [resp])
  const image = useMemo(() => {
    if (!resp?.body || !IMAGE_RE.test(resp.content_type)) return ''
    return resp.is_base64 ? `data:${resp.content_type.split(';')[0]};base64,${resp.body}` : ''
  }, [resp])
  const copyable = resp?.stream ? (tab.events || []).map((e) => e.data).join('\n') : text

  if (!resp) {
    return (
      <section className="ui-card flex min-h-[220px] flex-1 flex-col items-center justify-center gap-2 p-8 text-center text-[13px] text-muted">
        {tab.sending ? (
          <>
            <Loader2 className="h-5 w-5 animate-spin" /> 等待响应…
          </>
        ) : (
          <>
            <Globe className="h-6 w-6 text-muted-soft" />
            <div>
              填写地址后发送，快捷键 <kbd className="ui-kbd">Ctrl / ⌘</kbd> <kbd className="ui-kbd">Enter</kbd>
            </div>
          </>
        )}
      </section>
    )
  }
  const streaming = !!resp.stream && !!tab.sending
  return (
    <section className="ui-card flex min-h-[320px] flex-1 flex-col overflow-hidden">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline bg-surface px-3 py-2 sm:px-4">
        <div className="flex flex-wrap items-center gap-2.5">
          {resp.status_code > 0 && (
            <Pill tone={resp.status_code < 400 ? 'ok' : 'error'} dot>
              {resp.status}
            </Pill>
          )}
          {resp.error && <Pill tone={/^已(取消|停止)$/.test(resp.error) ? 'neutral' : 'error'}>{resp.status_code ? '未完整接收' : '失败'}</Pill>}
          {streaming && (
            <Pill tone="info" dot>
              接收中
            </Pill>
          )}
          <span className="font-mono text-[12px] tabular-nums text-muted">
            {[
              resp.timing.total_ms > 0 && `${resp.timing.total_ms} ms`,
              resp.stream ? `${(tab.events?.length || 0) + (tab.eventsDropped || 0)} 个事件` : resp.status_code > 0 && formatBytes(resp.size_bytes),
            ]
              .filter(Boolean)
              .join(' · ')}
          </span>
          {resp.truncated && <Pill tone="warn">超过 10 MB，已截断</Pill>}
        </div>
        <div className="flex items-center gap-1.5">
          <Segmented
            value={view}
            onChange={setView}
            options={[
              { value: 'body', label: resp.stream ? '事件' : '响应体' },
              { value: 'headers', label: '响应头' },
              { value: 'timing', label: '耗时' },
            ]}
          />
          <button type="button" aria-label="复制响应" title="复制响应" disabled={!copyable} onClick={() => copyText(copyable).then((ok) => notify(ok ? '已复制' : COPY_FAILED, !ok))} className="ui-icon-btn h-8 w-8">
            <Copy className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            aria-label="下载响应"
            title="下载响应"
            disabled={!resp.body && !tab.events?.length}
            onClick={() =>
              resp.stream
                ? download('events.ndjson', (tab.events || []).map((e) => JSON.stringify(e)).join('\n'), 'application/x-ndjson')
                : download(fileName(resp, tab.req.url), resp.is_base64 ? bytesOf(resp.body) : resp.body)
            }
            className="ui-icon-btn h-8 w-8"
          >
            <Download className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>
      <div className="flex min-h-0 flex-1 flex-col gap-3 p-3 sm:p-4">
        {resp.error && (
          <Notice tone={/^已(取消|停止)$/.test(resp.error) ? 'neutral' : 'error'} icon={AlertTriangle}>
            {resp.error}
          </Notice>
        )}
        {!!resp.missing_vars?.length && (
          <Notice tone="warn" icon={AlertTriangle}>
            未定义的变量：{resp.missing_vars.join('、')}
          </Notice>
        )}
        {view === 'body' &&
          (resp.stream ? (
            <EventList events={tab.events || []} dropped={tab.eventsDropped || 0} />
          ) : image ? (
            <div className="flex flex-1 items-center justify-center overflow-auto rounded-lg border border-hairline-soft bg-surface p-3">
              <img src={image} alt="响应图片" className="max-h-[60vh] max-w-full object-contain" />
            </div>
          ) : resp.is_base64 ? (
            <div className="flex flex-1 flex-col items-center justify-center gap-3 text-[13px] text-muted">
              二进制内容（{resp.content_type || '未知类型'}，{formatBytes(resp.size_bytes)}）
              <button type="button" onClick={() => download(fileName(resp, tab.req.url), bytesOf(resp.body))} className="ui-btn ui-btn-sm">
                <Download className="h-3.5 w-3.5" /> 下载
              </button>
            </div>
          ) : (
            resp.status_code > 0 && (
              <pre className="max-h-[60vh] flex-1 overflow-auto whitespace-pre-wrap break-words rounded-lg border border-hairline-soft bg-surface p-3.5 font-mono text-[12px] leading-relaxed text-body">
                {text || '（空响应体）'}
              </pre>
            )
          ))}
        {view === 'headers' && (
          <div className="max-h-[60vh] divide-y divide-hairline-soft overflow-auto font-mono text-[12px]">
            {Object.entries(resp.headers || {}).map(([k, vs]) => (
              <div key={k} className="flex gap-3 py-1.5">
                <span className="shrink-0 font-medium text-primary-ink">{k}:</span>
                <span className="break-all text-body">{vs.join(', ')}</span>
              </div>
            ))}
          </div>
        )}
        {view === 'timing' && (
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-5">
            {(
              [
                ['DNS', resp.timing.dns_ms],
                ['TCP 连接', resp.timing.connect_ms],
                ['TLS 握手', resp.timing.tls_ms],
                ['等待首字节', resp.timing.ttfb_ms],
                ['总耗时', resp.timing.total_ms],
              ] as const
            ).map(([l, v]) => (
              <div key={l} className="rounded-lg border border-hairline-soft bg-surface p-3 text-center">
                <div className="text-[11px] text-muted">{l}</div>
                <div className="mt-1 font-mono text-[15px] font-semibold tabular-nums text-ink">{v} ms</div>
              </div>
            ))}
          </div>
        )}
      </div>
    </section>
  )
}

function EventList({ events, dropped }: { events: SSEEvent[]; dropped: number }) {
  const { ref, onScroll } = useFollow(events)
  return (
    <div ref={ref} onScroll={onScroll} className="max-h-[60vh] min-h-[160px] flex-1 divide-y divide-hairline-soft overflow-auto rounded-lg border border-hairline-soft bg-surface font-mono text-[12px]">
      {dropped > 0 && (
        <div className="px-3 py-1.5 text-muted">
          只保留最近 {MAX_EVENTS} 个事件，较早的 {dropped} 个已丢弃
        </div>
      )}
      {events.length === 0 && <div className="px-3 py-6 text-center text-muted">还没有收到事件</div>}
      {events.map((e, i) => (
        <div key={dropped + i} className="flex gap-3 px-3 py-1.5">
          <span className="w-16 shrink-0 text-right tabular-nums text-muted">{(e.at_ms / 1000).toFixed(2)}s</span>
          <span className="min-w-0 flex-1 whitespace-pre-wrap break-words text-body">
            {e.event && (
              <span className="mr-2">
                <Tag mono>{e.event}</Tag>
              </span>
            )}
            {e.data}
          </span>
        </div>
      ))}
    </div>
  )
}
