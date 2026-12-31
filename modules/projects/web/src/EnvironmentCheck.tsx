/** 开发环境只保留当前窗口的设备快照。打开、同步、恢复及切换项目都不会启动探测或创建环境。 */
import { useLayoutEffect, useRef, useState } from 'react'
import { environmentHint, environmentHost } from './environmentHints'
import { useResourceSuspension } from './useResourceVisibility'
import { Loader2 } from 'lucide-react'
import { api, Dialog, Notice } from './runtime'
import type { HubProject } from './api'

/** 服务端只返回固定工具目录中的工具、官方来源和脱敏后的数字范围，不接受项目提供的下载链接。 */
interface Tool {
  name: string
  label: string
  version?: string
  reason?: string
  state: 'ready' | 'unknown' | 'missing' | 'mismatch'
  needs: { file: string; range?: string; match?: string }[] | null
  source: string
}

/** 单次检查的本机观测。服务能力缺席以空值表示，只有满足创建条件才包含预览。 */
interface Report {
  host_os?: string
  tools: Tool[]
  files: { path: string; state: string; suggested?: string }[]
  services: { total: number; running: number; unknown: number; building: number } | null
  ports: { number: number; source: string; state: string }[]
  port_warning: boolean
  running: number
  at: string
  venv?: { python: string; dir: string; args: string[]; token: string }
}

const toolStates = { ready: '已检测', unknown: '需核对', missing: '未找到', mismatch: '版本不符' }
const fileStates: Record<string, string> = { found: '已发现', skipped: '未读取', review: '脚本待审', invalid: '内容异常', absent: '未发现本地目录' }
const portStates: Record<string, string> = { free: '可用', busy: '已占用', denied: '无权限', unknown: '未知' }
const portSources: Record<string, string> = { input: '手动', worktree: '工作树', run: '运行中命令' }
const commands: Record<string, string> = {
  git: 'git --version', go: 'go version', node: 'node --version', python3: 'python3 -I -S -B --version',
  rustc: 'rustc --version', java: 'java -XX:-UsePerfData -version', docker: 'docker --version',
}
const creationArgs = ['-I', '-S', '-B', '-m', 'venv', '--without-pip', '.venv']
const expired = '创建许可已过期，请重新检查。'

/** 接收 preview（报告中的创建预览），返回是否有完整票据、路径及约定的隔离参数，无异常。
 * 只允许展示服务端支持的无下载方案，避免缺少票据时把确认误当成新检查。 */
function validPreview(preview: NonNullable<Report['venv']>): boolean {
  return [preview.token, preview.python, preview.dir].every(value => typeof value === 'string' && !!value.trim()) &&
    Array.isArray(preview.args) && preview.args.length === creationArgs.length &&
    creationArgs.every((arg, index) => preview.args[index] === arg)
}

/** 接收 text（端口输入字符串），返回去重后的本机 TCP 端口。非法值直接报错，防止浮点数、地址和空值混入。 */
function parsePorts(text: string): number[] {
  if (!text.trim()) return []
  const ports = new Set<number>()
  for (const item of text.trim().split(/[\s,，]+/)) {
    if (!/^[0-9]{1,5}$/.test(item) || Number(item) < 1 || Number(item) > 65535) throw new Error('端口请输入 1 到 65535 的整数')
    ports.add(Number(item))
  }
  if (ports.size > 12) throw new Error('一次最多检查 12 个端口')
  return [...ports]
}

/** 以 tool（单项观测）和 host（可选宿主系统名）展示版本冲突、来源和人工处理提示，返回详情行，不触发网络请求或安装操作。 */
function ToolRow({ tool, host }: { tool: Tool; host?: string }) {
  const hint = environmentHint(tool, host)
  const needed = !!tool.needs?.length
  return (
    <details className="border-b border-hairline-soft py-2">
      <summary className="cursor-pointer">
        <span className="inline-block w-20 font-medium">{tool.label}</span>
        <span className={needed && tool.state !== 'ready' ? 'text-tone-warn' : 'text-muted'}>{toolStates[tool.state]} {tool.version}</span>
        <span className="ml-2 text-xs text-muted">{needed ? '项目使用' : '可选'}</span>
      </summary>
      <div className="grid gap-1 pl-4 pt-2 text-xs text-muted">
        {tool.needs?.map((need) => (
          <div key={need.file} className={need.match === 'mismatch' ? 'text-tone-warn' : ''}>
            {need.file} {need.range} {need.match === 'mismatch' ? '· 版本不符' : need.match === 'match' ? '· 符合' : need.range ? '· 待核对' : ''}
          </div>
        ))}
        {hint && <p>{hint}</p>}
        {tool.state === 'missing' && <p>确认未安装时再按官方说明手动处理。安装可能修改工具目录和 PATH，系统目录可能需要管理员权限。</p>}
        <p>{tool.state !== 'unknown' && commands[tool.name] && <>在项目目录外核对版本 <code>{commands[tool.name]}</code> · </>}<a className="underline" href={tool.source} target="_blank" rel="noreferrer">官方获取方式</a></p>
      </div>
    </details>
  )
}

