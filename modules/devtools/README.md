# 开发（devtools）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`devtools` · **分组**：`-` · **同步模块**：`devtools`（默认关闭）
- **描述**：HTTP / SSE / WebSocket 接口调试工作台，支持集合、环境变量、Postman/OpenAPI 导入与多端加密同步

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `devtools.collections.v1` | 查询接口调试集合与请求定义目录 | `read` | `public` | 读取已保存的 HTTP/SSE/WebSocket 调试集合与请求元数据（严格脱敏剔除 Auth Secret 与密文环境变量） |

### 发出的事件（Emits）
| 事件类型 | 标题 | 说明 |
| --- | --- | --- |
| `devtools.changed` | 接口调试数据变更 | 集合、目录、请求、环境或变量变更时发出的实时刷新通知 |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `github.restore_legacy_settings.v1` | `github` | `backend` | 是 | 恢复早期混合备份快照时跳过旧版 GitHub 设置迁回 |

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `service` | `proxy` | 出站代理路由 | 是 | 请求勾选走代理时无法解析宿主代理地址，改为直连 |
| `capability` | `net.private` | 内网地址访问 | 是 | 禁止向本机回环及内网私有地址发起 HTTP/WS 调试请求以防 SSRF |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/devtools/*`（共 23 条）
- **首页块（HomeBlocks）**：无
- **主库数据表**：`devtools_http_collections`, `devtools_http_envs`, `devtools_http_folders`, `devtools_http_history`, `devtools_http_requests`, `devtools_http_secrets`, `devtools_http_vars`
- **缓存库数据表**：无
<!-- END GENERATED:MODULE_MANIFEST -->
