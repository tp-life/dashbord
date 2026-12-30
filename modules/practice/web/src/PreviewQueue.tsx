/** 五类本机预检统一入口。任务随学习模块存活，离开模块、撤权和刷新都会清空执行许可。
 * 再次开启仅加载状态，需用户单独恢复。全部接口只读，任务完成表示已经交回编辑器，不代表正式入库。
 */
import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { Notice } from './runtime'
import { lockEvent, type StudyIdentity } from './studyWorkspace'
import { identify, listJobs, readInput, saveJob, enqueue, expired } from './previewStore'
import { advance, preview, Changed, titles, type Checkpoint, type JobInput, type Kind, type Proposal } from './previewWork'

const stateNames = { queued:'排队中', running:'运行中', paused:'已暂停', failed:'处理失败', ready:'等待核对', stale:'版本已变化', done:'已交给编辑器', cancelled:'已取消' }
const pages = { route:'资料库', links:'资料库', trace:'源码研究的路径编辑器', policy:'复习策略', cards:'卡片导入' }
type Command = 'resume' | 'pause' | 'cancel' | 'remove' | 'priority' | 'take'
type Delivery = (value: Proposal, scope: string) => boolean
const Queue = createContext<ReturnType<typeof useQueue> | null>(null)

/** useQueue 接收模块可用状态 enabled，返回受保护的本机任务与操作方法。当前标签只执行本人显式授予的修订。
 * 多标签并发时由存储事务核对修订。身份变化、网络故障或权限失效均停止自动调度，不能恢复旧的临时许可。
 */
