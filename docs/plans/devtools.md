# 开发（HTTP 调试 · GitHub 动态）· 设计方案

> 状态：✅ 已完成（2026-12-07）。原讨论稿 2026-12-04。前置：[功能模块开关](module-switch.md)。
> 模块 ID `devtools`，侧栏名「开发」，分组「工作」，默认停用。
> 二级导航：**HTTP 调试 · GitHub 动态 · 设置**。

## 1. 目标

- **HTTP 调试**：一个轻量的 Postman，用来调试本机、局域网和线上的 Go 服务，请求集合可以多端同步。
- **GitHub 动态**：只看**和你有关**的 GitHub 动态（通知、待 review 的 PR、你仓库的 issue、star 项目的新版本），不是生态资讯。

## 2. 决策

| 问题 | 决策 |
|---|---|
| 形态 | 内置模块：需要访问本机 / 局域网，并携带 Cookie / 认证头，插件的网络代理不允许 |
| 位置 | 两个功能放在同一个「开发」模块，工作组，可以单独开关 |
| 敏感字段 | 受 `sync_credentials` 控制，关闭时上传脱敏标记，远端合入时保留本机原值 |
| GitHub 认证 | 复用项目模块的 GitHub 认证（已保存的 Token 或 `gh` 登录） |

---

## 第一部分：HTTP 调试

## 3. 功能

### 3.1 组织结构

集合 → 文件夹（可嵌套）→ 请求。集合可以设置默认请求头和认证，由请求继承。

### 3.2 请求

| 部分 | 内容 |
|---|---|
| 方法与地址 | GET / POST / PUT / PATCH / DELETE / HEAD / OPTIONS；地址支持 `{{变量}}` |
| 查询参数 | 表格编辑，与地址双向同步 |
| 请求头 | 表格编辑，每行可以临时禁用 |
| 请求体 | 无 / JSON（带格式化和校验）/ 表单（urlencoded、multipart，文件字段选本机文件）/ 原始文本 |
| 认证 | 无 / 继承 / Bearer / Basic / API Key（请求头或查询参数） |
| 选项 | 超时、是否跟随重定向、是否校验 TLS 证书、是否走 proxyd 代理 |

### 3.3 环境与变量

- 环境（如「本机」「测试」「生产」）是一组变量，右上角切换。
- 变量优先级：请求 > 集合 > 环境 > 全局。
- 变量可以标记为**敏感**（Token、密码），界面上默认隐藏显示。
- 引用不存在的变量时，地址栏标红提示。

### 3.4 发送与响应

- 由后端发送（`POST /api/devtools/http/send`）：可以访问 `localhost` 和局域网；可选走 proxyd 代理（复用 `ProxyResolver`）。
- 响应：状态码、耗时（DNS / 连接 / TLS / 首字节分解，用 `httptrace`）、大小、响应头、响应体（JSON 格式化并可折叠、HTML 预览、图片预览、原始内容）。
- 响应体超过 10 MB 时截断显示，可以另存为文件。
- 可以「复制为 curl」「复制响应」。

### 3.5 导入导出

- 从 curl 命令导入（解析 `-X`、`-H`、`-d`、`--data-raw`、`-u`、`-F`、`--compressed` 等常用参数）。
- 导出为 curl 命令或 **Go `net/http` 代码**（生成可直接运行的函数，带上下文和错误处理）。
- 集合可以导出 / 导入为 JSON；v2 考虑导入 Postman Collection v2.1 和 `.http` 文件。

### 3.6 历史

最近 200 次请求（请求 + 响应摘要），只保存在本机，可以「另存到集合」。

## 4. 界面

```
┌ 集合 ─────────────┬ 请求 ──────────────────────────────────────────────┐
│ ▾ 用户服务         │ [POST ▾] {{base_url}}/api/login          [发送]    │
│   POST 登录        │ 参数 | 请求头 | 请求体 | 认证 | 选项                 │
│   GET  当前用户    │ { "user": "tp", "password": "{{pwd}}" }             │
│ ▸ 订单服务         ├ 响应  200 OK · 38 ms · 1.2 KB ─────────────────────┤
│ 历史               │ { "token": "eyJ..." }                              │
│                    │ 响应体 | 响应头 | 耗时                               │
└────────────────────┴───────────────── 环境：[本机 ▾] ──────────────────┘
```

