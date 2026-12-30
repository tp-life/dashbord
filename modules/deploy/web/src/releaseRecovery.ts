/** 本机恢复记录只显示协议内的固定文案。缺失字段代表没有证据，不从原始日志或发布终态猜测结果。 */
const fields = {
  failure: ['失败阶段', {
    artifact: '选择或校验产物', probe: '探测平台', build: '构建', record: '登记发布记录',
    connect: '连接目标', verify: '核对目标', transfer: '传输与解包', config: '写入配置与共享路径',
    hook: '执行钩子', switch: '切换版本', activate: '激活服务', health: '健康检查', caddy: '应用代理配置',
  }],
  files: ['环境与内联文件', { restored: '已恢复', unverified: '恢复待核实' }],
  shared_files: ['显式替换的共享文件', { restored: '已恢复', unverified: '恢复待核实' }],
  shared_directory: ['共享目录重置', { unverified: '请核对目录数据与备份' }],
  proxy: ['代理', {
    restored: '已还原文件，未重载新配置', files_only: '文件已还原，原配置是否生效待核实',
    reloaded: '已还原并重新加载', unverified: '恢复待核实',
  }],
  pointer: ['回滚版本指向', {
    no_previous: '没有可核实的前版', mismatch: '原指向不符，未自动切换', unverified: '待核实', verified: '已核对',
  }],
  activation: ['回滚激活步骤', { completed: '已完成', unverified: '待核实' }],
  health: ['回滚后检查', {
    passed: '探活通过', failed: '探活未通过', disabled: '未配置探活', unverified: '待核实',
    process_running: '进程运行中，未配置探活', process_stopped: '进程已停止，未配置探活',
  }],
  receipt: ['目标补偿步骤回执', { confirmed: '已登记', unverified: '待核实' }],
} as const

/** 各字段有独立状态范围，不能把激活命令已返回误作探活成功。 */
export type ReleaseRecovery = { [K in keyof typeof fields]?: keyof (typeof fields)[K][1] }

/** 接收 raw（未知网络响应），返回固定标签和值的有序列表，无异常。旧记录返回空列表，非法值统一提示核实。 */
export function recoveryRows(raw: unknown): [string, string][] {
  if (raw === undefined || raw === null) return []
  const invalid: [string, string][] = [['恢复记录', '格式无法核实，请检查目标状态']]
  if (typeof raw !== 'object' || Array.isArray(raw)) return invalid
  const record = raw as Record<string, unknown>
  const rows: [string, string][] = []
  for (const [key, [label, values]] of Object.entries(fields)) {
    if (!Object.hasOwn(record, key)) continue
    const code = record[key]
    if (typeof code !== 'string' || !Object.hasOwn(values, code)) return invalid
    rows.push([label, (values as Record<string, string>)[code]])
  }
  return rows.length ? rows : invalid
}