/** 接收 report（最近一次完整快照），返回工具、清单、本机服务和端口结果。未授权服务和缺失依赖目录均保留不确定性。 */
function EnvironmentResult({ report }: { report: Report }) {
  const { services } = report
  const issues = report.tools.filter((tool) => tool.needs?.length && tool.state !== 'ready')
  return (
    <div className="grid gap-4">
      <div>
        <h3 className="font-medium">开发工具 · {environmentHost(report.host_os)} · {issues.length ? issues.map((item) => item.label).join('、') + ' 需处理' : '未发现确定的版本冲突'}</h3>
        <p className="text-xs text-muted">展开查看版本要求和来源。包装脚本、项目内工具或无法安全查询的版本需手动核对。</p>
        {report.tools.map((tool) => <ToolRow key={tool.name} tool={tool} host={report.host_os} />)}
      </div>
      <div>
        <h3 className="font-medium">项目文件与依赖目录</h3>
        {!report.files.length && <p className="text-muted">在根目录和常见子目录中未识别到清单。</p>}
        {report.files.map((file) => (
          <div key={file.path} className="flex justify-between gap-2 py-0.5">
            <code className="break-all">{file.path}</code><span className="shrink-0 text-muted">{file.suggested && "推荐 " + file.suggested + " · "}{fileStates[file.state]}</span>
          </div>
        ))}
        <p className="mt-1 text-xs text-muted">外部虚拟环境或零安装项目可能没有本地依赖目录。执行安装前请先审阅仓库脚本。</p>
      </div>
      <div>
        <h3 className="font-medium">本机服务与回环 TCP 端口</h3>
        <p>命令运行中 {report.running} · {services ? '服务运行中 ' + services.running + ' / ' + services.total + '，构建中 ' + services.building + '，未知 ' + services.unknown : '服务状态未知，能力不可用或未授权'}</p>
        {report.port_warning && <p className="text-tone-warn">无法读取工作树的端口配置。</p>}
        {report.ports.map((port) => <p key={port.number}>{port.number} · {portStates[port.state]} · {portSources[port.source]}</p>)}
        <p className="text-xs text-muted">{report.ports.length ? '结果只反映检查时刻，不预留端口。' : '没有指定端口。'} 检查于 {new Date(report.at).toLocaleTimeString()}</p>
      </div>
    </div>
  )
}

