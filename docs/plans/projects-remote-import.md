# 项目模块 · 远程导入项目（Git URL / GitHub / 自建 Git）

> 状态：方案已确认，待实施 · 2026-12-03  
> 排期：第 2 期

## 1. 目标与已确认决策

解决当前「项目」模块只能扫描本地 `.git` 目录导入的问题，支持直接从 GitHub 和自建 Git（GitLab / Gitea / Forgejo / 任意 Git URL）导入项目：

1. **两种导入落地形态**：
   - **默认：克隆到本地并纳管（Clone & Import）**——选定目标父目录后后台执行 `git clone`，完成后自动识别项目类型并纳管，完整支持 Git 状态/提交/Diff、脚本、本地运行与远程部署。
   - **可选：仅登记远程引用（暂不克隆）**——不下载代码，只登记项目元数据与远端地址（`local_dir = ""`），立即可用项目计划/任务、笔记与 GitHub CI；项目详情页提供显著的「一键克隆到本地」和「绑定已有本地目录」操作（同时顺带改善多端同步后新电脑未克隆项目的体验）。
2. **远程来源与平台对接**：
   - **通用 Git URL**：任意 HTTPS / SSH 仓库地址（天然兼容任何自建 Git、Bitbucket、公司内网 Git）。
   - **平台账号仓库浏览与批量勾选**：支持多账号管理，内置对接 **GitHub**（自动兼容现有 `gh` CLI 与 PAT）、**自建 GitLab**（`/api/v4/projects`）、**自建 Gitea / Forgejo**（`/api/v1/user/repos`），支持搜索仓库、过滤归属组织/可见性并批量勾选导入。
   - 本阶段自建 Git 账号专注「账号管理 + 仓库浏览/批量导入 + 远端链接与克隆鉴权」，CI 面板暂维持仅支持 GitHub Actions。
3. **鉴权、代理与后台克隆体验**：
   - **HTTPS 私有库**：自动沿用所选平台账号 Token，通过临时 `GIT_ASKPASS` 注入，**绝不把明文 Token 写入 `.git/config`**。
   - **SSH 私有库**：默认使用本机 `~/.ssh`，支持选用面板现有的「托管 SSH 密钥库（`store.SSHKey`）」（通过临时权限 0600 密钥文件 + `GIT_SSH_COMMAND` 传入，执行完即销毁）。
   - **代理支持**：提供「经本机代理（proxyd）克隆」开关，自动为 HTTPS 注入 `http.proxy` / `https.proxy`（或为 SSH 配置代理命令）。
   - **后台任务流**：克隆操作作为后台任务执行，实时流式输出 `git clone --progress` 日志（接入任务托盘），支持取消与失败重试。

---

## 2. 数据模型（SQLite，`internal/store/git_accounts.go`）

```sql
CREATE TABLE IF NOT EXISTS git_accounts (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,                        -- 显示名称，如「公司 GitLab」「个人 Gitea」
    provider TEXT NOT NULL,                    -- github | gitlab | gitea
    base_url TEXT NOT NULL,                    -- 如 https://github.com、https://git.example.com
    username TEXT NOT NULL DEFAULT '',         -- 验证后自动回填
    token_enc TEXT NOT NULL DEFAULT '',        -- AES-256-GCM 加密保存的 PAT
    default_protocol TEXT NOT NULL DEFAULT 'https', -- https | ssh
    ssh_key_id TEXT NOT NULL DEFAULT '',       -- 可选关联 ssh_keys.id
    via_proxy INTEGER NOT NULL DEFAULT 0,      -- 该账号克隆默认是否走代理
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);
```

`projects` 表兼容扩展（无需破坏现有结构）：
- 新增可选列 `git_account_id TEXT NOT NULL DEFAULT ''`（记录关联的远程平台账号，便于后续「一键克隆到本地」及 fetch/pull/push 复用凭据）。
- 当 `local_dir == ""` 且 `repo_remote != ""` 时，视为「仅远程引用」项目：`Refresh` 不再把它当作“本地目录缺失”的错误告警，而是展示为正常的未克隆态。

---

## 3. 后端设计（`internal/modules/projects`）

### 3.1 平台客户端抽象（`gitproviders.go`）

定义统一接口 `RemoteProvider`：
```go
type RemoteRepo struct {
    FullName      string    `json:"full_name"`      // owner/repo
    Name          string    `json:"name"`
    Description   string    `json:"description"`
    CloneHTTP     string    `json:"clone_http"`
    CloneSSH      string    `json:"clone_ssh"`
    WebURL        string    `json:"web_url"`
    DefaultBranch string    `json:"default_branch"`
    Private       bool      `json:"private"`
    Archived      bool      `json:"archived"`
    UpdatedAt     time.Time `json:"updated_at"`
    ProjectID     string    `json:"project_id,omitempty"` // 若已纳管则回填本地项目 ID
}
```
内置实现：
- `githubProvider`：复用现有 `gh auth token` / `github_settings` 作为内置默认账号，同时支持额外添加企业版/多账号 GitHub PAT；拉取 `GET /user/repos?sort=updated&per_page=100` 及搜索。
- `gitlabProvider`：对接 `{base_url}/api/v4/user`（校验）与 `{base_url}/api/v4/projects?membership=true&order_by=last_activity_at&search=...`。
- `giteaProvider`（兼容 Forgejo）：对接 `{base_url}/api/v1/user`（校验）与 `{base_url}/api/v1/user/repos` / `/repos/search`。