function useQueue(enabled: boolean) {
  const [jobs, show] = useState<Checkpoint[]>([])
  const [message, warn] = useState('')
  const [busy, wait] = useState(false)
  const [opened, expand] = useState(false)
  const [tick, update] = useState(0)
  const runtime = useRef({
    grants:new Map<string,string>(), owner:undefined as StudyIdentity | undefined,
    work:undefined as { id:string; controller:AbortController } | undefined,
    command:undefined as AbortController | undefined, refresh:0,
  }).current

  /** lock 无参数，撤销当前所有操作和内存许可，无返回值。落盘的运行中状态将显示为需手动继续。 */
  function lock() {
    runtime.command?.abort()
    runtime.work?.controller.abort()
    runtime.command = runtime.work = runtime.owner = undefined
    runtime.grants.clear()
    runtime.refresh++
    show([]); expand(false); wait(false); warn('')
  }
  useEffect(() => {
    if (!enabled) { lock(); return }
    window.addEventListener(lockEvent,lock)
    return () => { window.removeEventListener(lockEvent,lock); lock() }
  }, [enabled])

  /** refresh 接收已核对的身份，异步读取进度并淘汰过期响应。清理时产生的存储错误由调用者处理。 */
  async function refresh(owner: StudyIdentity) {
    const seq = ++runtime.refresh
    const list = await listJobs(owner)
    if (seq !== runtime.refresh || owner !== runtime.owner) return
    for (const [id,rev] of runtime.grants) {
      if (!list.some(j => j.id === id && j.rev === rev)) runtime.grants.delete(id)
    }
    show(list)
    expand(true)
  }
  useEffect(() => {
    if (!opened || !enabled) return
    // 其他窗口清理、接管或暂停时，下一次检查点会被版本保护拒绝。定时复核不触发新网络请求。
    const timer = window.setInterval(() => {
      if (runtime.owner && !runtime.command && !runtime.work) void refresh(runtime.owner).catch(() => warn('请重新读取任务'))
    }, 5000)
    return () => window.clearInterval(timer)
  }, [opened,enabled])

  /** act 接收可选命令、任务、预检输入、原工作区与结果接收函数。返回操作完成信号。所有人工控制先撤销在途分片再做修订比较。 */
  async function act(command?:Command, job?:Checkpoint, input?:JobInput, scope?:string, deliver?:Delivery) {
    if (!enabled || runtime.command) return
    // 暂停和取消即刻终止本页请求。即使网络断开，未获本次许可也不能再调度下一片。
    if (job && (command === 'pause' || command === 'cancel')) {
      runtime.grants.delete(job.id)
      if (runtime.work?.id === job.id) runtime.work.controller.abort()
    }
    const controller = runtime.command = new AbortController()
    const signal = controller.signal
    warn(''); wait(true)
    try {
      const local = command === 'pause' || command === 'cancel' || command === 'remove'
      const owner = local && runtime.owner ? runtime.owner : await identify(runtime.owner?.scope || scope,signal)
      signal.throwIfAborted()
      if (scope && scope !== owner.scope) throw new Changed()
      runtime.owner ??= owner
      const current = runtime.owner
      if (input) {
        const next = await enqueue(current,input)
        signal.throwIfAborted()
        runtime.grants.set(next.id,next.rev)
      } else if (job && command) {
        if (runtime.work?.id === job.id) runtime.work.controller.abort()
        runtime.grants.delete(job.id)
        if (command === 'take' && deliver && job.state === 'ready') {
          const data = await readInput(current,job)
          const value = await preview(data,current.scope,signal,job.marks)
          // 在途时切换账号、关闭编辑器或他端取消后不能把候选交给新表单。
          await identify(current.scope,signal)
          signal.throwIfAborted()
          if (expired(job)) throw new Changed()
          // 仅重读轻量状态，避免取用大卡包时为确认修订号再解密一整份文件。
          const versions = await listJobs(current)
          if (!versions.some(row => row.id === job.id && row.rev === job.rev)) throw new Changed()
          signal.throwIfAborted()
          if (!deliver(value,current.scope)) throw new Error('编辑器已关闭或输入已变，请重新核对')
          await saveJob(current,{ ...job,state:'done' })
        } else if (command === 'remove') {
          await saveJob(current,job,undefined,true)
        } else {
          const next = await saveJob(current, command === 'priority' ? { ...job,priority:!job.priority }
            : { ...job,state:command === 'cancel' ? 'cancelled' : command === 'resume' ? 'queued' : 'paused',reason:undefined })
          signal.throwIfAborted()
          if (next.state === 'queued' || next.state === 'running') runtime.grants.set(next.id,next.rev)
        }
      }
      await refresh(current)
    } catch (e) {
      if (signal.aborted) return
      if ((e as { status?:number })?.status === 403 || (e as { status?:number })?.status === 401) {
        lock()
        warn('工作区授权失效，请回原工作区核对')
        return
      }
      if (e instanceof Changed && job && runtime.owner) {
        await saveJob(runtime.owner,{ ...job,state:'stale' }).catch(() => undefined)
      }
      if (runtime.owner) await refresh(runtime.owner).catch(() => undefined)
      if (!signal.aborted) warn(e instanceof Changed ? '输入版本已变化，请回原页面重新准备。' : e instanceof Error ? e.message : '本机任务暂不可用')
    } finally {
      if (runtime.command === controller) { runtime.command = undefined; wait(false) }
    }
  }

  useEffect(() => {
    const owner = runtime.owner
    if (!enabled || busy || !owner || runtime.work || runtime.command) return
    const job = jobs.find(j => (j.state === 'queued' || j.state === 'running') && runtime.grants.get(j.id) === j.rev && !expired(j))
    if (!job) return
    const controller = new AbortController()
    runtime.work = { id:job.id, controller }
    const signal = controller.signal
    /** step 接收已授权的本机身份和任务，异步只推进一片；暂停、超时与异常不重新发送。 */
    async function step(identity:StudyIdentity, current:Checkpoint) {
      let running = current
      try {
        signal.throwIfAborted()
        running = await saveJob(identity,{ ...current,state:'running' })
        signal.throwIfAborted()
        runtime.grants.set(current.id,running.rev)
        await refresh(identity)
        const data = await readInput(identity,running)
        signal.throwIfAborted()
        const proposal = await advance(running,data,identity.scope,signal)
        signal.throwIfAborted()
        const next = await saveJob(identity,proposal)
        signal.throwIfAborted()
        if (next.state === 'queued') runtime.grants.set(next.id,next.rev)
        else runtime.grants.delete(next.id)
      } catch (err) {
        if (!signal.aborted) {
          runtime.grants.delete(current.id)
          // 认证失败会影响整个工作区。停止所有已排队片段，重新加载也不能沿用上次批准。
          if ((err as { status?:number })?.status === 403 || (err as { status?:number })?.status === 401) {
            lock()
            warn('工作区授权失效，请回原工作区核对')
            return
          }
          const stale = err instanceof Changed
          await saveJob(identity,{ ...running,state:stale ? 'stale' : 'failed',reason:stale ?
            '版本已变化，请重新选择输入。' : '请核对网络、工作区授权和输入，已完成部分保留。' }).catch(() => undefined)
        }
      } finally {
        if (runtime.work?.controller === controller) {
          runtime.work = undefined
          await refresh(identity).catch(() => { runtime.grants.clear(); warn('无法核对本机进度，请重新读取任务') })
          update(n => n+1)
        }
      }
    }
    // 片间让出主线程供暂停或调优先级。选择下一片时重新按队列排序，不占用数据库锁等待网络。
    // 即使等待期间取消，也让回调进入 finally 释放槽位。过期信号会在实际读写前退出。
    window.setTimeout(() => void step(owner,job),150)
  }, [enabled,busy,jobs,tick])

  return { jobs,message,busy,opened,act,active:(job:Checkpoint) => runtime.grants.get(job.id) === job.rev }
}

/** PreviewQueue 接收模块启用状态和子页面，返回跨学习页签存活的本机队列。离开模块或注销后需本人重新开启。 */
export function PreviewQueue({ enabled, children }: { enabled:boolean; children:ReactNode }) {
  return <Queue.Provider value={useQueue(enabled)}>{children}</Queue.Provider>
}

