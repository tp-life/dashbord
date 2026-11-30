import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { AlertTriangle, ArrowLeftRight, Laptop, Loader2, RefreshCw, ShieldCheck, SquareTerminal, Users } from 'lucide-react'
import { EmptyState, Notice, Page, PageHeader, Pill, Segmented, StatGrid, StatTile } from '../../../ui/kit'
import { useAct, useProxydGet, type ActFn } from '../shared'
import { AccessPanel } from './AccessPanel'
import { AuditPanel } from './AuditPanel'
import { DevicesPanel } from './DevicesPanel'
import { FilesPanel } from './FilesPanel'
import { ForwardsPanel } from './ForwardsPanel'
import { ServicePanel } from './ServicePanel'
import { TerminalDialog } from './TerminalDialog'
import type { RemotePeer, RemoteStatus } from './types'

export type RemoteView = 'devices' | 'files' | 'forwards' | 'service' | 'access' | 'audit'

export interface RemoteCtx {
  st: RemoteStatus
  remotes: RemotePeer[]
  act: ActFn
  busy: string
  reload: () => Promise<void>
  openTerminal: (title: string, command?: string) => void
  sshTerm: boolean
  setSshTerm: (v: boolean) => void
  go: (v: RemoteView) => void
}

const VIEW_KEY = 'dashbord.proxyd.remoteView'
const TERM_KEY = 'dashbord.proxyd.sshSetEnvTerm'

/** Gate shared by the remote pages: proxyd's remote module is optional and off by default. */
export function useRemoteModule(active: boolean) {
  const mods = useProxydGet<{ id: string; enabled: boolean }[]>('/modules', active)
  const { busy, act } = useAct(mods.load)
  const remote = mods.data?.find((m) => m.id === 'remote')
  return { loaded: Boolean(mods.data || mods.err), enabled: remote ? remote.enabled : true, err: mods.err, busy, act }
}

export function RemoteModuleOff({ title, busy, onEnable }: { title: string; busy: boolean; onEnable: () => void }) {
  return (
    <Page>
      <PageHeader title={title} />
      <EmptyState
        icon={Laptop}
        title="proxyd 的远程访问模块未启用"
        description="远程访问提供 tailcat 加密隧道、SSH / SFTP、端口转发、浏览器终端与远程桌面，和代理功能相互独立。"
        action={
          <button type="button" disabled={busy} onClick={onEnable} className="ui-btn ui-btn-primary">
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 启用远程访问
          </button>
        }
      />
    </Page>
  )
}

