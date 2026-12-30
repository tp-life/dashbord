/** 私有源码定位仅使用宿主仓库清单与版本化定位能力。只在本人点击后查询，不把文件内容、仓库路径或授权存入浏览器。 */
import { useEffect, useRef, useState } from 'react'
import { CodelabView, Notice, codelabApi, type CodelabRepo } from './runtime'
import { inspect } from './researchModel'
import { errText } from './shared'
import type { Source } from './materials'

/** resolveCode 接收工作区字符串、候选定位、仓库标识、取消信号和是否重新定位。返回核对后的固定提交与行号，缺失或变化时抛错。
 * 新绑定允许查找当前提交。回跳必须严格核对旧版本及行号，不能把新版同名函数冒充历史位置。 */
async function resolveCode(scope: string, source: Source, repo: string, signal: AbortSignal, relocate: boolean): Promise<Source> {
  const { path: file, symbol } = source
  if (!scope || !repo || !file.trim() || !symbol.trim()) throw Error('请选择仓库，填写仓库相对路径和源码符号。')
  const result = await inspect(scope, { repo, head: relocate ? '' : source.edition, steps: [{ file, symbol }] }, signal)
  const point = result.steps?.[0]
  if (
    !point?.readable ||
    point.file !== file ||
    point.symbol !== symbol ||
    !result.head ||
    (!relocate && (result.head !== source.edition || point.line !== source.line))
  )
    throw Error('源码位置或本机文件已经变化，请回到资料库重新核对。')
  return { ...source, repo, url: '', edition: result.head, line: point.line, last_line: 0 }
}

/** CodePicker 接收原定位 source、工作区 scope 和应用回调 change，返回手动核对区。不能读取仓库时保留原定位和个人说明。 */
export function CodePicker({ source, scope, change }: { source: Source; scope: string; change: (next: Source) => void }) {
  const [repos, setRepos] = useState<CodelabRepo[]>()
  const [repo, choose] = useState(source.repo ?? '')
  const [busy, wait] = useState(false)
  const [error, fail] = useState('')
  const request = useRef<AbortController | null>(null)
  // 切换输入时取消旧核对，保留已选仓库，避免迟到的响应替换刚编辑的符号。
  useEffect(() => {
    wait(false)
    fail('')
    return () => request.current?.abort()
  }, [source])
  /** load 接收是否核对位置 locate（布尔值），异步取得可用仓库或定位。修改输入或离开后，迟到结果不再改写编辑器。 */
  async function load(locate: boolean) {
    if (busy) return
    const ctl = (request.current = new AbortController())
    wait(true)
    fail('')
    try {
      if (locate) {
        const pin = await resolveCode(scope, source, repo, ctl.signal, true)
        if (!ctl.signal.aborted) change(pin)
      } else {
        const rows = ((await codelabApi.listRepos()).items ?? []).filter((item) => item.cloned)
        if (!ctl.signal.aborted) {
          setRepos(rows)
          if (!rows.length) fail('没有可用的本机仓库，请检查克隆状态、功能开关或权限。')
        }
      }
    } catch (e) {
      if (!ctl.signal.aborted) fail(errText(e, '无法核对源码位置'))
    } finally {
      if (!ctl.signal.aborted) wait(false)
    }
  }
  return (
    <div className="space-y-2 text-sm">
      <p>可绑定本机仓库中的 Go 或 C 函数。核对会替换公开链接、版本和行号，保存后定位随学习资料同步，公开交换包不携带该定位。</p>
      {source.repo && (
        <p className="break-all">
          已绑定仓库 · {source.repo} · 第 {source.line} 行
        </p>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => load(false)}>
          选择本机仓库
        </button>
        {!!repos?.length && (
          <>
            <select
              className="ui-select max-w-full"
              aria-label="资料源码仓库"
              disabled={busy}
              value={repo}
              onChange={(e) => choose(e.target.value)}
            >
              <option value="">请选择已克隆仓库</option>
              {repos.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.display_name || r.id}
                </option>
              ))}
            </select>
            <button
              type="button"
              className="ui-btn ui-btn-sm"
              disabled={busy || !repo || !source.path || !source.symbol}
              onClick={() => load(true)}
            >
              核对并填入提交位置
            </button>
          </>
        )}
        {source.repo && (
          <button
            type="button"
            className="ui-btn ui-btn-sm"
            disabled={busy}
            onClick={() => change({ ...source, repo: undefined, edition: '', line: 0, last_line: 0, path: '', symbol: '' })}
          >
            移除仓库定位
          </button>
        )}
      </div>
      {error && <Notice tone="warn">{error}</Notice>}
    </div>
  )
}

/** CodePosition 接收可见定位 source、工作区 scope 及刷新号 rev，返回内嵌阅读器。身份、资料或本机文件失效时只保留重新核对提示。 */
export function CodePosition({ source, scope, rev }: { source: Source; scope: string; rev: number }) {
  const [open, show] = useState(false)
  const [busy, wait] = useState(false)
  const [error, fail] = useState('')
  const request = useRef<AbortController | null>(null)
  useEffect(() => () => request.current?.abort(), [])
  /** verify 无参数，异步按原始版本复核仓库权限与文件，失败时不加载阅读器、不打开外部链接。 */
  async function verify() {
    if (busy || !source.repo) return
    const ctl = (request.current = new AbortController())
    wait(true)
    fail('')
    try {
      await resolveCode(scope, source, source.repo, ctl.signal, false)
      if (!ctl.signal.aborted) show(true)
    } catch (e) {
      if (!ctl.signal.aborted) fail(errText(e, '无法核对仓库或提交，请重新定位'))
    } finally {
      if (!ctl.signal.aborted) wait(false)
    }
  }
  if (!source.repo) return null
  return (
    <div className="space-y-2">
      {open ? (
        <>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => show(false)}>
            关闭引用源码
          </button>
          <div className="h-[65vh] overflow-hidden rounded-md border border-hairline">
            <CodelabView
              payload={{
                view: 'reader',
                repoId: source.repo,
                start: { file: source.path, line: source.line },
                rev,
                onBack: () => show(false),
                onReload: () => show(false),
              }}
            />
          </div>
        </>
      ) : (
        <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={verify}>
          {busy ? '正在核对版本…' : '核对并打开源码'}
        </button>
      )}
      {error && <Notice tone="warn">{error} 可保留卡片和个人笔记，待仓库恢复后再试。</Notice>}
    </div>
  )
}