type Props = { kinds?: Kind[]; input?: JobInput; scope?: string; deliver?: Delivery; disabled?: boolean }
/** PreviewTasks 接收页面支持的类型、当前输入和交付回调，返回本页或任务中心的操作区。用户确认前不读取原文件以外的数据。 */
export function PreviewTasks({ kinds, input, scope, deliver, disabled }:Props) {
  const queue = useContext(Queue)
  const [confirm,setConfirm] = useState('')
  const latest = useRef<{ deliver?: Delivery; input?: JobInput; scope?: string } | undefined>(undefined)
  useEffect(() => {
    latest.current = { deliver,input,scope }
    return () => { latest.current = undefined }
  },[deliver,input,scope])
  if (!queue) return null
  const { act,opened,message,busy } = queue
  const rows = queue.jobs.filter(job => !kinds || kinds.includes(job.kind))
  return <details className="min-w-0 space-y-2 rounded-lg border border-hairline p-3 text-sm">
    <summary className="cursor-pointer">{kinds ? '后台预检与接续' : '本机预检任务'}{rows.length ? ' · ' + rows.length : ''}</summary>
    <p className="text-xs text-muted">不调用模型，费用为零。输入和进度在本浏览器加密保留一小时。离开学习或刷新后需手动继续。只生成预览，回原页面确认后才写入。</p>
    <fieldset disabled={busy || disabled} className="min-w-0 space-y-2">
      <div className="flex flex-wrap gap-2">
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => void act(undefined,undefined,undefined,scope)}>{opened ? '刷新本机任务' : '读取本机任务'}</button>
        {input && <button type="button" className="ui-btn ui-btn-sm" onClick={() => void act(undefined,undefined,input,scope)}>加密排队 · {titles[input.kind]}</button>}
        {input?.kind === 'route' && <button type="button" className="ui-btn ui-btn-sm" onClick={() => void act(undefined,undefined,{ ...input,kind:'links' },scope)}>加密排队 · 批量关联</button>}
      </div>
      {input?.kind === 'route' && <p className="text-xs text-muted">路线只生成步骤。批量关联还会将所选资料逐一关联到新目标的对应步骤，保存目标前可逐项解除。</p>}
      {message && <Notice tone="warn">{message}</Notice>}
      {opened && !rows.length && <p>暂无对应任务</p>}
      {rows.map(job => {
        const ended = job.state === 'cancelled' || job.state === 'done'
        const pending = job.state === 'queued' || job.state === 'running'
        const running = pending && queue.active(job)
        const state = pending && !running ? '本页未授权，继续将接管任务' : stateNames[job.state]
        /** button 接收控制指令和中文名称，返回本任务操作按钮。接收时只交给仍然挂载的编辑器。 */
        function button(command:Command,label:string) {
          return <button type="button" className="ui-btn ui-btn-sm" onClick={() => {
            setConfirm('')
            // 重新核对可能需要网络往返。用户在此期间又编辑了输入时，保留当前草稿并要求重新确认。
            // 卡包按文本直接比较，避免为较大的二进制文件再复制两份完整的序列化内容。
            void act(command,job,undefined,scope,(value,identity) => {
              const editor = latest.current
              if (!editor?.deliver || editor.scope !== scope) return false
              const next = editor.input
              if (input?.kind === 'cards' && next?.kind === 'cards') {
                if (input.text !== next.text || input.deck_id !== next.deck_id || input.format !== next.format ||
                    JSON.stringify(input.mapping) !== JSON.stringify(next.mapping)) return false
              } else if (JSON.stringify(input) !== JSON.stringify(next)) return false
              return editor.deliver(value,identity)
            })
          }}>{label}</button>
        }
        return <section key={job.id} className="space-y-1 border-t border-hairline py-2">
          <strong>{titles[job.kind]} · {state} · {job.done} / {job.total}</strong>
          <p className="text-xs text-muted">{job.priority ? '优先' : '普通'} · {new Date(job.created).toLocaleTimeString()} · {job.summary || pages[job.kind]}</p>
          {job.reason && <p>{job.reason}</p>}
          <div className="flex flex-wrap gap-2">
            {ended ? button('remove','清理记录') : <>
              {job.state === 'ready' ? deliver ? confirm === job.id ? button('take','确认替换当前预览') :
                <button type="button" className="ui-btn ui-btn-sm" onClick={() => setConfirm(job.id)}>交回编辑器核对</button> :
                <p>请到{pages[job.kind]}打开「后台预检与接续」核对</p> :
                job.state !== 'stale' && <>
                  {running ? button('pause','暂停预检') : button('resume',job.state === 'failed' ? '重试未完成部分' : '继续预检')}
                  {running && button('priority',job.priority ? '改为普通' : '优先预检')}
                </>}
              {button('cancel','取消并清理输入')}
            </>}
          </div>
        </section>
      })}
    </fieldset>
  </details>
}
