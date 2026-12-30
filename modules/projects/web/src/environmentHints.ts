/** 工具检查结果属于运行工作台的设备，不能用浏览器平台推断宿主。这里只生成手动核对建议，不执行命令。 */
type Observation = { state: string; reason?: string }

/** 接收 os（string，服务端系统标识），返回宿主名称。旧服务端和未知平台保留通用描述，无异常。 */
export function environmentHost(os?: string): string {
  if (os === 'darwin') return 'macOS'
  if (os === 'linux') return 'Linux'
  return '当前宿主'
}

/** 接收 tool（Observation，工具状态及可选原因）与 os（string，宿主系统标识），返回具体的人工核对步骤。
 * 没有读到版本时区分未发现、跳过执行和查询失败。未知来源不能建议直接执行，避免运行仓库脚本或系统安装器。
 */
export function environmentHint(tool: Observation, os?: string): string {
  if (tool.state === 'ready') return ''
  if (tool.state === 'mismatch') return '已检测到工具。请先对照各清单的版本范围，再决定是否切换版本。'
  if (tool.reason === 'range') return '已检测到工具，但无法自动判断全部版本约束。请核对清单原文。'
  if (tool.reason === 'launcher') return '系统入口可能触发安装提示，已跳过。请核对本机开发工具或 JDK 的实际安装目录。'
  if (tool.reason === 'unverified') return '未执行该入口。请在项目目录外核对程序来源、执行权限和版本管理器配置。'
  if (tool.reason === 'probe') return '已发现工具，但版本查询失败、超时或输出无法识别。请核对程序是否可用。'
  if (tool.state !== 'missing') return '请先核对宿主上的工具来源、版本和 PATH。'
  const path = '工作台进程的 PATH 中未找到此工具。'
  if (os === 'darwin') return path + '从访达启动的应用可能与终端使用不同的 PATH，请核对应用的启动环境。'
  if (os === 'linux') return path + '若工作台由服务启动，请核对服务账户的 PATH 和执行权限。'
  return path + '请核对启动工作台的账户和环境变量。'
}
