import { useCallback, useEffect, useRef, useState } from 'react'
import { Terminal as XTerm } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { ExternalLink, Keyboard, Loader2, Maximize2, Minimize2, RefreshCw, ShieldCheck, X } from 'lucide-react'
import { raApi } from './api'
import { authLostEvent, Notice, useShellChrome, wsUrl } from './runtime'
import type { RemoteSession, TerminalPreferences } from './types'

const THEMES = {
  light: {
    background: '#ffffff',
    foreground: '#0f172a',
    cursor: '#3b6cf6',
    selectionBackground: '#3b6cf628',
  },
  dark: {
    background: '#11151e',
    foreground: '#e2e8f0',
    cursor: '#5e89ff',
    selectionBackground: '#5e89ff38',
  },
  nord: {
    background: '#2e3440',
    foreground: '#eceff4',
    cursor: '#88c0d0',
    selectionBackground: '#4c566a88',
  },
  monokai: {
    background: '#1e1f1c',
    foreground: '#f8f8f2',
    cursor: '#a6e22e',
    selectionBackground: '#49483e',
  },
}

interface TerminalPaneProps {
  session: RemoteSession
  prefs: TerminalPreferences
  focused: boolean
  maximized: boolean
  canSplitClose: boolean
  onFocus: () => void
  onToggleMaximize: () => void
  onClosePane: () => void
  onCancelPending?: () => void
  onRetry: () => void
  onSessionUpdate: (s: RemoteSession) => void
  registerSender: (sessionId: string, fn: ((text: string) => void) | null) => void
}

/**
 * 单个终端分屏窗格：
 * - 绑定后端 session.id，通过 POST /attach 下发路径限定 HttpOnly 票据后建立 WebSocket 流
 * - 维护 last_seq 实现刷新与断网后补发有界输出，绝不重放输入命令
 * - Tailscale SSH check 模式展示复核链接并支持取消
 * - 提供移动端辅助按键栏（Ctrl/Alt/Esc/Tab/方向键/粘贴/字号调整）
 */
