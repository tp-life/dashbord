import { useCallback, useEffect, useState } from 'react'
import { Loader2, RefreshCw } from 'lucide-react'
import { api } from '../../../api'
import { Notice, Segmented } from '../../../ui/kit'
import { CopyText } from './ConnectGuide'
import { type FrpServer, Modal, serverLabel } from './FrpPages'

export function FrpLogsModal({
  title,
  endpoint,
  onClose,
}: {
  title: React.ReactNode
  endpoint: string
  onClose: () => void
}) {
  const [lines, setLines] = useState('200')
  const [logs, setLogs] = useState('')
  const [source, setSource] = useState('')
  const [loading, setLoading] = useState(true)
  const [err, setErr] = useState('')

  const load = useCallback(async () => {
    setLoading(true)
    setErr('')
    try {
      const r = await api<{ logs: string; source?: string }>(`${endpoint}?lines=${lines}`)
      setLogs(r.logs || '')
      setSource(r.source || '')
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setLoading(false)
    }
  }, [endpoint, lines])

  useEffect(() => {
    load()
  }, [load])

  return (
    <Modal title={title} onClose={onClose} wide>
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <span className="font-mono text-[11.5px] text-muted">{source || endpoint}</span>
        <div className="flex items-center gap-2">
          <select value={lines} onChange={(e) => setLines(e.target.value)} className="ui-select-sm w-auto">
            <option value="100">最近 100 行</option>
            <option value="200">最近 200 行</option>
            <option value="500">最近 500 行</option>
          </select>
          {logs && <CopyText text={logs} label="复制日志" />}
          <button type="button" disabled={loading} onClick={load} className="ui-btn h-7 px-2.5 text-[12px]">
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} /> 刷新
          </button>
        </div>
      </div>
      {err && <Notice tone="error">{err}</Notice>}
      {loading && !logs ? (
        <div className="flex items-center justify-center py-12">
          <Loader2 className="h-5 w-5 animate-spin text-muted" />
        </div>
      ) : (
        <pre className="max-h-[60vh] overflow-auto rounded-lg border border-hairline-soft bg-surface p-3 font-mono text-[11.5px] leading-relaxed text-body">
          {logs || '暂无日志输出'}
        </pre>
      )}
    </Modal>
  )
}

export function ExternalExportModal({ server, onClose }: { server: FrpServer; onClose: () => void }) {
  const [deviceName, setDeviceName] = useState('my-nas')
  const [preset, setPreset] = useState<'ssh' | 'rdp' | 'web'>('ssh')
  const [includeToken, setIncludeToken] = useState(false)
  const [tab, setTab] = useState<'toml' | 'compose'>('toml')
  const [data, setData] = useState<{ frpc_toml: string; docker_compose: string; cli_hint: string } | null>(null)
  const [loading, setLoading] = useState(false)
  const [err, setErr] = useState('')

  const generate = useCallback(async () => {
    setLoading(true)
    setErr('')
    try {
      const r = await api<{ frpc_toml: string; docker_compose: string; cli_hint: string }>(
        `/api/frp/servers/${server.id}/export-external`,
        {
          method: 'POST',
          body: JSON.stringify({
            device_name: deviceName.trim() || 'my-nas',
            preset,
            include_token: includeToken,
          }),
        },
      )
      setData(r)
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setLoading(false)
    }
  }, [server.id, deviceName, preset, includeToken])

  useEffect(() => {
    generate()
  }, [generate])

  const content = tab === 'toml' ? data?.frpc_toml || '' : data?.docker_compose || ''

  return (
    <Modal title={`导出外部设备配置 · ${serverLabel(server)}`} onClose={onClose} wide>
      <div className="space-y-3">
        <p className="text-muted">适用于未纳管 SSH 的 Windows、NAS、群晖或路由器，复制后即可直接连入该 frps。</p>
        <div className="grid gap-3 sm:grid-cols-3">
          <div>
            <label className="mb-1 block text-[12px] font-medium text-ink">设备标识（user 前缀）</label>
            <input value={deviceName} onChange={(e) => setDeviceName(e.target.value)} className="ui-input-sm font-mono" />
          </div>
          <div>
            <label className="mb-1 block text-[12px] font-medium text-ink">示例隧道模板</label>
            <select value={preset} onChange={(e) => setPreset(e.target.value as any)} className="ui-select-sm">
              <option value="ssh">SSH (22 → 6022)</option>
              <option value="rdp">Windows 远程桌面 (3389 → 6389)</option>
              <option value="web">Web 服务 (8080)</option>
            </select>
          </div>
          <div className="flex items-end pb-1">
            <label className="flex items-center gap-2 text-[12px] text-body">
              <input type="checkbox" checked={includeToken} onChange={(e) => setIncludeToken(e.target.checked)} />
              包含真实服务端 Token
            </label>
          </div>
        </div>

        <div className="flex items-center justify-between">
          <Segmented
            value={tab}
            onChange={setTab}
            options={[
              { value: 'toml', label: 'frpc.toml' },
              { value: 'compose', label: 'docker-compose.yml' },
            ]}
          />
          {content && <CopyText text={content} label="复制内容" />}
        </div>

        {err && <Notice tone="error">{err}</Notice>}
        {loading && !data ? (
          <div className="flex items-center justify-center py-8">
            <Loader2 className="h-5 w-5 animate-spin text-muted" />
          </div>
        ) : (
          <>
            <pre className="max-h-72 overflow-auto rounded-lg border border-hairline-soft bg-surface p-3 font-mono text-[11.5px] leading-relaxed text-body">
              {content}
            </pre>
            {data?.cli_hint && (
              <pre className="overflow-auto rounded-lg border border-hairline-soft bg-surface/60 p-2.5 font-mono text-[11px] text-muted">
                {data.cli_hint}
              </pre>
            )}
          </>
        )}
      </div>
    </Modal>
  )
}
