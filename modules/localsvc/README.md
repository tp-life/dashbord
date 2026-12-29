# 本机服务（local）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`local` · **分组**：`-` · **同步模块**：无（不同步）
- **描述**：本机服务与进程管理

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `local.deployment_process.v1` | 托管本机部署进程 | `privileged` | `compiled_only` | 仅供内置部署模块登记、启停、巡检、读取日志和移除本机进程 |
| `local.ref_status.v1` | 查询本机服务状态 | `read` | `compiled_only` | 按类型 / 作用域 / 名称查询服务状态（不必在本机服务列表中） |
| `local.control_ref.v1` | 启停本机服务 | `write` | `compiled_only` | 按类型 / 作用域 / 名称启动、停止或重启服务（调用方只能控制自己管理的服务） |
| `local.register.v1` | 登记本机服务 | `write` | `compiled_only` | 将服务加入本机服务列表（同类型 / 作用域 / 名称已存在时不重复登记） |
| `local.unregister.v1` | 移除本机服务登记 | `write` | `compiled_only` | 从本机服务列表移除指定类型 / 作用域 / 名称的服务 |

### 发出的事件（Emits）
| 事件类型 | 标题 | 说明 |
| --- | --- | --- |
| `local.service.state` | 本机服务状态变化 | 托管的本机服务在两次巡检采样之间状态切换时发出（运行/停止/失败等） |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `frp.quick_expose.v1` | `frp` | `frontend` | 是 | 隐藏本机端口一键通过 FRP 暴露到公网的入口 |
| `projects.list_scripts.v1` | `projects` | `frontend` | 是 | 本机运行弹窗无法读取项目启动脚本列表 |

### 订阅的事件（Subscribes）
- `projects.deleted`

### 挂载的前端槽位贡献（Contributes）
| 目标插槽 | 贡献 ID | 类型 | 标题 |
| --- | --- | --- | --- |
| `projects.nav.sections` | `local.nav` | `panel` | 本机 |

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `capability` | `exec` | 本机命令执行 | 否 | 服务器模式或禁用本机命令执行时无法启动、探测或控制本机服务与进程 |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/local/*`（共 22 条）
- **首页块（HomeBlocks）**：`local`
- **主库数据表**：`local_services`
- **缓存库数据表**：无
<!-- END GENERATED:MODULE_MANIFEST -->
