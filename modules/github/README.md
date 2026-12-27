# GitHub（github）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`github` · **分组**：`-` · **同步模块**：`github`（默认关闭）
- **描述**：Star 管理与 GitHub 动态

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `github.inbox_summary.v1` | 读取 GitHub 动态收件箱快照 | `read` | `public` | 返回已缓存的未读通知、待 Review PR、关注仓库 Issue 与新版本发布动态（绝不暴露 GitHub Token） |
| `github.stars_search.v1` | 检索 GitHub Star 仓库与个人标签备注 | `read` | `public` | 按关键词、编程语言、自定义标签或关注更新状态筛选已缓存的 Star 仓库与个人批注 |
| `github.restore_legacy_settings.v1` | 恢复旧版开发快照中的 GitHub 设置 | `write` | `compiled_only` | GitHub 成为独立同步模块之前，其设置随「开发」快照保存；恢复这类快照时由开发模块转交（仅限编译期模块） |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `codelab.add_repo.v1` | `codelab` | `frontend` | 是 | Star 列表隐藏「加入源码阅读」操作 |
| `projects.import_remote.v1` | `projects` | `frontend` | 是 | Star 列表隐藏「导入为项目」操作 |
| `projects.open_clone_dialog.v1` | `projects` | `frontend` | 是 | 导入项目后不自动弹出本地克隆对话框 |
| `projects.render_readme.v1` | `projects` | `frontend` | 是 | Star 仓库详情降级为纯文本展示 README |

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `service` | `ai` | AI 服务 | 是 | 关闭 Release 更新说明 AI 摘要功能 |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/github/*`（共 17 条）
- **首页块（HomeBlocks）**：`github-inbox`
- **主库数据表**：`github_star_meta`
- **缓存库数据表**：`github_cache`, `github_stars`
<!-- END GENERATED:MODULE_MANIFEST -->
