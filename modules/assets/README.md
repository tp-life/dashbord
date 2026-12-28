# 素材中心（assets）

<!-- BEGIN GENERATED:MODULE_MANIFEST -->
> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。

## 概览
- **模块 ID**：`assets` · **分组**：`knowledge` · **同步模块**：`assets`（默认关闭）
- **描述**：多 OSS 与本机多媒体素材库：图片、视频、音频标签检索、预览与项目素材包

## 对外提供（Provides）
### 后端能力（Broker Capabilities）
| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |
| --- | --- | --- | --- | --- |
| `assets.search.v1` | 检索多媒体素材库 | `read` | `public` | 按关键词、媒体类型（image / video / audio / file）、存储源、标签或素材集检索活跃素材及预览地址（绝不返回对象存储密钥） |
| `assets.collections.v1` | 查询素材集与项目关联包 | `read` | `public` | 读取全部素材集或指定项目（project_id）绑定的多媒体素材包列表 |
| `assets.upload_source.v1` | 读取素材源上传配置 | `read` | `compiled_only` | 返回素材源的对象存储地址与凭据，供笔记图床直接上传（仅限编译期模块） |
| `assets.resolve_upload.v1` | 解析素材源上传路径 | `read` | `compiled_only` | 按素材源或自定义前缀模板（{yyyy}/{mm}/{dd}）生成对象键并校验前缀白名单（仅限编译期模块） |
| `assets.register_upload.v1` | 登记外部模块上传的素材 | `write` | `compiled_only` | 把其他模块写入素材源的对象登记为素材（来源为调用模块，版权为自有；仅限编译期模块） |

### 前端能力（Frontend Capabilities）
| 能力 ID | 标题 | 说明 |
| --- | --- | --- |
| `assets.list_sources.v1` | 查询可用素材存储源 | 返回素材中心的 OSS 与本机存储源列表供笔记图床设置等模块选择 |
| `assets.save_from_collect.v1` | 从收藏条目转存到素材中心 | 弹出转存对话框将收藏中的媒体文件导入指定素材源 |

## 外部依赖（Requires）
### 消费的跨模块能力（Consumes）
| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |
| --- | --- | --- | --- | --- |
| `collect.get_item.v1` | `collect` | `backend` | 是 | 禁用从收藏条目转存到素材中心 |
| `collect.local_file.v1` | `collect` | `backend` | 是 | 转存收藏文件时回退为扫描本地缓存目录 |
| `notes.scan_content.v1` | `notes` | `backend` | 是 | 素材使用追踪不扫描笔记正文引用 |
| `notes.meta.v1` | `notes` | `backend` | 是 | 素材使用追踪不解析引用笔记的标题 |
| `notes.list.v1` | `notes` | `backend` | 是 | 素材使用追踪不枚举活跃笔记 |
| `projects.local_refs.v1` | `projects` | `backend` | 是 | 素材使用追踪不扫描本地项目仓库引用 |

### 挂载的前端槽位贡献（Contributes）
| 目标插槽 | 贡献 ID | 类型 | 标题 |
| --- | --- | --- | --- |
| `projects.detail.panels` | `assets.project-assets` | `panel` | 素材 |
| `notes.editor.slash` | `assets.insert` | `slash-command` | 素材中心 |

### 宿主平台服务依赖（RequiresHost）
| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |
| --- | --- | --- | --- | --- |
| `service` | `ai` | AI 服务 | 是 | 关闭图片与素材 AI 自动打标功能 |
| `capability` | `net.private` | 内网地址访问 | 是 | 从收藏转存远程链接时拦截内网地址以防 SSRF |

## 模块能力面（自动采集）
- **HTTP 路由**：`/api/assets/*`（共 77 条）
- **首页块（HomeBlocks）**：`assets-recent`, `assets-overview`
- **主库数据表**：`asset_collection_items`, `asset_collections`, `asset_ignored_keys`, `asset_item_tags`, `asset_local_bindings`, `asset_local_status`, `asset_markers`, `asset_saved_filters`, `asset_sources`, `asset_tag_groups`, `asset_tags`, `assets`
- **缓存库数据表**：`asset_image_hashes`, `asset_media_cache`
<!-- END GENERATED:MODULE_MANIFEST -->