export function TerminalPane({
  session,
  prefs,
  focused,
  maximized,
  canSplitClose,
  onFocus,
  onToggleMaximize,
  onClosePane,
  onCancelPending,
  onRetry,
  onSessionUpdate,
  registerSender,
}: TerminalPaneProps) {
  const { resolvedTheme } = useShellChrome()
  const containerRef = useRef<HTMLDivElement | null>(null)
  const termRef = useRef<XTerm | null>(null)
  const fitRef = useRef<FitAddon | null>(null)
  const wsRef = useRef<WebSocket | null>(null)
  const lastSeqRef = useRef<number>(0)
  const [connState, setConnState] = useState<'connecting' | 'connected' | 'disconnected' | 'pending_confirm'>(
    session.state === 'pending_confirm' ? 'pending_confirm' : 'connecting',
  )
  const [gapNote, setGapNote] = useState('')
  const [reconnectSeq, setReconnectSeq] = useState(0)
  const [ctrlMod, setCtrlMod] = useState(false)
  const [altMod, setAltMod] = useState(false)
  const ctrlModRef = useRef(false)
  const altModRef = useRef(false)
  ctrlModRef.current = ctrlMod
  altModRef.current = altMod
  const [showTouchBar, setShowTouchBar] = useState(() =>
    typeof window !== 'undefined' && (window.matchMedia?.('(pointer: coarse)').matches || window.innerWidth < 1024),
  )
  const [imeInput, setImeInput] = useState('')
  const [fontOffset, setFontOffset] = useState(0)

  const effectiveTheme =
    prefs.theme === 'auto' ? (resolvedTheme === 'dark' ? THEMES.dark : THEMES.light) : THEMES[prefs.theme] || THEMES.dark

  const sendInput = useCallback((text: string) => {
    const ws = wsRef.current
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ type: 'input', data: text }))
    }
  }, [])

  useEffect(() => {
    registerSender(session.id, sendInput)
    return () => registerSender(session.id, null)
  }, [session.id, sendInput, registerSender])

  // 轮询 pending_confirm / connecting 状态直到可附着或收到 Tailscale SSH check URL
  useEffect(() => {
    if (session.state !== 'connecting' && session.state !== 'pending_confirm') return
    let disposed = false
    let timer: number
    /** 顺序查询本次握手结果，无参数或返回值。网络短暂中断时继续等待，终态和卸载都停止轮询。 */
    const poll = async () => {
      const next = await raApi.getSession(session.id).catch(() => null)
      if (disposed) return
      if (next) {
        onSessionUpdate(next)
        // 从等待进入可附着状态已经会触发一次连接，不能再增加重连序号消费第二张票据。
        if (next.state !== 'connecting' && next.state !== 'pending_confirm') return
      }
      timer = window.setTimeout(poll, 1500)
    }
    timer = window.setTimeout(poll, 1500)
    return () => {
      disposed = true
      window.clearTimeout(timer)
    }
  }, [session.id, session.state, onSessionUpdate])

  const prefsRef = useRef(prefs)
  useEffect(() => {
    prefsRef.current = prefs
  }, [prefs])

  // 面板锁定或注销时立即断开终端流并清空 xterm 屏幕与滚动缓冲（方案 §4.1）。
  useEffect(() => {
    const onAuthLost = () => {
      try {
        wsRef.current?.close()
      } catch {
        // ignore
      }
      wsRef.current = null
      try {
        termRef.current?.clear()
        termRef.current?.reset()
      } catch {
        // ignore
      }
      setConnState('disconnected')
      setGapNote('')
    }
    const evName = authLostEvent()
    window.addEventListener(evName, onAuthLost)
    return () => window.removeEventListener(evName, onAuthLost)
  }, [])

  useEffect(() => {
    if (!termRef.current) return
    termRef.current.options.theme = effectiveTheme
    termRef.current.options.fontSize = Math.max(10, Math.min(24, prefs.fontSize + fontOffset))
    termRef.current.options.lineHeight = prefs.lineHeight
    termRef.current.options.fontFamily = prefs.fontFamily
    termRef.current.options.cursorStyle = prefs.cursorStyle
    termRef.current.options.scrollback = prefs.scrollback
    fitRef.current?.fit()
  }, [effectiveTheme, prefs, fontOffset])

  // 序号与 xterm 屏幕属于同一个会话。只有换会话时才同时销毁，重连只重建传输层。
  useEffect(() => {
    const el = containerRef.current
    if (!el) return
    lastSeqRef.current = 0
    const term = new XTerm({
      cursorBlink: true,
      cursorStyle: prefs.cursorStyle,
      fontSize: Math.max(10, Math.min(24, prefs.fontSize + fontOffset)),
      lineHeight: prefs.lineHeight,
      fontFamily: prefs.fontFamily,
      scrollback: prefs.scrollback,
      theme: effectiveTheme,
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    term.open(el)
    termRef.current = term
    fitRef.current = fit
    return () => {
      term.dispose()
      termRef.current = null
      fitRef.current = null
    }
  }, [session.id])

  useEffect(() => {
    const el = containerRef.current
    if (!el) return
    if (session.state === 'pending_confirm' || session.state === 'connecting') {
      setConnState(session.state === 'pending_confirm' ? 'pending_confirm' : 'connecting')
      return
    }
    if (session.state === 'ended' || session.state === 'failed') {
      setConnState('disconnected')
      return
    }

    let disposed = false
    setConnState('connecting')

    const term = termRef.current
    const fit = fitRef.current
    if (!term || !fit) return
    try {
      fit.fit()
    } catch {
      // ignore
    }

    const syncSize = () => {
      if (disposed || el.clientWidth === 0 || el.clientHeight === 0) return
      try {
        fit.fit()
        const ws = wsRef.current
        if (ws && ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }))
        }
      } catch {
        // ignore
      }
    }

    const ro = new ResizeObserver(syncSize)
    ro.observe(el)

    // 先请求 /attach 获取路径限定单次 HttpOnly Cookie，再直连 /stream WebSocket（URL 绝不携带票据）。
    raApi
      .attachSession(session.id, lastSeqRef.current)
      .then((att) => {
        if (disposed) return
        const ws = new WebSocket(wsUrl(att.stream_path))
        wsRef.current = ws

        ws.onopen = () => {
          if (disposed) return
          setConnState('connected')
          syncSize()
        }
        ws.onmessage = (ev) => {
          if (disposed) return
          try {
            const msg = JSON.parse(ev.data)
            if (msg.type === 'data') {
              if (typeof msg.seq === 'number') {
                if (msg.seq <= lastSeqRef.current) return
                lastSeqRef.current = msg.seq
              }
              term.write(msg.data)
            } else if (msg.type === 'gap') {
              setGapNote(msg.message || '部分较早输出已超出缓冲上限')
            } else if (msg.type === 'exit') {
              setConnState('disconnected')
              term.writeln(`\r\n\x1b[33m[会话已结束: ${msg.reason || 'remote_exit'}]\x1b[0m`)
            }
          } catch {
            term.write(ev.data)
          }
        }
        ws.onclose = (event) => {
          if (disposed) return
          setConnState('disconnected')
          // 服务端在正常关闭帧中附带原因。即使 SSE 慢于 WebSocket，也不能让用户对已退出进程执行续接。
          if (event.reason === 'remote_exit') {
            onSessionUpdate({ ...session, state: 'ended', termination_reason: 'remote_exit' })
          }
        }
      })
      .catch((err: any) => {
        if (disposed) return
        setConnState('disconnected')
        term.writeln(`\r\n\x1b[31m[附着会话失败: ${err.message}]\x1b[0m`)
      })

    const dataDisp = term.onData((d) => {
      let out = d
      if (ctrlModRef.current && d.length === 1) {
        const code = d.toUpperCase().charCodeAt(0) - 64
        if (code >= 1 && code <= 26) out = String.fromCharCode(code)
        setCtrlMod(false)
      } else if (altModRef.current && d.length > 0) {
        out = '\x1b' + d
        setAltMod(false)
      }
      sendInput(out)
    })

    // 客户端可配置保活心跳（方案 §2.3 Q39）
    const keepaliveTimer = window.setInterval(() => {
      const sec = prefsRef.current.keepaliveSeconds ?? 25
      if (sec <= 0) return
      const ws = wsRef.current
      if (ws && ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'heartbeat', seq: lastSeqRef.current }))
      }
    }, Math.max(5, prefsRef.current.keepaliveSeconds || 25) * 1000)
    const selDisp = term.onSelectionChange(() => {
      if (prefsRef.current.copyOnSelect) {
        const s = term.getSelection()
        if (s) navigator.clipboard?.writeText(s).catch(() => {})
      }
    })

    const onContextMenu = (ev: MouseEvent) => {
      if (!prefsRef.current.rightClickPaste) return
      ev.preventDefault()
      navigator.clipboard
        ?.readText()
        .then((txt) => {
          if (txt) sendInput(txt)
        })
        .catch(() => {})
    }
    el.addEventListener('contextmenu', onContextMenu)

    return () => {
      disposed = true
      window.clearInterval(keepaliveTimer)
      ro.disconnect()
      el.removeEventListener('contextmenu', onContextMenu)
      dataDisp.dispose()
      selDisp.dispose()
      if (wsRef.current) {
        wsRef.current.onopen = null
        wsRef.current.onmessage = null
        wsRef.current.onclose = null
        wsRef.current.close()
        wsRef.current = null
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session.id, session.state === 'connecting' || session.state === 'pending_confirm', session.state === 'ended' || session.state === 'failed', reconnectSeq])

  const sendAuxKey = (seq: string) => {
    let out = seq
    if (ctrlMod && seq.length === 1) {
      const code = seq.toUpperCase().charCodeAt(0) - 64
      if (code >= 1 && code <= 26) out = String.fromCharCode(code)
      setCtrlMod(false)
    } else if (altMod) {
      out = '\x1b' + seq
      setAltMod(false)
    }
    sendInput(out)
    termRef.current?.focus()
  }

  return (
    <div
      onMouseDown={onFocus}
      className={`flex h-full min-h-0 flex-col overflow-hidden rounded-lg border ${
        focused ? 'border-primary/70' : 'border-hairline-soft'
      }`}
      style={{ backgroundColor: effectiveTheme.background }}
    >
      {/* 分屏迷你顶栏 */}
      <div className="flex shrink-0 items-center justify-between gap-2 border-b border-hairline-soft bg-surface/85 px-2.5 py-1 text-[11.5px]">
        <div className="flex min-w-0 items-center gap-1.5">
          <span
            className={`h-2 w-2 shrink-0 rounded-full ${
              connState === 'connected' ? 'bg-tone-ok' : connState === 'connecting' || connState === 'pending_confirm' ? 'bg-tone-warn' : 'bg-tone-error'
            }`}
          />
          <span className="truncate font-medium text-ink">{session.title}</span>
          <span className="hidden truncate font-mono text-[11px] text-muted sm:inline">
            {session.username}@{session.route.target_addr}:{session.route.target_port}
          </span>
          {session.use_tmux && (
            <span className="rounded bg-violet-500/15 px-1.5 py-0.5 font-mono text-[10px] text-violet-400">
              tmux:{session.tmux_session || 'auto'}
            </span>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <button
            type="button"
            onClick={() => setShowTouchBar((v) => !v)}
            className={`rounded p-0.5 hover:bg-surface-strong ${showTouchBar ? 'text-primary' : 'text-muted hover:text-ink'}`}
            title={showTouchBar ? '隐藏辅助按键与中文输入栏' : '显示辅助按键与中文输入栏（平板/手机横屏可用）'}
          >
            <Keyboard className="h-3.5 w-3.5" />
          </button>
          {connState === 'disconnected' && session.state !== 'ended' && session.state !== 'failed' && (
            <button
              type="button"
              onClick={() => setReconnectSeq((v) => v + 1)}
              className="inline-flex items-center gap-1 rounded bg-primary px-1.5 py-0.5 text-[11px] text-on-primary"
            >
              <RefreshCw className="h-3 w-3" /> 续接
            </button>
          )}
          <button
            type="button"
            onClick={onToggleMaximize}
            className="rounded p-0.5 text-muted hover:bg-surface-strong hover:text-ink"
            title={maximized ? '恢复分屏' : '最大化当前分屏'}
          >
            {maximized ? <Minimize2 className="h-3.5 w-3.5" /> : <Maximize2 className="h-3.5 w-3.5" />}
          </button>
          {canSplitClose && (
            <button
              type="button"
              onClick={onClosePane}
              className="rounded p-0.5 text-muted hover:bg-surface-strong hover:text-tone-error"
              title="关闭此窗格"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
      </div>

      {(session.state === 'failed' || session.termination_reason === 'remote_exit') && (
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 bg-tone-warn-soft px-3 py-2 text-xs text-tone-warn" role="status">
          <span className="min-w-0 flex-1">
            {session.termination_reason === 'remote_exit'
              ? '远端 Shell 已退出。若刚登录就退出，请检查登录 Shell、启动脚本或 tmux 配置。'
              : session.protocol === 'tailscale_ssh'
                ? 'Tailscale SSH 连接失败，请核对目标是否启用该服务及登录权限。系统远程登录请改选普通 SSH。'
                : 'SSH 连接失败，请核对远端用户名、认证方式和登录权限。'}
          </span>
          <button type="button" className="ui-btn h-7 text-xs" onClick={onRetry}>重新配置连接</button>
        </div>
      )}

      {/* Tailscale SSH check 身份复核引导 */}
      {session.state === 'pending_confirm' && (
        <div className="shrink-0 p-3">
          <Notice tone="info" icon={ShieldCheck}>
            <div className="space-y-2 text-xs">
              <div className="font-medium">目标节点开启了 Tailscale SSH 身份复核（Check Mode）</div>
              <div className="text-muted">请在新标签页完成身份确认，验证通过后终端将自动接入。复核链接仅向当前发起者展示。</div>
              <div className="flex flex-wrap items-center gap-2">
                {session.check_url && (
                  <a
                    href={session.check_url}
                    target="_blank"
                    rel="noreferrer"
                    className="ui-btn ui-btn-primary h-7 text-xs"
                  >
                    <ExternalLink className="h-3.5 w-3.5" /> 前往完成身份复核
                  </a>
                )}
                <button
                  type="button"
                  onClick={onCancelPending || onClosePane}
                  className="ui-btn h-7 text-xs text-tone-error"
                >
                  取消等待并释放连接
                </button>
              </div>
            </div>
          </Notice>
        </div>
      )}

      {gapNote && (
        <div className="flex shrink-0 items-center justify-between bg-tone-warn-soft px-3 py-1 text-[11px] text-tone-warn">
          <span>{gapNote}</span>
          <button type="button" onClick={() => setGapNote('')}>
            ×
          </button>
        </div>
      )}

      {/* xterm 画布 */}
      <div className="relative min-h-0 flex-1 overflow-hidden">
        {session.state === 'connecting' && (
          <div className="absolute inset-0 z-10 flex items-center justify-center gap-2 bg-canvas/60 text-xs text-muted">
            <Loader2 className="h-4 w-4 animate-spin" /> 正在建立 SSH 会话...
          </div>
        )}
        <div ref={containerRef} className="absolute inset-x-2 inset-y-1.5 overflow-hidden" />
      </div>

      {/* 移动端、平板与横屏辅助键盘及中文 IME 输入栏 */}
      {showTouchBar && (
        <div className="flex shrink-0 flex-col gap-1 border-t border-hairline-soft bg-surface/90 px-2 py-1 text-[11px]">
          <div className="flex items-center gap-1 overflow-x-auto">
            <button
              type="button"
              onClick={() => setCtrlMod((v) => !v)}
              className={`rounded px-2 py-1 font-mono ${ctrlMod ? 'bg-primary text-on-primary' : 'bg-surface-sunken text-body'}`}
            >
              Ctrl
            </button>
            <button
              type="button"
              onClick={() => setAltMod((v) => !v)}
              className={`rounded px-2 py-1 font-mono ${altMod ? 'bg-primary text-on-primary' : 'bg-surface-sunken text-body'}`}
            >
              Alt
            </button>
            {[
              ['Esc', '\x1b'],
              ['Tab', '\t'],
              ['↑', '\x1b[A'],
              ['↓', '\x1b[B'],
              ['←', '\x1b[D'],
              ['→', '\x1b[C'],
              ['Ctrl+C', '\x03'],
            ].map(([lbl, seq]) => (
              <button
                key={lbl}
                type="button"
                onClick={() => sendAuxKey(seq)}
                className="rounded bg-surface-sunken px-2 py-1 font-mono text-body active:bg-primary/20"
              >
                {lbl}
              </button>
            ))}
            <button
              type="button"
              onClick={() =>
                navigator.clipboard
                  ?.readText()
                  .then((t) => t && sendInput(t))
                  .catch(() => {})
              }
              className="rounded bg-surface-sunken px-2 py-1 text-body"
            >
              粘贴
            </button>
            <button type="button" onClick={() => setFontOffset((v) => Math.max(-3, v - 1))} className="rounded bg-surface-sunken px-1.5 py-1">
              A-
            </button>
            <button type="button" onClick={() => setFontOffset((v) => Math.min(6, v + 1))} className="rounded bg-surface-sunken px-1.5 py-1">
              A+
            </button>
          </div>
          <div className="flex items-center gap-1">
            <input
              value={imeInput}
              onChange={(e) => setImeInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && imeInput) {
                  e.preventDefault()
                  sendInput(imeInput)
                  setImeInput('')
                }
              }}
              placeholder="中文/输入法辅助输入（回车发送，不自动追加换行）"
              className="ui-input-sm h-6 flex-1 text-[11px]"
            />
            <button
              type="button"
              disabled={!imeInput}
              onClick={() => {
                if (!imeInput) return
                sendInput(imeInput)
                setImeInput('')
              }}
              className="ui-btn h-6 px-2 text-[11px] disabled:opacity-40"
            >
              发送
            </button>
          </div>
        </div>
      )}
    </div>
  )
}
