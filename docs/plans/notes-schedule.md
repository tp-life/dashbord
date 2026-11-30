# 日程与笔记本

> 状态：已确认 · 2026-11-30

## 1. 目标

1. **日程**：新增「日程」模块，支持单次 / 重复日程、到点提醒、月 / 周 / 列表视图，日程可关联笔记。
2. **笔记本**：新增「笔记」模块，Notion 风格的块编辑器（斜杠菜单、Markdown 快捷输入、待办、表格、代码块），可切换到 Markdown 源码 + 实时预览；页面可嵌套。
3. **发布**：把笔记发布到「远程部署」中的机器，写成 `.md` 或渲染后的独立 `.html`；记住发布目标，之后一键重新发布。
4. **工作台首页**：今日日程 + 一行快速添加（自然语言），快速记一笔，置顶 / 最近笔记。

## 2. 数据（SQLite，`dashbord.db`）

```sql
notes(id, parent_id, title, icon, content /* Markdown */, pinned, sort_order, created_at, updated_at)
note_publish_targets(id, note_id, host_id, remote_path, format /* md|html */, last_published_at, last_error, created_at)
schedule_events(id, title, description, start_at, end_at, all_day, location,
                remind_minutes /* -1 不提醒 */, repeat /* none|daily|weekdays|weekly|monthly|yearly */,
                repeat_until, note_id, reminded_at /* 最近一次已提醒的发生时间 */, created_at, updated_at)
```

- 笔记正文统一存 Markdown 文本：编辑器读写 Markdown，发布时直接写出或经 goldmark 渲染为 HTML。
- 时间按 UTC 存储；重复日程按面板所在机器的本地时区展开。
- 删除笔记时一并删除子页面和发布目标（远端文件不动）；关联它的日程只解除关联。

## 3. 后端

`internal/modules/notes`（模块 ID `notes`）

| 接口 | 说明 |
|---|---|
| `GET /api/notes?q=` | 列表（不含正文），`q` 搜索标题与正文 |
| `POST /api/notes` / `GET·PUT·DELETE /api/notes/{id}` | 增删改查；PUT 支持部分字段（标题、图标、正文、置顶、父页面） |
| `POST /api/notes/{id}/targets` / `DELETE …/targets/{tid}` | 发布目标 |
| `POST /api/notes/{id}/publish` `{target_ids?}` | 发布到全部或指定目标，逐个返回结果 |
| `GET /api/notes/{id}/render` | 渲染后的 HTML（与发布产物一致） |

发布：经 `sshkit` 连接机器，SFTP 写入（`~/` 相对家目录，自动创建目录），只写用户可写路径。每次发布记一条活动。

`internal/modules/schedule`（模块 ID `schedule`）

| 接口 | 说明 |
|---|---|
| `GET /api/schedule/occurrences?from=&to=` | 时间窗内展开后的发生（含重复） |
| `GET /api/schedule/events` / `POST` / `PUT·DELETE /{id}` | 日程本身 |
| `GET /api/schedule/upcoming?days=7` | 首页用：今天起的日程 |

提醒：每 30 秒检查一次；发生时间 − 提前量 落在 (上次检查, 现在] 内就发布 `schedule.reminder` 事件（写入通知中心，前端弹提示并发系统通知）。面板停机不超过 15 分钟的漏提醒会补发，更早的不补。

## 4. 前端

- 模块栏新增「日程」「笔记」两个内置模块（`#schedule/…`、`#notes/<id>`）。
- 笔记编辑器 TipTap（懒加载）：斜杠菜单、选中文字的浮动格式条、待办、表格、代码块、链接；顶栏切换「编辑 / 源码 / 预览」；自动保存（停顿 800ms）。
- 日程：月视图、周视图（按时间轴排列，点空白处新建）、列表视图；新建弹窗支持重复、提醒、关联笔记。
- 快速添加解析中文自然语言：`明天 15:00 周会`、`周五下午3点半 发版 1小时`、`每周一 10点 例会 提前10分钟`，输入时预览解析结果。
- 首页：在告警条下方新增「今日日程」与「笔记」两张面板。

