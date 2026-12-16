import { useState } from 'react'
import { Loader2, Plug, Send, Square, Unplug } from 'lucide-react'
import { SettingRow, Switch } from '../../ui/forms'
import { RowMenu, Segmented } from '../../ui/kit'
import type { DevtoolsRequest } from './api'
import { NameDialog } from './dialogs'
import { sessions, type Tab } from './sessions'
import { AuthEditor, KVTable } from './shared'

const METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS']
type Pane = 'params' | 'headers' | 'body' | 'auth' | 'options'

/** Address bar and request settings, shared by HTTP and WebSocket requests. */
export function RequestEditor({ tab, onSend }: { tab: Tab; onSend: () => void }) {
  const { req } = tab
  const ws = req.kind === 'ws'
  const [pane, setPane] = useState<Pane>('params')
  const [closeDialog, setCloseDialog] = useState(false)
  const set = (p: Partial<DevtoolsRequest>) => sessions.edit(tab.key, { ...req, ...p })
  const option = (p: Partial<DevtoolsRequest['options']>) => set({ options: { ...req.options, ...p } })
  const on = (n: { enabled: boolean }[]) => {
    const c = n.filter((x) => x.enabled).length
    return c ? ` (${c})` : ''
  }
  const panes: [Pane, string][] = [
    ['params', `参数${on(req.params)}`],
    ['headers', `请求头${on(req.headers)}`],
    ...(ws ? [] : ([['body', `请求体${req.body.mode === 'none' ? '' : ' •'}`]] as [Pane, string][])),
    ['auth', `认证${req.auth.type === 'none' ? '' : ' •'}`],
    ['options', '选项'],
  ]
  const current = ws && pane === 'body' ? 'params' : pane
  const methods = METHODS.includes(req.method) ? METHODS : [req.method, ...METHODS]

  return (
    <>
      <div className="flex flex-wrap gap-2 sm:flex-nowrap">
        {!ws && (
          <select aria-label="请求方法" value={req.method} onChange={(e) => set({ method: e.target.value })} className="ui-select w-24 shrink-0 font-mono font-semibold text-primary-ink sm:w-28">
            {methods.map((m) => (
              <option key={m}>{m}</option>
            ))}
          </select>
        )}
        <input
          aria-label="地址"
          value={req.url}
          onChange={(e) => set({ url: e.target.value })}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && !e.ctrlKey && !e.metaKey && !e.nativeEvent.isComposing) onSend()
          }}
          placeholder={ws ? 'wss://example.com/socket 或 {{ws_url}}/chat' : 'http://127.0.0.1:8080/api/health 或 {{base_url}}/users'}
          spellCheck={false}
          className="ui-input min-w-[160px] flex-1 font-mono"
        />
        {ws ? (
          tab.ws.state === 'open' || tab.ws.state === 'closing' ? (
            <div className="flex shrink-0 items-center gap-1">
              <button type="button" onClick={() => sessions.disconnect(tab.key)} className="ui-btn ui-btn-lg">
                <Unplug className="h-3.5 w-3.5" /> 断开
              </button>
              <RowMenu
                label="断开选项"
                items={[
                  { label: '指定关闭码断开…', onClick: () => setCloseDialog(true) },
                  { label: '强制断开', onClick: () => sessions.stop(tab.key) },
                ]}
              />
            </div>
          ) : tab.ws.state === 'connecting' ? (
            <button type="button" onClick={() => sessions.stop(tab.key)} className="ui-btn ui-btn-lg shrink-0">
              <Loader2 className="h-3.5 w-3.5 animate-spin" /> 取消连接
            </button>
          ) : (
            <button type="button" onClick={onSend} className="ui-btn ui-btn-primary ui-btn-lg shrink-0">
              <Plug className="h-3.5 w-3.5" /> 连接
            </button>
          )
        ) : tab.sending ? (
          <button type="button" onClick={() => sessions.stop(tab.key)} className="ui-btn ui-btn-lg shrink-0">
            <Square className="h-3.5 w-3.5" /> {tab.resp?.stream ? '停止' : '取消'}
          </button>
        ) : (
          <button type="button" onClick={onSend} className="ui-btn ui-btn-primary ui-btn-lg shrink-0">
            <Send className="h-3.5 w-3.5" /> 发送
          </button>
        )}
      </div>

      <section className="ui-card shrink-0 overflow-hidden">
        <div className="ui-tab-bar overflow-x-auto">
          {panes.map(([id, label]) => (
            <button key={id} type="button" data-active={current === id} onClick={() => setPane(id)} className="ui-tab shrink-0">
              {label}
            </button>
          ))}
        </div>
        <div className="p-3 text-[13px] sm:p-4">
          {current === 'params' && <KVTable rows={req.params} onChange={(params) => set({ params })} />}
          {current === 'headers' && <KVTable rows={req.headers} onChange={(headers) => set({ headers })} />}
          {current === 'body' && (
            <div className="space-y-3">
              <div className="max-w-full overflow-x-auto">
                <Segmented
                  value={req.body.mode}
                  onChange={(mode) => set({ body: { ...req.body, mode } })}
                  options={[
                    { value: 'none', label: '无' },
                    { value: 'json', label: 'JSON' },
                    { value: 'raw', label: '文本' },
                    { value: 'urlencoded', label: 'URL 编码表单' },
                    { value: 'multipart', label: 'Multipart 表单' },
                  ]}
                />
              </div>
              {(req.body.mode === 'json' || req.body.mode === 'raw') && (
                <textarea
                  aria-label="请求体"
                  rows={8}
                  spellCheck={false}
                  value={req.body.raw || ''}
                  onChange={(e) => set({ body: { ...req.body, raw: e.target.value } })}
                  placeholder={req.body.mode === 'json' ? '{\n  "key": "value"\n}' : ''}
                  className="ui-textarea font-mono text-[13px]"
                />
              )}
              {(req.body.mode === 'urlencoded' || req.body.mode === 'multipart') && <KVTable rows={req.body.form || []} onChange={(form) => set({ body: { ...req.body, form } })} />}
            </div>
          )}
          {current === 'auth' && <AuthEditor auth={req.auth} onChange={(auth) => set({ auth })} stored={!!tab.base?.auth.has_secret} inherit />}
          {current === 'options' && (
            <div className="max-w-lg divide-y divide-hairline-soft">
              <SettingRow title={ws ? '握手超时（秒）' : '超时（秒）'} description={ws ? undefined : '流式响应只计算到收到响应头为止。'}>
                <input
                  type="number"
                  aria-label="超时秒数"
                  min={1}
                  max={120}
                  value={req.options.timeout_sec}
                  onChange={(e) => option({ timeout_sec: Number(e.target.value) })}
                  className="ui-input ui-input-sm w-20 text-center font-mono"
                />
              </SettingRow>
              {ws && req.ws && (
                <>
                  <SettingRow title="子协议" description="多个用逗号分隔，按顺序提供给服务器选择。">
                    <input
                      aria-label="子协议"
                      defaultValue={req.ws.subprotocols.join(', ')}
                      key={tab.base?.id || tab.key}
                      onChange={(e) => set({ ws: { ...req.ws!, subprotocols: e.target.value.split(',').map((x) => x.trim()).filter(Boolean) } })}
                      placeholder="graphql-ws"
                      className="ui-input ui-input-sm w-48 font-mono"
                    />
                  </SettingRow>
                  <SettingRow title="自动发送 Ping（秒）" description="填 0 表示不发送。">
                    <input
                      type="number"
                      aria-label="自动 Ping 间隔"
                      min={0}
                      max={3600}
                      value={req.ws.ping_sec}
                      onChange={(e) => set({ ws: { ...req.ws!, ping_sec: Math.max(0, Math.floor(Number(e.target.value)) || 0) } })}
                      className="ui-input ui-input-sm w-20 text-center font-mono"
                    />
                  </SettingRow>
                </>
              )}
              {!ws && (
                <SettingRow title="跟随重定向">
                  <Switch label="跟随重定向" checked={req.options.follow_redirects} onChange={(v) => option({ follow_redirects: v })} />
                </SettingRow>
              )}
              <SettingRow title="跳过 TLS 证书校验" description="仅用于调试自签名证书。">
                <Switch label="跳过 TLS 证书校验" checked={req.options.insecure_tls} onChange={(v) => option({ insecure_tls: v })} />
              </SettingRow>
              <SettingRow title="通过 proxyd 代理发送">
                <Switch label="通过 proxyd 代理发送" checked={req.options.use_proxy} onChange={(v) => option({ use_proxy: v })} />
              </SettingRow>
            </div>
          )}
        </div>
      </section>
      {closeDialog && (
        <NameDialog
          title="断开连接"
          label="关闭码与原因"
          description="关闭码可用 1000 或 3000–4999，后面可加空格和原因，例如：4001 登录过期"
          initial="1000"
          action="断开"
          onClose={() => setCloseDialog(false)}
          onSubmit={async (text) => {
            const [, code, reason] = text.match(/^(\d+)\s*(.*)$/) || []
            if (!code) throw new Error('请以数字关闭码开头')
            sessions.disconnect(tab.key, Number(code), reason)
          }}
        />
      )}
    </>
  )
}