### 3.2 克隆任务管理器（`clone.go`）

- 克隆任务在后台 goroutine 运行，带取消上下文（`context.CancelFunc`）与内存环形日志缓冲，通过 WebSocket 或 SSE/事件流向前端推送实时输出，同时发 `task.*` 事件到全局任务托盘。
- 安全细节：
  - 目标目录校验：拒绝覆盖非空目录；名称清理防路径穿越。
  - HTTPS 凭据隔离：生成仅当前进程可读的一次性 `GIT_ASKPASS` 脚本（环境变量传凭据、不落明文配置，defer 删除），彻底避免 Token 残留在 `.git/config` 或日志中（日志输出前对 token 做脱敏替换）。
  - SSH 托管密钥：若选用了 `ssh_key_id`，解密写入 0600 临时文件，设置 `GIT_SSH_COMMAND="ssh -i <tmp> -o BatchMode=yes -o StrictHostKeyChecking=accept-new"`，克隆结束立即安全清除。
  - 代理开关：若开启 `via_proxy`，读取 `proxyd` 本地代理端口（HTTP/SOCKS5）注入 `http.proxy` / `https.proxy`（仅作用于本次 clone，不污染全局 git config）。
- 克隆成功后自动调用现有 `Detect(dir)` 推断项目类型/构建命令，写入 `projects` 表并触发一次 `Refresh`。

### 3.3 API 接口（`/api/projects-hub/…`）

| 接口 | 说明 |
|---|---|
| `GET /api/projects-hub/git-accounts` | 列出所有 Git 平台账号（含内置 GitHub 状态，Token 仅返回 `has_token`） |
| `POST /api/projects-hub/git-accounts` / `PUT·DELETE …/{id}` | 新增 / 编辑 / 删除平台账号（保存前自动连通校验） |
| `GET /api/projects-hub/git-accounts/{id}/repos?q=&page=` | 分页/搜索远程平台仓库列表，并标注哪些已纳管 |
| `POST /api/projects-hub/remote/import` | 批量远程导入：`{items: [{name, repo_url, default_branch, github_repo, git_account_id}], mode: "clone"\|"reference", target_root, protocol, ssh_key_id, via_proxy, depth?}` |
| `GET /api/projects-hub/clone-tasks` · `/{tid}` · `POST /{tid}/cancel` | 查询克隆任务状态/日志、取消任务 |
| `POST /api/projects-hub/{id}/clone` | 对「仅远程引用」或目录丢失的项目一键克隆到本地 |
| `POST /api/projects-hub/{id}/bind-local` | 对「仅远程引用」项目绑定一个本机已存在的目录 |

---

## 4. 前端设计（`web/src/modules/projects`）

1. **统一「导入项目」弹窗（改造 `ImportDialog.tsx`）**：
   - 顶部三 Tab 切换：`本地扫描` | `Git URL` | `GitHub / 自建 Git`。
   - **Git URL Tab**：输入仓库地址（自动识别项目名与是否 GitHub）、可选分支/浅克隆（`--depth 1`）、目标父目录（复用 `FolderPickerModal`，记住上次目录）、鉴权选择（本机默认 / 选用已配平台账号 / 托管 SSH 密钥）、经代理开关、「仅登记远程引用（暂不克隆）」勾选框。
   - **GitHub / 自建 Git Tab**：顶部账号选择器 +「管理账号」入口（弹窗管理 GitHub / GitLab / Gitea / Forgejo 账号）；下方搜索框 + 仓库勾选列表（显示私有/语言/最近更新/是否已纳管）+ 协议切换（HTTPS / SSH）+ 统一克隆目录与模式设置。
   - 点击导入后，若是 Clone 模式展示内嵌实时克隆进度列表（也可最小化到任务托盘继续浏览）。
2. **「仅远程引用」项目详情体验（`ProjectDetail.tsx`）**：
   - 概览顶部显示清晰的未克隆提示条：展示远端地址与外部跳转链接，提供「一键克隆到本地」与「绑定本地目录」两个主操作按钮。
   - 侧栏与项目列表不再对未克隆的远程引用项目报红错误，而是展示柔和的云端/远端标记。

---

## 5. 验证清单

- 后端单测：GitHub / GitLab / Gitea Mock API 列表解析与错误处理、`GIT_ASKPASS` Token 脱敏与不落盘检查、本地裸仓库（`file://`）端到端 clone 与仅引用导入、目录冲突与路径穿越校验。
- 前端与集成：`pnpm build` 通过；实测通过 Git URL 克隆、通过 GitHub 账号拉取列表批量导入、「仅登记远程引用 → 一键克隆到本地」完整闭环。