- 支持多个标签页同时打开多个请求；未保存的修改显示圆点。
- 快捷键：`Ctrl+Enter` 发送，`Ctrl+S` 保存。

## 5. 数据模型

| 表 | 主要字段 | 同步 |
|---|---|---|
| `devtools_http_collections` | `id`（UUID）、名称、默认请求头、认证（敏感字段单独存）、排序、时间戳 | ✅ |
| `devtools_http_folders` | `id`、`collection_id`、`parent_id`、名称、排序 | ✅ |
| `devtools_http_requests` | `id`、`collection_id`、`folder_id`、名称、方法、地址、参数、请求头、请求体、认证、选项、排序、时间戳 | ✅ |
| `devtools_http_envs` | `id`、名称、排序、时间戳 | ✅ |
| `devtools_http_vars` | `id`、作用域（global / env / collection）、作用域 ID、键、值、`secret` | ✅（`secret` 值受凭据开关控制） |
| `devtools_http_secrets` | 实体 ID + 字段名 → 加密值（用现有的 `crypto` 主密钥加密） | 随所属实体导出，受凭据开关控制 |
| `devtools_http_history` | 请求快照、状态码、耗时、大小、时间 | ❌ 本机记录 |

- 敏感值（敏感变量的值、认证中的 Token / 密码）一律加密存储在 `devtools_http_secrets` 中，主表里不出现明文。
- 表单里的本机文件字段只保存文件名，不保存路径的同步版本：路径存放在本机覆盖字段中，另一台设备上提示重新选择文件。

---

## 第二部分：GitHub 动态

## 6. 内容

| 分组 | 来源（GitHub REST API） | 操作 |
|---|---|---|
| 通知 | `GET /notifications` | 标记已读（写回 GitHub）、打开 |
| 待我 review | 搜索 `is:pr is:open review-requested:@me` | 打开 |
| 我的 PR | 搜索 `is:pr is:open author:@me`，带 CI 状态（复用项目模块的 workflow 查询） | 打开 |
| 我仓库的新 issue | 关注的仓库：`GET /repos/{o}/{r}/issues?since=` | 打开 |
| star 项目的新版本 | `GET /user/starred` + 各仓库 `releases/latest`（只检查你选中的仓库，或者全部 star 中最近活跃的前 N 个） | 打开 release notes；可以用 AI 总结 release notes |

- 认证：把 `internal/modules/projects/github.go` 里的 `githubAuth` / `githubClient` 抽到共享包（例如 `internal/ghkit`），项目和开发模块共用。Token 优先级保持现有逻辑（已保存的 Token / `gh auth token`）。
- 轮询：每 10 分钟一次；通知接口使用 `If-Modified-Since` 和 `X-Poll-Interval`，避免浪费限额。
- 结果缓存在 `cache.db`。
- 「已读」状态以 GitHub 为准（写回 GitHub），本机不额外保存，自然在多台设备之间一致。

## 7. 界面

- 一个收件箱列表：按分组筛选，支持「只看未读」；每条显示仓库、标题、类型图标、更新时间、CI 状态。
- 机器名、仓库名如果对应到项目模块里的项目，可以跳转到项目详情。
- 工作台组件 `github-inbox`（span 4）：未读通知数、待我 review 数，以及最近 5 条。
- 模块 Summary：`3 条未读 · 1 个待 review`。

## 8. 设置与数据

| 内容 | 存储 | 同步 |
|---|---|---|
| 关注的仓库（issue）、是否关注 star 项目的新版本、要关注版本的仓库列表 | `app_settings` 键 `devtools_github` | ✅ |
| 动态数据、ETag / Last-Modified | `cache.db` | ❌ 可再生 |
| GitHub Token | 已存在于 `preferences`（`github`），本模块只读取 | 由 `preferences` 负责 |

