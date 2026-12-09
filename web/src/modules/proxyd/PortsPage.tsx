import { useEffect, useState } from 'react'
import { Gauge, Network, Share2, Shuffle, Zap } from 'lucide-react'
import { useHostInfo } from '../../shell/features'
import { Btn, Card, Delay, srcLabel, Empty, PageTitle, Row, Toggle, type ActFn, type Overview } from './shared'

/** Entry ports: main mixed port, auto-best port, one-to-one node ports and LAN sharing. */
export function PortsPage({ ov, act, busy }: { ov: Overview; act: ActFn; busy: string }) {
  const [mainPort, setMainPort] = useState(String(ov.mixed_port))
  const [autoPort, setAutoPort] = useState(ov.auto_port ? String(ov.auto_port) : '')
  const [range, setRange] = useState(`${ov.port_range[0]}-${ov.port_range[1]}`)
  useEffect(() => setMainPort(String(ov.mixed_port)), [ov.mixed_port])
  useEffect(() => setAutoPort(ov.auto_port ? String(ov.auto_port) : ''), [ov.auto_port])
  useEffect(() => setRange(`${ov.port_range[0]}-${ov.port_range[1]}`), [ov.port_range[0], ov.port_range[1]])

  const lan = ov.listen !== '127.0.0.1' && ov.listen !== 'localhost' && ov.listen !== '::1'
  const listening = new Set(ov.ports.map((p) => p.port))
  // proxyd runs next to Dashbord: when the panel is opened from another device, name that machine.
  const hostInfo = useHostInfo()
  const remoteView = hostInfo ? !hostInfo.local_client : false
  const host = lan ? (remoteView && hostInfo?.hostname ? `<${hostInfo.hostname} 的 IP>` : '<本机 IP>') : '127.0.0.1'

  return (
    <div className="space-y-5">
      <PageTitle title="代理入口" sub={`所有入口都是 HTTP + SOCKS5 混合端口，监听 ${ov.listen || '127.0.0.1'}`} />

      <Card>
        <div className="divide-y divide-hairline-soft">
          <Row icon={Network} title="主端口" sub="按代理模式（规则 / 全局 / 直连）分流">
            <PortInput value={mainPort} onChange={setMainPort} busy={busy === 'main-port'} dirty={mainPort !== String(ov.mixed_port)} onSave={() => act('main-port', 'POST', '/main-port', { port: Number(mainPort) }, '主端口已更新')} />
          </Row>
          <Row icon={Zap} title="自动选优端口" sub="固定走全部可用节点中延迟最低者；留空关闭">
            <PortInput
              value={autoPort}
              onChange={setAutoPort}
              busy={busy === 'auto-port'}
              dirty={autoPort !== (ov.auto_port ? String(ov.auto_port) : '')}
              placeholder="关闭"
              onSave={() => act('auto-port', 'POST', '/auto-port', { port: Number(autoPort) || 0 }, Number(autoPort) ? '自动选优端口已更新' : '自动选优端口已关闭')}
            />
          </Row>
          <Row icon={Shuffle} title="一对一节点端口" sub="每个可用节点占用区间内一个固定端口">
            <Toggle checked={ov.port_mapping_enabled} busy={busy === 'port-mapping'} onChange={(v) => act('port-mapping', 'POST', '/port-mapping', { enabled: v }, v ? '节点端口映射已开启' : '节点端口映射已关闭')} />
          </Row>
          <Row icon={Gauge} title="端口区间" sub="闭区间，例如 42000-42100">
            <div className="flex items-center gap-1.5">
              <input className="ui-input-sm w-36 font-mono" value={range} onChange={(e) => setRange(e.target.value)} />
              <Btn primary busy={busy === 'port-range'} disabled={range === `${ov.port_range[0]}-${ov.port_range[1]}`} onClick={() => act('port-range', 'POST', '/port-range', { range: range.trim() }, '端口区间已更新')}>
                保存
              </Btn>
            </div>
          </Row>
          <Row icon={Share2} title="局域网共享" sub={lan ? `已监听 ${ov.listen}，局域网设备可直接使用这些端口` : '开启后监听 0.0.0.0，局域网设备可使用代理'}>
            <Toggle checked={lan} busy={busy === 'lan'} onChange={(v) => act('lan', 'POST', '/lan-share', { enabled: v }, v ? '局域网共享已开启' : '局域网共享已关闭')} />
          </Row>
        </div>
      </Card>

      <Card title="节点端口" sub={ov.port_mapping_enabled ? `共 ${ov.port_assignments.length} 个分配，${ov.ports.length} 个正在监听` : '端口映射已关闭，以下为保留的分配快照'}>
        <div className="overflow-x-auto">
          <table className="ui-table">
            <thead>
              <tr>
                <th>端口</th>
                <th>节点</th>
                <th>来源</th>
                <th className="text-right">延迟</th>
              </tr>
            </thead>
            <tbody>
              {ov.port_assignments.map((p) => (
                <tr key={p.port}>
                  <td className="font-mono">
                    <span className={listening.has(p.port) ? 'text-tone-info' : 'text-muted'}>{p.port}</span>
                    {!listening.has(p.port) && <span className="ml-1.5 text-[11px] text-muted-soft">未监听</span>}
                  </td>
                  <td className="max-w-xs truncate text-ink" title={`curl -x http://${host}:${p.port} https://api.ipify.org`}>
                    {p.node}
                  </td>
                  <td className="text-muted">{srcLabel(p.subscription)}</td>
                  <td className="text-right">
                    <Delay n={p} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          {ov.port_assignments.length === 0 && <Empty>暂无端口分配</Empty>}
        </div>
      </Card>
    </div>
  )
}

function PortInput({ value, onChange, onSave, busy, dirty, placeholder }: { value: string; onChange: (v: string) => void; onSave: () => void; busy: boolean; dirty: boolean; placeholder?: string }) {
  return (
    <div className="flex items-center gap-1.5">
      <input className="ui-input-sm w-24 font-mono" value={value} placeholder={placeholder} onChange={(e) => onChange(e.target.value.replace(/\D/g, ''))} />
      <Btn primary busy={busy} disabled={!dirty} onClick={onSave}>
        保存
      </Btn>
    </div>
  )
}
