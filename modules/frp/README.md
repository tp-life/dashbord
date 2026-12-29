# frp 内网穿透（frp）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`frp` · **分组**：`-` · **同步模块**：`frp`（默认关闭）
- **描述**：frp 服务端与客户端内网穿透管理、本机 frpc 托管与隧道配置

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `frp.host_probe.v1` | 只读巡检穿透组件 | `read` | `compiled_only` | 在已授权的远端连接上采集服务端与客户端状态 |
| `frp.host_component.v1` | 管理穿透组件 | `write` | `compiled_only` | 为主机面板提供组件信息，按确认结果启停或卸载并清理穿透记录 |

### 发出的事件（Emits）
| 事件类型 | 标题 | 说明 |
| --- | --- | --- |
| `frp.changed` | FRP 配置变更 | FRP 服务端、客户端或隧道配置变更时发出的实时刷新通知 |

### 前端能力（Frontend Capabilities）
| 能力 ID | 标题 | 说明 |
| --- | --- | --- |
| `frp.quick_expose.v1` | 一键暴露本机端口到公网 | 打开 FRP 快速暴露弹窗，通过已有 frps 为本机端口创建公网隧道 |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `deploy.host_target.v1` | `deploy` | `backend` | 是 | 无法预检远端目标或 DNS 配置 |
| `deploy.host_job.v1` | `deploy` | `backend` | 是 | 无法提交远端安装任务 |
| `deploy.host_dial.v1` | `deploy` | `backend` | 是 | 无法通过 SSH 管理远端穿透实例 |
| `deploy.ensure_caddy.v1` | `deploy` | `backend` | 是 | 无法自动在远端机器安装或配置 Caddy HTTPS 反向代理 |
| `deploy.upsert_wildcard_dns.v1` | `deploy` | `backend` | 是 | 无法自动写入 Cloudflare 泛解析 DNS 记录 |
| `local.ref_status.v1` | `local` | `backend` | 是 | 无法查询本机托管 frpc 服务的运行状态 |
| `local.control_ref.v1` | `local` | `backend` | 是 | 无法通过本机服务启停或重启本机 frpc 进程 |
| `local.register.v1` | `local` | `backend` | 是 | 本机 frpc 不会自动登记到本机服务列表 |
| `local.unregister.v1` | `local` | `backend` | 是 | 卸载本机 frpc 时无法自动从本机服务列表移除 |
| `deploy.host_lookup.v1` | `deploy` | `backend` | 是 | FRP 节点不显示关联部署机器的名称 |
| `deploy.open_hosts.v1` | `deploy` | `frontend` | 是 | 无法从组网页面直接跳转到部署机器详情或新建机器 |

### 订阅的事件（Subscribes）
- `deploy.host_deleted`

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `capability` | `frp.local` | frp.local | 是 | 服务器模式禁用本机 frpc 进程，仅支持管理远端机器上的 frps/frpc |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/frp/*`, `/api/frps/*`, `/api/hosts/*`（共 44 条）
- **首页块（HomeBlocks）**：`network`
- **主库数据表**：`frp_clients`, `frp_proxies`, `frp_servers`
- **缓存库数据表**：无
<!-- END GENERATED:MODULE_MANIFEST -->
