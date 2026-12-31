/** 以提交为基线浏览项目。目录、行号、来源和选中的提交只保留在当前页面，不写入访问历史或同步设置。 */
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { useCapabilityAvailable } from '@workbench/shell'
import type { Commit, HubProject } from './api'
import { Raster, useLineEditors, type SourceImage } from './SourceMedia'
import { getProjectsContext } from './setup'
import { api, useShell } from './runtime'
import { sourcePageMatches, type SourceLocation as Location } from './sourceSnapshots'
import { useExecutionScope } from './useExecutionScope'

type Entry = { name: string; size: number; object: string; mode: string }
type SourcePage = {
  workspace: string; mode: string
  path: string; head: string; entry?: Entry; children?: Entry[]; skip: number; more: boolean; limit: number
  lines?: string[]; origins?: { sha: string; author: string }[]; count: number; maximum: number; deferred?: boolean; image?: SourceImage; reason?: string; history?: Commit[]
}
/** 消费方只传递稳定项目标识和提交内定位，不向可选模块发送本机路径、凭据或正文。 */
type ReadingTarget = { project_id: string; file: string; head: string; line: number }
const reader = 'codelab.open_project_file.v1'
const root: Location = { path: '', head: '', mode: 'browse', skip: 0 }

/** 接收 project（项目基线）和 renderCommit（本模块提交详情渲染器）。返回源码浏览器，路径或版本变化时取消旧读取，读取失败可回到最新根目录。 */
export function SourceBrowser({ project, renderCommit }: { project: HubProject; renderCommit: (sha: string) => ReactNode }) {
  const { notify } = useShell()
  const available = useCapabilityAvailable(reader)
  const [location, setLocation] = useState<Location>(root)
  const [page, setPage] = useState<SourcePage>()
  const [error, setError] = useState('')
  const [commit, setCommit] = useState('')
  const [line, setLine] = useState(1)
  // 一次定位只占用发起它的页面。用户可以在等待期间切换文件，迟到的旧响应不能解除新页面的防重复操作。
  const [openingPage, setOpeningPage] = useState<Location>()
  const { editor, chooser, locating, locate } = useLineEditors(project, location, page?.workspace)
  const opening = locating || openingPage === location
  const current = useRef(location)
  const detail = useRef<HTMLDivElement>(null)
  const { id, updated_at } = project
  const canRead = useExecutionScope(id, available)

  // 每次导航只接受当前请求的响应。不能在读取新目录期间继续使用旧文件的行号或外部打开入口。
  useLayoutEffect(() => {
    current.current = location
    const request = new AbortController()
    const query = new URLSearchParams({ path: location.path, head: location.head, mode: location.mode, skip: String(location.skip), updated_at })
    query.set('workspace', location.workspace ?? '')
    if (location.large) query.set('large', '1')
    void api<SourcePage>('/api/projects-hub/' + encodeURIComponent(id) + '/git/source?' + query, {
      signal: request.signal, cache: 'no-store', timeoutMs: 24000,
    }).then(result => {
      if (request.signal.aborted) return
      if (!sourcePageMatches(location, result)) {
        throw new Error('提交或文件已变化，请返回根目录')
      }
      setPage(result)
    }).catch(reason => {
      if (!request.signal.aborted) setError(reason instanceof Error ? reason.message : '读取源码失败')
    })
    return () => request.abort()
  }, [location, id, updated_at])

  useEffect(() => {
    if (commit) detail.current?.scrollIntoView({ block: 'nearest' })
  }, [commit])

  /** 接收 next（目标相对路径、分页和模式）。无返回值，重置详情与目标行，只有显式刷新才放弃原提交。 */
  function go(next: Location) {
    setPage(undefined)
    setCommit('')
    setError('')
    setLine(next.skip + 1)
    setLocation({ ...next })
  }

  /** 无参数，返回深读完成通知。权限缺失、绑定失效和本机内容变化均保留当前预览。 */
  async function openReader() {
    if (!page || opening || !canRead() || document.hidden) return
    setOpeningPage(location)
    try {
      const context = getProjectsContext()
      if (!context || !available) throw new Error('源码阅读暂不可用')
      const result = await context.capabilities.call<ReadingTarget, { opened: boolean }>(reader, {
        project_id: id, file: page.path, line, head: page.head,
      }, { timeoutMs: 20000 })
      if (!result.opened) throw new Error('未找到匹配的本机源码仓库，请先在源码阅读中导入该项目')
    } catch {
      if (current.current === location && canRead()) notify('源码阅读未能打开此文件，可继续查看本页内容和文件历史', true)
    } finally { setOpeningPage(active => active === location ? undefined : active) }
  }

  const history = location.mode === 'history'
  const file = page?.entry && page.entry.mode !== '040000'
  const parts = location.path ? location.path.split('/') : []
  const size = history ? 30 : 200
  const baseline = { head: page?.head ?? location.head, workspace: page?.workspace ?? location.workspace }
  const fixed = { ...location, ...baseline, object: page?.entry?.object }
  return <section className="min-w-0 space-y-3 text-[13px]" aria-label="提交源码">
    <div className="flex flex-wrap items-center gap-2">
      <button type="button" className="ui-btn ui-btn-sm" onClick={() => go(root)}>刷新至最新提交</button>
      {page && <span className="select-text break-all font-mono text-xs text-muted">{page.head}</span>}
      <span className="text-xs text-muted">只显示已提交内容</span>
    </div>
    {error && <p role="alert" className="text-tone-warn">{error}</p>}
    {!error && !page && <p role="status">正在读取…</p>}
    {page && <>
      <nav aria-label="源码路径" className="flex flex-wrap gap-2 break-all">
        <button type="button" className="text-tone-info" onClick={() => go({ ...root, ...baseline })}>根目录</button>
        {parts.map((part, i) => <span key={i}>/ <button type="button" className="whitespace-pre-wrap text-tone-info"
          onClick={() => go({ ...root, ...baseline, path: parts.slice(0, i + 1).join('/') })}>{part}</button></span>)}
      </nav>
      {!file && <div className="divide-y divide-hairline rounded-lg border border-hairline">
        {(page.children ?? []).map(child => {
          const folder = child.mode === '040000'
          const regular = child.mode === '100644' || child.mode === '100755'
          return <button key={child.name} type="button" disabled={!folder && !regular}
            className="flex w-full items-center justify-between gap-3 p-2 text-left enabled:hover:bg-surface-sunken disabled:text-muted"
            onClick={() => go({ ...root, ...baseline, path: [...parts, child.name].join('/'), object: child.object })}>
            <span className="whitespace-pre-wrap break-all font-mono">{child.name}{folder && '/'}</span>
            <span className="shrink-0 text-xs text-muted">{folder ? '目录' : regular ? child.size + ' B' : child.mode === '160000' ? '子模块' : '链接'}</span>
          </button>
        })}
        {!page.children?.length && <p className="p-3 text-muted">此目录没有可显示的条目</p>}
      </div>}
      {file && <>
        <div className="flex flex-wrap items-center gap-2">
          {(['browse', 'history', 'blame'] as const).map(mode => <button key={mode} type="button" className="ui-btn ui-btn-sm"
            aria-pressed={mode === location.mode} disabled={location.mode === mode || (mode === 'blame' && (!!page.reason || !!page.image || !!page.deferred))}
            onClick={() => go({ ...fixed, mode, skip: history || mode === 'history' ? 0 : page.skip })}>
            {{ browse: '文件内容', history: '文件历史', blame: '逐行来源' }[mode]}</button>)}
          <span className="text-muted">{page.entry?.size} B · 自动预览 {page.limit / 1024} KiB · 按需上限 {page.maximum / 1048576} MiB</span>
        </div>
        {history ? <div className="divide-y divide-hairline">
          {page.history?.map(item => <button key={item.sha} type="button" className="flex w-full flex-wrap gap-3 py-2 text-left hover:bg-surface-sunken"
            onClick={() => setCommit(item.sha)}><code>{item.sha.slice(0, 10)}</code>
            <span className="min-w-0 flex-1 break-words">{item.subject}</span><span>{item.author} · {new Date(item.at).toLocaleDateString()}</span></button>)}
          {!page.history?.length && <p>当前提交下没有文件历史</p>}
        </div> : page.deferred ? <button type="button" className="ui-btn" onClick={() => go({ ...fixed, large: '1' })}>
          文件较大，点击加载 {page.entry?.size} B
        </button> : page.image ? <Raster image={page.image} label={page.path} /> : page.reason ? <p>{page.reason}</p> : !page.count ? <p>空文件</p> : <>
          <div className="flex flex-wrap items-center gap-2">
            <span>已选第 {line} 行，共 {page.count} 行</span>
            {editor && <>{chooser}<button type="button" className="ui-btn ui-btn-sm" disabled={opening} onClick={() => void locate(page.path, line, { head: page.head })}>定位到本机文件</button></>}
            {!available && <span className="text-xs text-muted">源码阅读未启用，可在此查看文件历史和逐行来源</span>}
            {available && !location.large && <button type="button" className="ui-btn ui-btn-sm" disabled={opening} onClick={() => void openReader()}>在源码阅读中打开</button>}
          </div>
          <div className="max-h-[60vh] overflow-auto rounded-lg border border-hairline bg-surface p-2 font-mono text-xs leading-6">
            {page.lines?.map((text, i) => {
              const n = page.skip + i + 1
              const origin = page.origins?.[i]
              return <div key={n} className={'flex w-max min-w-full ' + (line === n ? 'bg-tone-info-soft' : '')}>
                {origin && <button type="button" className="w-52 truncate text-left text-tone-info" title={origin.sha + ' ' + origin.author}
                  onClick={() => setCommit(origin.sha)}>{origin.sha.slice(0, 9)} {origin.author}</button>}
                <button type="button" aria-pressed={line === n} onClick={() => setLine(n)} className="w-16 select-none pr-3 text-right text-muted">{n}</button>
                <code className="select-text whitespace-pre">{text}</code>
              </div>
            })}
          </div>
        </>}
      </>}
      {(page.skip > 0 || page.more) && <div className="flex items-center gap-3">
        <button className="ui-btn ui-btn-sm" type="button" disabled={!page.skip} onClick={() => go({ ...fixed, skip: Math.max(0, page.skip - size) })}>上一页</button>
        <span>第 {Math.floor(page.skip / size) + 1} 页</span>
        <button className="ui-btn ui-btn-sm" type="button" disabled={!page.more} onClick={() => go({ ...fixed, skip: page.skip + size })}>下一页</button>
      </div>}
      {commit && <div ref={detail} className="space-y-2"><button type="button" className="ui-btn ui-btn-sm" onClick={() => setCommit('')}>收起提交详情</button>{renderCommit(commit)}</div>}
    </>}
  </section>
}
