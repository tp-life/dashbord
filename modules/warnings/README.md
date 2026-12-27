# 自我警示（warnings）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`warnings` · **分组**：`-` · **同步模块**：`warnings`（默认关闭）
- **描述**：首页常驻警示、再犯追踪与场景提醒

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `warnings.get_summary.v1` | 读取自我警示卡片摘要 | `read` | `public` | 供笔记发布与跨模块引用渲染指定警示条目的文本、级别与状态 |
| `warnings.detach_note.v1` | 解绑已永久清理的关联笔记 | `write` | `compiled_only` | 当笔记在本机彻底销毁或同步清除时自动解除自我警示的关联引用 |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `notes.meta.v1` | `notes` | `backend` | 是 | 笔记关闭时保留来自笔记的警示关联状态，不自动判定源笔记已删 |

### 订阅的事件（Subscribes）
- `notes.purged`
- `notes.refs_changed`

### 挂载的前端槽位贡献（Contributes）
| 目标插槽 | 贡献 ID | 类型 | 标题 |
| --- | --- | --- | --- |
| `notes.content.block` | `warnings.note-block` | `block` | 自我警示卡片 |
| `notes.editor.slash` | `warnings.create` | `slash-command` | 警示 |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/warnings/*`（共 7 条）
- **首页块（HomeBlocks）**：`warnings`
- **主库数据表**：`warning_events`, `warning_note_refs`, `warnings`
- **缓存库数据表**：无
<!-- END GENERATED:MODULE_MANIFEST -->
