# 部署（deploy）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`deploy` · **分组**：`-` · **同步模块**：无（不同步）
- **描述**：部署实例、机器与巡检（在「项目」模块中）

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `deploy.ensure_caddy.v1` | 远端主机自动检测与安装 Caddy | `privileged` | `compiled_only` | 通过托管 SSH 会话在目标主机检测并按需初始化 Caddy 反向代理（仅限编译期受信任模块） |
| `deploy.upsert_wildcard_dns.v1` | 自动配置 Cloudflare 泛解析记录 | `write` | `compiled_only` | 为部署主机或 FRP 穿透节点写入 Cloudflare DNS 解析记录（仅限编译期受信任模块） |
| `deploy.detect_project.v1` | 推断本地目录或单文件构建与部署配置 | `read` | `compiled_only` | 分析本地仓库或构建产物目录的服务类型、框架、默认构建命令与产物映射（仅限编译期项目模块调用） |
| `deploy.host_lookup.v1` | 按 ID 读取机器名称 | `read` | `compiled_only` | 把部署机器 ID 解析为显示名称（笔记发布到远端主机时展示目标） |
| `deploy.host_dial.v1` | 建立到部署机器的 SSH 会话 | `write` | `compiled_only` | 按机器 ID 打开托管 SSH 连接（凭据不出部署模块；仅限编译期受信任模块，调用方负责关闭） |

### 发出的事件（Emits）
| 事件类型 | 标题 | 说明 |
| --- | --- | --- |
| `deploy.host_deleted` | 机器已删除 | 本机删除部署机器后发出（payload: host_id），frp 等据此清理该机器的记录 |
| `node.deployed` | 代理节点部署完成 | 在远端机器完成代理节点安装后发出，供宿主代理模块自动导入节点 |
| `headscale.installed` | Headscale 安装完成 | 在远端机器完成 Headscale 控制面部署后发出，供组网模块记录接入地址 |

### 前端能力（Frontend Capabilities）
| 能力 ID | 标题 | 说明 |
| --- | --- | --- |
| `deploy.pick_path.v1` | 选择本机目录或文件 | 打开服务端文件系统选择器并返回所选路径（用于无桌面原生文件对话框的服务器模式） |
| `deploy.open_service_editor.v1` | 打开新建服务弹窗 | 弹出新建部署服务向导（Docker 镜像、接管已有服务等）并返回创建后的项目 ID |
| `deploy.open_hosts.v1` | 打开部署机器管理 | 跳转到项目 › 机器页面并执行查看、新建或安装 frps/frpc 等请求 |
| `deploy.show_host.v1` | 定位指定部署机器 | 在项目 › 机器中定位目标主机（本机则跳转到本机服务模块） |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `projects.mark_deployable.v1` | `projects` | `frontend` | 是 | 新建部署后不自动标记项目为可部署 |
| `projects.open_local.v1` | `projects` | `frontend` | 是 | 无法从本机部署实例一键打开终端目录 |

### 订阅的事件（Subscribes）
- `projects.deleted`

### 挂载的前端槽位贡献（Contributes）
| 目标插槽 | 贡献 ID | 类型 | 标题 |
| --- | --- | --- | --- |
| `projects.nav.sections` | `deploy.nav` | `panel` | 部署 |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/artifacts/*`, `/api/cloudflare/*`, `/api/dashbord-server/*`, `/api/deploy/*`, `/api/deploy-tasks/*`, `/api/deployments/*`, `/api/frps/*`, `/api/fs/*`, `/api/headscale/*`, `/api/hosts/*`, `/api/init-scripts/*`, `/api/init-tasks/*`, `/api/inspect-all/*`, `/api/overview/*`, `/api/projects/*`, `/api/proxy-node/*`, `/api/recover-stopped/*`, `/api/settings/*`（共 102 条）
- **首页块（HomeBlocks）**：`deploy`
- **主库数据表**：`artifacts`, `deployments`, `host_local_overrides`, `hosts`, `init_scripts`, `releases`
- **缓存库数据表**：无
<!-- END GENERATED:MODULE_MANIFEST -->
