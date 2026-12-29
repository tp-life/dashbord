/** 项目回收、恢复及永久清理共用的本机引用提示。页面不持有服务标识、账号配置或笔记标题。 */
import { openLink, useFeatures } from './runtime'

/** 引用存在仅代表此设备能解析目标。未核实统计使用空值，不能将未安装模块显示为没有服务。 */
export interface ReferenceImpactData {
  account: 'unlinked' | 'builtin' | 'available' | 'missing' | 'unavailable'
  note: 'unlinked' | 'available' | 'denied' | 'missing' | 'unavailable'
  services: { total: number; running: number; unknown: number; building: number } | null
}

/** 接收 value（可选预检投影）、permanent（是否永久清理）和 disabled（提交中），返回只读提示与管理入口。
 * 旧宿主未提供投影时保留未知提示。仅用户主动点击才离开当前页面，不触发任何服务操作。 */
export function ReferenceImpact({ value, permanent = false, disabled }: {
  value?: ReferenceImpactData
  permanent?: boolean
  disabled: boolean
}) {
  const localEnabled = useFeatures().enabled('local')
  const services = value?.services
  const note = value?.note
  const account = value?.account
  /** 无参数，进入本机模块贡献给项目侧栏的服务页。导航交由宿主处理，无返回值。 */
  const openServices = () => openLink({ module: 'projects', tab: 'local-services' })
  return <div className="space-y-1.5 rounded-lg border border-line p-3">
    <p className="font-medium">本机关联</p>
    {services ? (
      <p>关联 {services.total} 个本机服务，最近采样有 {services.running} 个运行中、{services.unknown} 个状态未知。
        {services.building > 0 && <span className="text-tone-warn">另有 {services.building} 个服务正在重建，可能与运行数重叠。</span>}
      </p>
    ) : <p className="text-tone-warn">暂时无法核实本机服务，请在本机服务模块检查。</p>}
    {localEnabled && (!services || services.total > 0) && (
      <button type="button" className="ui-btn ui-btn-sm" disabled={disabled} onClick={openServices}>
        查看本机服务
      </button>
    )}
    {note && note !== 'unlinked' && (
      <p>{note === 'available' ? '主笔记可访问。' : note === 'denied' ? '当前无权读取主笔记，请检查目录锁定状态。'
        : note === 'missing' ? '本机未找到主笔记，请检查笔记同步和回收站。' : '暂时无法核对主笔记。'}</p>
    )}
    {account && account !== 'unlinked' && (
      <p>{account === 'available' ? '本机已保存关联的 Git 账号，未验证登录状态。' : account === 'builtin' ? '使用本机默认 GitHub 账号，未验证登录状态。'
        : account === 'missing' ? '本机未找到关联的 Git 账号。' : '暂时无法核对关联的 Git 账号。'}</p>
    )}
    <p className="text-muted">{permanent
      ? '清理不会停止或删除本机服务，也不会删除笔记和账号。项目关联将失效。'
      : '保留当前关联，不会启停本机服务。缺失的笔记或账号可在恢复项目后重新关联。'}</p>
  </div>
}