## 第二期：代码高亮、图片上传与图床、主题（2026-11-30）

- **代码高亮**：编辑器用 `@tiptap/extension-code-block-lowlight`（highlight.js 语法，含 dockerfile / nginx / powershell / protobuf），代码块悬停显示语言选择与复制按钮；预览用同一套 lowlight 输出 hljs class；发布的 HTML 由 goldmark-highlighting + chroma 内联样式着色，主题按映射对应（github→github、atom-one-dark→onedark、tokyo-night-dark→tokyonight-night …）。
- **图片上传**：粘贴 / 拖入 / `/上传图片` 均走 `POST /api/notes/assets`（≤20MB，按内容嗅探，仅 PNG/JPEG/GIF/WebP，拒绝 SVG）。文件名为内容 sha256 前 24 位，重复上传不占空间。
  - 本地模式：存 `<DataDir>/notes-assets/`，经 `GET /api/notes/assets/{name}` 读取；发布时把引用的图片一起上传到目标目录的 `assets/`，并把链接改写为相对路径（md / html 都适用）。
  - 图床模式：`internal/objstore` 自带 SigV4 签名（与 AWS 文档示例逐字一致），只用 PUT / DELETE，支持腾讯云 COS、阿里云 OSS、七牛 Kodo、Cloudflare R2、AWS S3、MinIO 及其他 S3 兼容服务；预设负责拼 Endpoint 与 path-style。SecretKey 加密存在 `app_settings`（key `notes`），接口只返回 `has_secret`，表单留空表示不改。「测试上传」会上传探测图片、从访问域名读回并删除。
- **主题**：页面主题 default / github / notion(简约) / serif(书卷) / paper(纸张) / dark(夜间)，代码主题 8 种，宽度 标准 / 加宽。编辑器、预览、发布的 HTML 使用同一套配色（前端 `.note-sheet[data-theme]` CSS 变量，后端 `pageThemes`）。
- 设置入口：笔记侧栏底部「设置」、页面 ⋯ 菜单「主题与图床设置」、⌘K 命令。

## 第三期：单篇笔记密码（2026-11-30）

用户选择：真加密（忘记密码无法找回）、HTML 发布为加密网页且禁止发布 .md、空闲 15 分钟后重新锁定。

- **存储**：正文用 AES-256-GCM 加密，密钥由该笔记的密码经 PBKDF2-SHA256（60 万轮、随机盐）派生，AAD 绑定笔记 ID。`content` 列清空，密文存 `lock_data`；不经过面板主密钥，数据库与密钥文件一起泄漏也只能看到标题。SQLite 开启 `secure_delete`，加密后做一次 WAL checkpoint，旧明文不留在空闲页或 WAL 里。
- **解锁会话**：`POST /notes/{id}/unlock` 返回令牌（浏览器 sessionStorage，按标签页隔离），请求头 `X-Note-Unlock` 携带；服务端内存保存派生密钥，空闲 15 分钟失效，前端同样在 15 分钟无键鼠操作时锁定，活跃时每分钟 `touch` 续期。修改或移除密码会结束该笔记的所有会话。连续输错 5 次起按 30 秒递增暂停尝试。
- **接口**：`lock`、`unlock`、`password`（修改）、`lock/remove`、`relock`、`touch`。未解锁时 GET 不返回正文，写正文 / 渲染 / 发布返回 423；标题、图标、置顶、移动不需要密码。
- **发布**：.md 目标直接报错不写入；HTML 发布为加密页面，正文（含面板本地图片，转成 data URI）用同一密钥加密，读者输入密码后在浏览器解密：有 WebCrypto 时用它，纯 HTTP 页面没有 `crypto.subtle`，改用内置的 PBKDF2-SHA256 + AES-CTR 实现（单独的校验值判断密码），已用 Node 与浏览器验证与 Go 输出一致。
- **未加密的部分**：标题 / 图标 / 层级；编辑器里上传的图片文件本身；加密前已发布到远程的明文文件。
