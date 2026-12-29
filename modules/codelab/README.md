# codelab（codelab）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`codelab` · **分组**：`learning` · **同步模块**：`codelab`（默认关闭）
- **描述**：开源项目源码导读、AI 架构分析、导读路线与伴读问答

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `codelab.repos.v1` | 查询源码导读仓库与路线进度 | `read` | `public` | 读取正在研读的开源仓库列表、导读路线数量及步骤完成进度（外部插件调用自动隐藏本机绝对路径） |
| `codelab.activity.v1` | 源码导读步骤完成时间 | `read` | `public` | 返回已完成导读步骤的时间戳，供学习模块把读源码的日子计入打卡与热力图 |

### 前端能力（Frontend Capabilities）
| 能力 ID | 标题 | 说明 |
| --- | --- | --- |
| `codelab.add_repo.v1` | 添加源码阅读仓库 | 向源码阅读添加远程仓库并在需要时后台克隆 |
| `codelab.list_repos.v1` | 列出源码阅读仓库 | 返回源码阅读中的仓库列表、阅读进度与下一步导读步骤 |

### 开放前端插槽（Slots）
| 插槽 ID | 类型 | 标题 | 说明 |
| --- | --- | --- | --- |
| `codelab.diagram.renderers` | `panel` | Mermaid 渲染 | 源码架构地图等处的 Mermaid 图（由笔记等模块提供渲染器） |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `notes.create.v1` | `notes` | `backend` | 是 | 禁用将源码导读笔记与 AI 伴读总结一键保存为笔记 |
| `projects.local_refs.v1` | `projects` | `backend` | 是 | 禁用从项目模块直接导入本地仓库目录 |
| `devtools.import_routes.v1` | `devtools` | `frontend` | 是 | 隐藏导入 HTTP 路由入口 |
| `practice.generate_cards.v1` | `practice` | `frontend` | 是 | 隐藏从源码导读内容生成知识卡片入口 |

### 挂载的前端槽位贡献（Contributes）
| 目标插槽 | 贡献 ID | 类型 | 标题 |
| --- | --- | --- | --- |
| `practice.codelab.views` | `codelab.repos` | `panel` | 源码仓库 |
| `practice.codelab.views` | `codelab.recommended` | `panel` | 推荐仓库 |
| `practice.codelab.views` | `codelab.reader` | `panel` | 源码阅读 |

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `service` | `ai` | AI 服务 | 是 | 关闭 AI 仓库架构分析、导读路线生成、伴读问答与测验生成 |
| `capability` | `deploy.fs` | deploy.fs | 是 | 服务端无本机文件访问权限时禁用本地路径导入 |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/codelab/*`（共 40 条）
- **首页块（HomeBlocks）**：`codelab-reading`
- **主库数据表**：`codelab_chat_messages`, `codelab_chat_sessions`, `codelab_files_read`, `codelab_maps`, `codelab_marks`, `codelab_progress`, `codelab_qa`, `codelab_quizzes`, `codelab_repo_local`, `codelab_repos`, `codelab_routes`
- **缓存库数据表**：`codelab_analysis`
<!-- END GENERATED:MODULE_MANIFEST -->