export function RemoteAccessPage({ active }: { active: boolean }) {
  const gate = useRemoteModule(active)
  const on = active && gate.loaded && gate.enabled
  const status = useProxydGet<RemoteStatus>('/remote', on, 5000)
  const peers = useProxydGet<{ remotes: RemotePeer[] }>('/remote/remotes', on)
  const reload = useCallback(async () => {
    await Promise.all([status.load(), peers.load()])
  }, [status.load, peers.load])
  const { busy, act } = useAct(reload)
  const [refreshing, setRefreshing] = useState(false)

  const [view, setViewState] = useState<RemoteView>(() => (localStorage.getItem(VIEW_KEY) as RemoteView) || 'devices')
  const setView = (v: RemoteView) => {
    setViewState(v)
    localStorage.setItem(VIEW_KEY, v)
  }
  const [sshTerm, setSshTermState] = useState(() => localStorage.getItem(TERM_KEY) === '1')
  const setSshTerm = (v: boolean) => {
    setSshTermState(v)
    localStorage.setItem(TERM_KEY, v ? '1' : '0')
  }
  const [terminal, setTerminal] = useState<{ title: string; command?: string } | null>(null)
  useEffect(() => {
    if (!active) setTerminal(null)
  }, [active])

  if (!gate.loaded) return <Loader2 className="h-5 w-5 animate-spin text-muted" />
  if (!gate.enabled) {
    return <RemoteModuleOff title="远程访问" busy={gate.busy === 'on'} onEnable={() => gate.act('on', 'POST', '/modules/remote', { enabled: true }, '远程访问模块已启用')} />
  }

  const st = status.data
  const remotes = peers.data?.remotes || []
  const allPeers = st?.peers || []
  const online = allPeers.filter((p) => p.online)
  const relayed = online.filter((p) => p.path === 'derp')
  const forwards = st?.forwards || []

  const refresh = async () => {
    setRefreshing(true)
    await reload()
    setRefreshing(false)
  }

  const ctx: RemoteCtx | null = st
    ? { st, remotes, act, busy, reload, openTerminal: (title, command) => setTerminal({ title, command }), sshTerm, setSshTerm, go: setView }
    : null

  return (
    <Page>
      <PageHeader
        title="远程访问"
        description="通过 tailcat 加密隧道连接其他设备：SSH、文件传输、端口转发，并管理谁可以访问本机。"
        meta={
          st && (
            <>
              <Pill tone={st.running ? 'ok' : st.error ? 'error' : 'neutral'} dot>
                {st.running ? '隧道服务运行中' : st.enabled ? '服务未运行' : '隧道服务已关闭'}
              </Pill>
              {st.token && (
                <span>
                  本机 token <code className="font-mono text-body">{st.token}</code>
                </span>
              )}
              <span>会话用户 {st.session_user || '—'}</span>
            </>
          )
        }
        actions={
          <>
            <button type="button" onClick={refresh} className="ui-btn ui-btn-lg">
              <RefreshCw className={`h-4 w-4 ${refreshing ? 'animate-spin' : ''}`} /> 刷新
            </button>
            <button
              type="button"
              disabled={!st?.web_terminal}
              title={st?.web_terminal ? '在浏览器中打开本机 shell' : '需先在「本机服务」开启 Web 终端'}
              onClick={() => setTerminal({ title: '本机终端' })}
              className="ui-btn ui-btn-lg"
            >
              <SquareTerminal className="h-4 w-4" /> 打开终端
            </button>
          </>
        }
      />

      {status.err && !st && <Notice tone="error" icon={AlertTriangle}>无法读取远程访问状态：{status.err}</Notice>}
      {st?.error && (
        <Notice tone="error" icon={AlertTriangle} action={<button type="button" onClick={() => setView('service')} className="ui-btn">查看服务设置</button>}>
          隧道服务启动失败：{st.error}
        </Notice>
      )}
      {relayed.length > 0 && (
        <Notice tone="warn" icon={AlertTriangle}>
          {relayed.length} 个在线客户端正经 DERP 中继（TCP）连接，远程桌面、SSH 交互和大文件传输会明显变慢。请检查双方 UDP 连通性和防火墙是否放行 proxyd 入站 UDP。
        </Notice>
      )}

      {!st ? (
        !status.err && (
          <StatGrid>
            {[0, 1, 2, 3].map((i) => (
              <div key={i} className="ui-card h-[122px] p-5">
                <div className="ui-skeleton h-3 w-20 rounded" />
                <div className="ui-skeleton mt-4 h-7 w-14 rounded" />
              </div>
            ))}
          </StatGrid>
        )
      ) : (
        <>
          <StatGrid>
            <StatTile
              label="隧道服务"
              icon={ShieldCheck}
              value={<span className="text-[22px]">{st.running ? '运行中' : st.enabled ? '未运行' : '已关闭'}</span>}
              tone={st.running ? 'ok' : st.error ? 'error' : 'neutral'}
              hint={st.region ? `中继区域 ${st.region}` : '自动选择最近中继'}
              onClick={() => setView('service')}
            />
            <StatTile label="远程设备" icon={Laptop} value={remotes.length} hint="已保存的对端 token" onClick={() => setView('devices')} />
            <StatTile
              label="在线客户端"
              icon={Users}
              value={online.length}
              tone={relayed.length > 0 ? 'warn' : 'neutral'}
              hint={online.length ? `${online.length - relayed.length} 直连 · ${relayed.length} 中继` : '当前没有入站连接'}
              onClick={() => setView('access')}
            />
            <StatTile
              label="本地转发"
              icon={ArrowLeftRight}
              value={forwards.filter((f) => f.running).length}
              unit={`/ ${forwards.length}`}
              hint={`${forwards.reduce((n, f) => n + (f.active || 0), 0)} 个活动连接`}
              onClick={() => setView('forwards')}
            />
          </StatGrid>

          <Segmented
            value={view}
            onChange={setView}
            options={[
              { value: 'devices', label: '设备', count: remotes.length },
              { value: 'files', label: '文件传输' },
              { value: 'forwards', label: '端口转发', count: forwards.length },
              { value: 'service', label: '本机服务' },
              { value: 'access', label: '访问授权' },
              { value: 'audit', label: '连接审计' },
            ]}
          />

          {ctx && <ViewSwitch view={view} ctx={ctx} active={active} />}
        </>
      )}

      {terminal && <TerminalDialog title={terminal.title} command={terminal.command} onClose={() => setTerminal(null)} />}
    </Page>
  )
}

function ViewSwitch({ view, ctx, active }: { view: RemoteView; ctx: RemoteCtx; active: boolean }): ReactNode {
  switch (view) {
    case 'files':
      return <FilesPanel ctx={ctx} />
    case 'forwards':
      return <ForwardsPanel ctx={ctx} />
    case 'service':
      return <ServicePanel ctx={ctx} />
    case 'access':
      return <AccessPanel ctx={ctx} />
    case 'audit':
      return <AuditPanel active={active} />
    default:
      return <DevicesPanel ctx={ctx} />
  }
}