---

## 9. 多端同步（AGENTS.md）

**归属：新增独立同步模块 `devtools`。**

1. **Outbox**：集合 / 文件夹 / 请求 / 环境 / 变量的增删改、排序，以及 GitHub 关注设置的保存，都调用 `RecordSyncChange("devtools", ...)`；实体 ID 使用表主键 UUID，GitHub 设置使用固定实体 ID `devtools_github`，与 `ExportAll` 一致。
2. **防回环**：`SyncUpsertDevtools*` / `SyncDeleteDevtools*` 不调用 `RecordSyncChange`；导出剔除历史、本机文件路径、运行态字段，二次同步 0 字节。
3. **跨模块与级联**：文件夹 / 请求引用集合属于模块内部关系，删除集合时由适配器递归删除并为每个子实体发墓碑，不依赖 `ON DELETE CASCADE`；远端同步来的请求所属文件夹尚未到达时，先放在集合根目录，等文件夹到达后归位。
4. **凭据**：
   - `sync_credentials` 打开：敏感值以加密后的形式随实体导出（与其他模块的凭据处理一致）；
   - 关闭：导出时只带 `has_secret: true` 标记（参考 `internal/syncer/adapters/plugins.go` 的 Redacted 做法），远端合入时**保留本机已有的值**，本机没有时显示「需要填写」。
   - 表单文件的本机路径不同步。
5. **离线并发**：请求按字段分组合并（地址 / 方法、请求头、请求体、认证各自比较 HLC），`base.LocalDirty` 时不盲目覆盖；排序冲突时按（`sort`, `id`）确定性排序。
6. **快照 / 备份**：`ExportAll`、`ExportEntity`、`ApplyRemote`、`RestoreSnapshot` 包含文件夹层级和变量，回滚后结构完整。
7. **SSE 与文案**：新增 `devtools.changed` 事件，在 `emitModuleChanged` 中发出；`MODULE_META` 增加「开发：HTTP 请求集合、环境与变量（敏感值受凭据开关控制）、GitHub 关注设置；不含请求历史和 GitHub 动态缓存」。
8. **测试**：`internal/syncer/adapters/devtools_test.go` 双设备模拟，覆盖：
   - 集合 / 文件夹 / 请求双向增删改，删除集合后对端无残留；
   - 凭据开关关闭时不上传敏感值、远端合入保留本机值；
   - 离线两端修改同一请求的不同部分后合并；
   - 子请求先于文件夹到达；
   - 二次同步 0 字节；
   - 快照恢复往返。

## 10. 测试

- curl 解析：常见写法的样例集合。
- Go 代码生成：生成的代码可以通过 `go/format` 和 `go vet`（测试中实际编译）。
- 变量替换：优先级、缺失变量。
- 发送：用 `httptest` 服务器测试重定向、超时、TLS 跳过校验、大响应截断。
- GitHub：用录制的响应样例测试解析和轮询间隔处理。

## 11. 实施步骤

1. **HTTP 调试基础**：集合 / 文件夹 / 请求、发送与响应、历史；`devtools` 同步模块。
2. **环境与变量**：变量替换、敏感值加密与凭据同步规则。
3. **导入导出**：curl 导入、curl / Go 代码导出、集合 JSON。
4. **GitHub 动态**：抽出共享的 GitHub 客户端、收件箱、轮询、工作台组件。
5. **增强**：Postman / `.http` 导入、release notes 的 AI 总结。

## 12. 风险

- **与模块开关的关系**：GitHub 客户端抽成共享包后，项目模块和开发模块各自独立使用，停用任何一个都不影响另一个。
- **GitHub 限额**：遵守 `X-Poll-Interval`、条件请求；star 项目很多时只检查最近活跃的前 N 个。
- **安全**：这个模块能让后端访问任意地址，但只有通过面板认证的请求才能调用，等同于本机运行 curl；不会自动带上面板自己的 Cookie。
