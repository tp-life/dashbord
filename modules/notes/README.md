# 笔记（notes）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`notes` · **分组**：`knowledge` · **同步模块**：`notes`（默认开启）
- **描述**：树状 Markdown 知识库、双链图谱、Excalidraw/Mermaid 图表、每日闪记、端到端密码锁与历史修订

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `notes.create.v1` | 从 Markdown 或 HTML 新建笔记 | `write` | `public` | 将文章、摘录或外部摘要保存为新笔记（支持服务端 HTML 转 Markdown、父目录加密校验与多端幂等 ID） |
| `notes.append.v1` | 向既有笔记追加段落 | `write` | `public` | 向未加锁且上级目录未加密的目标笔记末尾安全追加 Markdown 或净化后的 HTML 段落（串行防并发覆盖，自动记录修订快照） |
| `notes.append_daily.v1` | 向每日笔记追加闪记或摘录 | `write` | `public` | 按闪记模板将摘抄（Markdown 或 HTML）、来源链接、时间戳与个人批注追加至指定日期的每日笔记，多端离线自动合并至同一篇笔记 |
| `notes.search.v1` | 按标题或标签检索笔记目录 | `read` | `public` | 按关键词、父页面或标签检索活跃笔记元信息（自动过滤回收站，加锁笔记不暴露标签且绝不返回任何笔记正文） |
| `notes.list.v1` | 列出活跃笔记元信息（内部） | `read` | `compiled_only` | 供编译期同进程模块（如日程 AI 记忆、项目文档树）枚举活跃笔记元数据（含 ai_exclude 继承与加锁状态）；include_content 时附带未加锁且未排除 AI 的正文 |
| `notes.get_markdown.v1` | 获取单篇未加锁笔记正文（内部） | `read` | `compiled_only` | 供编译期同进程模块读取未加锁且未开启 AI 排除的笔记正文 |
| `notes.meta.v1` | 按 ID 读取笔记元信息（内部） | `read` | `compiled_only` | 供编译期同进程模块（收藏、预警、行情）解析弱引用的笔记标题、是否存在与关联笔记列表；不含正文 |
| `notes.scan_content.v1` | 扫描含指定标记的笔记正文（内部） | `read` | `compiled_only` | 供编译期同进程模块（如收藏）重建自己在笔记中的引用索引：返回正文包含标记的未加锁笔记 |
| `notes.decrypt_lock.v1` | 用密码解密加锁笔记正文（内部） | `read` | `compiled_only` | 供编译期同进程模块（如日程 AI 记忆）用用户保存的通用解锁密码读取加锁笔记正文；密码错误时返回错误 |

### 发出的事件（Emits）
| 事件类型 | 标题 | 说明 |
| --- | --- | --- |
| `notes.purged` | 笔记已永久删除 | 彻底删除、回收站清理或远端墓碑删除笔记后逐条发出（payload: note_id, from_sync） |
| `notes.refs_changed` | 笔记内嵌引用变化 | 未加锁笔记正文写入（本机或同步）后发出，供收藏 / 预警重建本机内嵌索引（payload: note_id, refs, from_sync） |

### 前端能力（Frontend Capabilities）
| 能力 ID | 标题 | 说明 |
| --- | --- | --- |
| `notes.pick_and_append.v1` | 选择笔记并追加内容 | 弹出笔记选择器（最近/搜索/新建/今日闪记），将 Markdown 追加到目标笔记 |
| `notes.open.v1` | 打开指定笔记 | 跳转到笔记模块并定位到目标笔记 |

### 开放前端插槽（Slots）
| 插槽 ID | 类型 | 标题 | 说明 |
| --- | --- | --- | --- |
| `notes.toolbar.actions` | `action` | 笔记编辑器工具栏操作 | 在当前打开笔记的顶部操作栏注入跨模块或自定义插件动作 |
| `notes.page.menu` | `action` | 笔记更多菜单 | 当前打开笔记「更多」菜单里由其他模块提供的操作（生成知识卡片等） |
| `notes.editor.slash` | `slash-command` | 笔记斜杠命令菜单 | 在编辑器输入 / 时由其他模块提供的插入项（引用文章、AI 摘要等） |
| `notes.content.block` | `block` | 笔记内嵌区块 | 其他模块在笔记正文中渲染的引用块，模块关闭时原样保留 |
| `notes.editor.selection` | `selection-action` | 笔记选区动作 | 选中正文后浮出的跨模块动作 |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `rss.html_to_markdown.v1` | `rss` | `backend` | 是 | 新建笔记传入 HTML 时降级为纯文本保留 |
| `schedule.occurrences.v1` | `schedule` | `backend` | 是 | 笔记内嵌日程卡片不渲染日程列表 |
| `schedule.next_occurrence.v1` | `schedule` | `backend` | 是 | 笔记内嵌日程卡片不显示下次触发时间 |
| `market.note_snapshot.v1` | `market` | `backend` | 是 | 笔记内嵌行情卡片降级为静态占位 |
| `warnings.get_summary.v1` | `warnings` | `backend` | 是 | 笔记内嵌警示卡片降级为静态占位 |
| `collect.get_card.v1` | `collect` | `backend` | 是 | 笔记内嵌收藏卡片降级为静态占位 |
| `assets.upload_source.v1` | `assets` | `backend` | 是 | 禁用素材中心图床上传 |
| `assets.resolve_upload.v1` | `assets` | `backend` | 是 | 禁用素材中心图床路径解析 |
| `assets.register_upload.v1` | `assets` | `backend` | 是 | 上传附件不自动登记到素材中心 |
| `deploy.host_lookup.v1` | `deploy` | `backend` | 是 | 发布目标不校验或解析部署主机名称 |
| `deploy.host_dial.v1` | `deploy` | `backend` | 是 | 禁用 SSH/SFTP 一键发布静态站点到远程主机 |
| `assets.list_sources.v1` | `assets` | `frontend` | 是 | 设置页隐藏素材中心图床选择项 |
| `schedule.get_event.v1` | `schedule` | `frontend` | 是 | 内嵌日程引用不显示事件详情 |
| `schedule.upcoming.v1` | `schedule` | `frontend` | 是 | 内嵌日程选择器不可用 |
| `schedule.quick_create_event.v1` | `schedule` | `frontend` | 是 | 隐藏选中文本快速创建日程入口 |
| `schedule.open_event_editor.v1` | `schedule` | `frontend` | 是 | 隐藏内嵌日程编辑弹窗入口 |

### 挂载的前端槽位贡献（Contributes）
| 目标插槽 | 贡献 ID | 类型 | 标题 |
| --- | --- | --- | --- |
| `codelab.diagram.renderers` | `notes.mermaid` | `panel` | Mermaid 图 |

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `service` | `ai` | AI 服务 | 是 | 关闭 AI 图表生成功能 |
| `service` | `objstore` | S3 对象存储 | 是 | 禁用外部 S3 兼容对象存储图床，仅使用本地附件存储 |
| `capability` | `net.private` | 内网地址访问 | 是 | 导入或抓取外部链接时拦截内网地址以防 SSRF |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/notes/*`（共 51 条）
- **首页块（HomeBlocks）**：`notes`
- **主库数据表**：`notes_diagrams`, `notes_links`, `notes_pages`, `notes_publish_targets`, `notes_revisions`, `notes_sealed_assets`
- **缓存库数据表**：无
<!-- END GENERATED:MODULE_MANIFEST -->