/** 接收 project（当前绑定的项目），返回检查入口和确认窗口。请求失败就地提示，切换项目或关闭时取消未完成的只读请求。 */
export function EnvironmentCheck({ project }: { project: HubProject }) {
  const [open, setOpen] = useState(false)
  const [ports, setPorts] = useState('')
  const [report, setReport] = useState<Report>()
  const [operation, setOperation] = useState<'idle' | 'check' | 'create'>('idle')
  const busy = operation !== 'idle'
  const [error, setError] = useState('')
  const [receipt, setReceipt] = useState('')
  const active = useRef<AbortController | null>(null)
  const channel = useRef<BroadcastChannel | null>(null)
  const approval = useRef<{ token: string; expires: number } | null>(null)
  const base = '/api/projects-hub/' + encodeURIComponent(project.id) + '/environment/'
  /** 组件卸载时停止等待旧项目响应，无返回值。写入状态不确定时由下次检查核对，禁止自动重试。 */
  useLayoutEffect(() => () => active.current?.abort(), [])
  // 离开页面或断网时清除本机路径和创建许可。取消等待不能保证已发出的创建被撤回，恢复时仅允许手动复检。
  const creating = useRef(false)
  // 同源窗口只传撤销信号，不交换路径、探测数据或票据。通道不可用时，仍由宿主原子领取最新的一张票据。
  useLayoutEffect(() => {
    if (!open || typeof BroadcastChannel === 'undefined') return
    let peer: BroadcastChannel
    try { peer = new BroadcastChannel('projects.environment.v1.' + project.id) } catch { return }
    channel.current = peer
    /** 接收 event（同项目窗口的消息），无返回值。先撤销旧读请求，再更新界面，已发出的创建仍需等待原回执。 */
    peer.onmessage = (event: MessageEvent<unknown>) => {
      if (event.data !== 'check' || creating.current || (!approval.current && !active.current)) return
      approval.current = null
      active.current?.abort()
      active.current = null
      setOperation('idle')
      setReport(undefined)
      setError('其他窗口已发起检查，请重新检查后再创建。')
    }
    // 无参数和返回值。关闭窗口后不再接收旧项目的撤销通知。
    return () => { channel.current = null; peer.close() }
  }, [open, project.id])

  // 浏览器可能暂停计时器，因此点击时还要同步核对期限。只撤销同一次预览，避免迟到的计时器清掉新票据。
  useLayoutEffect(() => {
    const current = approval.current
    if (!current || !report?.venv) return
    const timer = window.setTimeout(() => {
      if (approval.current !== current) return
      approval.current = null
      setReport(undefined)
      setError(expired)
    }, Math.max(0, current.expires - Date.now()))
    return () => window.clearTimeout(timer)
  }, [report])

  useResourceSuspension(() => {
    approval.current = null
    active.current?.abort()
    active.current = null
    setOperation('idle')
    setReport(undefined)
    setError('')
    if (creating.current) setReceipt('已停止等待创建结果，请重新检查 .venv 后再决定下一步。')
    creating.current = false
  })

  /** 接收 token（可选的单次创建票据），异步检查或确认后复检，无返回值。写入与复检错误分别展示。 */
  async function inspect(token?: string) {
    if (active.current || document.hidden) return
    if (token !== undefined) {
      if (!token || approval.current?.token !== token) return
      if (Date.now() >= approval.current.expires) {
        approval.current = null
        setReport(undefined)
        setError(expired)
        return
      }
    }
    approval.current = null
    const request = new AbortController()
    active.current = request
    creating.current = !!token
    setOperation(token ? 'create' : 'check')
    setError('')
    setReceipt('')
    setReport(undefined)
    try {
      const numbers = parsePorts(ports)
      const options = { method: 'POST', signal: request.signal, timeoutMs: 23000 }
      if (token) {
        try {
          const result = await api<{ created: boolean }>(base + 'venv', { ...options, body: JSON.stringify({ token }) })
          if (request.signal.aborted) return
          if (result?.created !== true) throw new Error('未收到有效的创建回执。')
          setReceipt('已创建 .venv，未安装 pip 或项目依赖。')
        } catch (cause) {
          if (request.signal.aborted) return
          // 被拒绝的旧票据可能已由另一窗口取代。失败后自动复检会反过来撤销那个窗口的新票据。
          setReceipt('创建未确认，请手动重新检查 .venv。' + (cause instanceof Error ? cause.message : ''))
          return
        }
      }
      if (request.signal.aborted) return
      creating.current = false
      setOperation('check')
      // 从发起检查时保守计时，避免网络延迟延长许可。广播失败不影响宿主对项目、解释器和票据的最终复核。
      const expires = Date.now() + 5 * 60_000
      try { channel.current?.postMessage('check') } catch { /* 浏览器可能限制同源通信。 */ }
      const next = await api<Report>(base + 'check', { ...options, body: JSON.stringify({ ports: numbers }) })
      if (request.signal.aborted) return
      if (next.venv) {
        if (!validPreview(next.venv)) throw new Error('创建预览不完整，请重新检查。')
        if (Date.now() >= expires) throw new Error(expired)
        approval.current = { token: next.venv.token, expires }
      }
      setReport(next)
    } catch (cause) {
      if (!request.signal.aborted) setError(cause instanceof Error ? cause.message : '检查失败，请重新检查')
    } finally {
      if (active.current === request) {
        active.current = null
        creating.current = false
        setOperation('idle')
      }
    }
  }

  /** 无参数和返回值，关闭并清除设备数据。只读检查可取消，创建期间保持窗口，防止误以为关闭即撤销写入。 */
  function close() {
    if (creating.current) return
    active.current?.abort()
    active.current = null
    approval.current = null
    setOperation('idle')
    setOpen(false)
    setReport(undefined)
    setPorts('')
    setReceipt('')
    setError('')
  }

  return (
    <>
      <button type="button" className="ui-btn h-8" onClick={() => setOpen(true)}>环境</button>
      {open && (
        <Dialog title="检查开发环境" wide="xl" onClose={close}
          description="读取常见清单，查询本机七种工具的版本并短暂试绑端口。不会运行仓库脚本或自动安装软件。"
          footer={<>
            <button className="ui-btn" type="button" disabled={operation === 'create'} onClick={close}>关闭</button>
            <button className="ui-btn ui-btn-primary" type="button" disabled={busy} onClick={() => void inspect()}>
              {busy && <Loader2 className="h-4 w-4 animate-spin" />}{busy ? '处理中…' : report ? '重新检查' : '开始检查'}
            </button>
          </>}>
          <div className="grid gap-4 text-[13px]">
            <label className="grid gap-1">额外检查的本机 IPv4 回环 TCP 端口（可选）
              <input className="ui-input" disabled={busy} value={ports} placeholder="例如 3000, 8080" onChange={(event) => {
                approval.current = null
                setPorts(event.target.value)
                setReport(undefined)
              }} />
            </label>
            {receipt && <p role="status">{receipt}</p>}
            {error && <Notice tone="error">{error}</Notice>}
            {report && <EnvironmentResult report={report} />}
            {report?.venv && (
              <section className="grid gap-2 rounded-lg border border-hairline-soft p-3">
                <h3 className="font-medium">创建项目虚拟环境</h3>
                <code className="break-all">{JSON.stringify(report.venv.python)} {report.venv.args.join(' ')}</code>
                <p className="break-all">工作目录为 {report.venv.dir}</p>
                <p>使用本机 Python 标准库，无下载。需当前用户有项目目录写权限，仅新建 .venv，不安装 pip 和项目依赖。失败时保留已写入文件。确认五分钟内有效。</p>
                <button type="button" className="ui-btn justify-self-start" disabled={busy} onClick={() => void inspect(report.venv!.token)}>确认创建并复检</button>
              </section>
            )}
          </div>
        </Dialog>
      )}
    </>
  )
}
