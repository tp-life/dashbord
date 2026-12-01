# 项目管理

> 状态：三期均已实现 · 2026-12-01

## 1. 目标

把本地项目纳入面板管理：Git 状态与历史、远端同步、开发计划（进日程）、GitHub Actions；部署是项目的一个方面。

已确认的选择：

- **同一个项目实体**：扩展 `projects` 表，不另建表。`kind = deploy | code`，code 项目只管代码，「远程部署」列表只显示 deploy 项目。
- **开发计划**：任务看板 + 里程碑；带日期的进日程、可提醒；提交信息 `#任务号` 自动关联。
- **GitHub**：优先复用 `gh auth token`，回退到加密保存的 PAT。
- **Git**：只读 + fetch / `pull --ff-only` / push（不强制）；提交、切分支不做。

## 2. 第一期：项目 + Git（已实现）

### 数据

`projects` 新增列：`kind`、`repo_remote`、`github_repo`、`default_branch`、`tags_json`、`note_id`、`archived`、`git_cache_json`。
部署模块的整体更新（`UpdateProject`）不碰这些列；它们只经 `UpdateProjectMeta` / `SetProjectGit` 写入。

### 后端 `internal/modules/projects`

| 接口 | 说明 |
|---|---|
| `GET /api/projects-hub` | 全部项目 + 缓存的 git 状态 |
| `POST /api/projects-hub/scan` `{root, depth}` | 扫描目录下的仓库（跳过隐藏目录、node_modules 等，最多 300 个） |
| `POST /api/projects-hub/import` `{dirs}` | 批量纳入；用部署模块的检测猜 service_type / 构建命令；已存在的只补全仓库信息 |
| `POST /api/projects-hub/refresh` · `/{id}/refresh` | 重新读取状态（单个时也更新远端地址） |
| `PUT /api/projects-hub/{id}/meta` | kind、标签、归档、GitHub 仓库等 |
| `GET /{id}/git/status·log·commits/{sha}·diff·refs` | 状态、提交（含 parents 画图）、提交 diff、工作区 diff、分支/标签 |
| `POST /{id}/git/fetch·pull·push` | 同步执行（3 分钟超时），同时发任务事件进任务托盘 |

- git 通过 CLI 调用：`GIT_TERMINAL_PROMPT=0`、`GIT_OPTIONAL_LOCKS=0`（后台检查不抢 index.lock）、未自定义时 `ssh -o BatchMode=yes`；用 `-c` 覆盖会改变输出格式的用户配置（mnemonicPrefix、noprefix、showSignature 等）。
- 引用 / SHA / 路径都做校验，不能以 `-` 开头，路径不能逃出工作区。
- 每 5 分钟检查一次所有未归档项目（不 fetch）；工作台摘要：项目数、未提交、待推送、落后；未提交超过 3 天或 code 项目仓库不可用时告警。
- 移除项目走部署模块的 `DELETE /api/projects/{id}`（部署项目会连带删除部署记录，界面有提示）。

### 前端 `web/src/modules/projects`

- 侧栏：「全部项目」+ 每个项目（未提交显示圆点、待推送显示数字）；`#projects/<id>`。
- 全部项目：筛选（未提交 / 待推送 / 已配部署 / 已归档）与搜索。
- 详情：概览（最近提交、仓库信息、部署实例）· 提交（分支图、全部分支、提交 diff）· 改动（按冲突 / 已暂存 / 未暂存 / 未跟踪分组，看 diff）· 分支。
- 「启用部署」把 kind 改为 deploy 并跳到「远程部署 · 项目」（`openDeployProject`）。
- ⌘K：导入本地项目、打开项目。

## 3. 第二期：任务 + 里程碑 + 日程（已实现）

### 数据

```sql
project_milestones(id, project_id → projects ON DELETE CASCADE, title, description, due_at, done,
                   remind_minutes, reminded_at, sort_order, created_at, updated_at)
project_tasks(id, project_id → CASCADE, milestone_id → SET NULL, number /* 项目内自增，UNIQUE */, title, description,
              status /* todo|doing|done */, priority /* 0-3 */, due_at, all_day, remind_minutes, reminded_at,
              sort_order, closed_by_commit, created_at, updated_at, done_at)
project_task_commits(task_id → CASCADE, sha, subject, author, at, closes, PRIMARY KEY(task_id, sha))
schedule_events.project_id → projects ON DELETE SET NULL
```

- 任务截止可以是某一天（all_day，存当天本地 0 点）或具体时间；里程碑只有日期。
- 改截止时间或提醒会重新武装提醒；移到「完成」记 done_at，移出则清除。

### 接口

| 接口 | 说明 |
|---|---|
| `GET /api/projects-hub/{id}/plan` | 里程碑 + 任务（含关联提交） |
| `POST /{id}/milestones` · `PUT·DELETE /api/projects-hub/milestones/{mid}` | 里程碑 |
| `POST /{id}/tasks` · `PUT·DELETE /api/projects-hub/tasks/{tid}` | 任务 |
| `POST /{id}/tasks/move` `{status, ids}` | 看板拖动：设置一列的状态与顺序 |

### 与日程的结合

- 日程模块新增 `ExternalSource`（`internal/modules/schedule/external.go`），由项目模块实现：有日期的任务 / 里程碑作为只读发生合并进 `occurrences`，带 `source`、`ref`、`project_name`、`done`。数据不复制到 `schedule_events`。
- 提醒复用日程模块的 30 秒循环和 `DueReminder`，已完成的不提醒；提醒链接 `#projects/<项目>` + ref，点开直接打开任务。
- 日程各视图里项目条目带任务 / 里程碑图标与项目名，完成的划线；点击跳到项目「计划」并打开该任务（`openLink` 带 ref 时广播 `dashbord:open-ref`）。
- 普通日程可选「所属项目」，项目概览的「近期安排」列出未来 14 天的任务、里程碑和关联日程。

### 与 Git 的结合

- 每次读取仓库状态时，若 HEAD 变了，扫描 `旧 HEAD..新 HEAD`（最多 200 个，旧 HEAD 不存在时退回最近 20 个）。
- `#12` 关联任务；`fix/fixes/close/closes/resolve(s)/修复/关闭/解决/完成 #12` 关联并把任务标记为完成，发一条活动。
- 第一次读取只建立基线，早于任务创建时间的提交不会关联，避免旧历史里的 `#n` 误伤新任务。

### 前端

- 项目详情新增「计划」：一行快速添加（复用日程的中文日期解析，只有写了「提前…」才设置提醒）、里程碑卡片（进度条、过期标红）与筛选、三列看板（拖动排序 / 改状态，乐观更新）、任务与里程碑对话框（关联提交列表）。
- 工作台：项目摘要增加过期任务数与按项目的过期告警；「今日日程」自动包含项目条目。

## 4. 第三期：GitHub Actions（已实现）

### 凭据

- 默认用 `gh auth token`（缓存 5 分钟，401 时丢弃缓存），不落库；gh 未登录时用设置里的 PAT。可勾选「即使 gh 已登录也使用这个 Token」。
- PAT 加密存 `app_settings` key `github`；保存前先调用 `GET /user` 验证，验证失败不覆盖旧 Token。接口只返回 `has_token`。
- 没有凭据时 CI 接口返回 428，界面提示 `gh auth login` 或填写 Token；后台不轮询。

### 本地优先

- **远端**：每次刷新和打开 CI 时从 git 配置实时读取：当前分支跟踪的远端 → origin → 其它远端，优先选 GitHub 的那个；`git remote get-url` 已应用 `url.*.insteadOf`，SSH 别名（`Host github-work` → `HostName github.com`）用 `ssh -G` 解析，不发起连接。只有 git 远端都不是 GitHub 时才需要手动填 owner/name。
- **Workflow**：直接解析 `.github/workflows/*.yml`：名称、触发条件、push 分支、cron、作业、`workflow_dispatch` 的 inputs（手动运行表单按 string / choice / boolean 生成）、YAML 错误。不需要 GitHub 登录。GitHub API 只补充“是否已推送 / 是否在 GitHub 停用”，手动运行按文件名调用 dispatch。
- **添加 CI 脚本**：任何本地项目都能添加，模板为 Go / 前端 / Docker（按项目文件识别）+ 通用模板；文件名可改，写入前校验 YAML（必须有 on 和 jobs），已存在需确认覆盖，不提交。

### 接口（`/api/projects-hub/…`）

| 接口 | 说明 |
|---|---|
| `GET github/status` · `PUT github/settings` | 凭据来源、用户名；保存 / 清除 Token |
| `GET {id}/ci/local` | git 远端 + 本地 workflow 解析结果（无需凭据） |
| `GET·PUT {id}/ci/local/{file}` | 查看 / 编辑本地 workflow 文件（保存前校验 YAML，不提交） |
| `GET {id}/ci/workflows` | GitHub 上的 workflow + 本地文件对照（是否含 `workflow_dispatch`、本地新增未推送的文件） |
| `GET {id}/ci/runs?branch=&workflow=&page=` | 运行记录；不带筛选的第一页同时刷新后台缓存 |
| `GET {id}/ci/commits` | 按提交汇总的 CI 状态（提交列表上的图标） |
| `GET {id}/ci/runs/{rid}/jobs` · `GET {id}/ci/jobs/{jid}/log` | 作业与步骤；日志（跟随签名 URL 重定向，只保留最后 2 MB） |
| `POST {id}/ci/runs/{rid}/rerun·rerun-failed·cancel` | 重跑 / 只重跑失败作业 / 取消 |
| `POST {id}/ci/dispatch` `{workflow, ref, inputs}` | 手动触发 workflow_dispatch |
| `GET {id}/ci/templates` · `POST {id}/ci/templates/{tid}` | 模板列表与写入（已存在需 overwrite；可提交编辑后的内容；不提交 git） |

### 后台监视

- 每 20 秒一轮：有运行中的 run 的项目每轮都查，其余每 5 分钟查一次（每次 30 条）。缓存只在内存里，重启后第一次查询只建立基线。
- 之前在运行、现在结束的 run 发 `projects.ci` 事件（通过 / 失败 / 已取消），进通知中心和活动记录，链接 `#projects/<id>` + `run:<id>` 直接展开该运行。
- 工作台：默认分支上每个 workflow 最近一次完成的运行失败时告警，标题显示失败数。

### 模板

- **Go**：`go vet` / `go test`；`v*` 标签时为 linux / darwin × amd64 / arm64 构建（`./cmd/<第一个>` 或根包），用 `gh release create` 发布。
- **前端**：在 package.json 所在目录（根、web、frontend、ui、client、app）按锁文件选择 npm / pnpm / yarn / bun，构建并上传 dist。pnpm 版本取 `packageManager` 字段，没有时用 10。
- **Docker**：buildx 构建 amd64 + arm64，推送到 `ghcr.io/<owner>/<repo>`，用 GHA 缓存。

### 前端

- 项目详情新增「CI」：账号状态与设置、运行记录（全部 / 当前分支，运行中每 15 秒刷新）、展开看作业与步骤、日志弹窗（只看 error 行）、重跑 / 取消、workflow 列表与手动运行、模板生成（可预览编辑）。
- 没有识别出 GitHub 仓库时可手动填写 owner/name。
- 「提交」列表每行显示该提交的 CI 状态，点击在 GitHub 打开。

### 以后可以做

- 部署时直接使用 CI 产物（Release 资产或 Actions artifact）作为构建产物，`source_type='github'`。

## 5. 第四期：命令、打开方式、发布（已实现）

### 命令（项目详情「命令」）
- 自动识别：Makefile 目标、justfile 配方、package.json scripts（根目录及 web / frontend / ui / client / app，按锁文件选包管理器，跳过 pre / post 钩子）、go build / test / vet、cargo build / test / run；另有每个项目的自定义命令（`projects.scripts_json`）。
- 只能运行服务端识别出或用户保存过的命令。用 `bash -lc` 在独立进程组里执行（加载登录 shell 的 PATH，`NO_COLOR=1`），停止时整组 SIGTERM，5 秒后 SIGKILL。同一命令不能同时运行两次。
- 输出每次运行保留最后 1 MB；每个项目在内存里保留最近 10 次完成的运行，重启清空。开始 / 结束进任务托盘，链接 `script:<runId>`。
- 名称像 dev / serve / watch / start 的标为「常驻」。

### 打开方式
- 识别本机的编辑器（VS Code、Cursor、Zed、Sublime、JetBrains、Neovim / Helix 在终端里打开）、终端（xdg-terminal-exec、ghostty、alacritty、kitty、foot、wezterm、gnome-terminal、konsole）和文件管理器（xdg-open / Finder）。
- 程序在 Dashbord 所在机器上启动（独立 session），没有图形会话时不显示。1 秒内退出报错的会提示原因。最近用过的编辑器作为默认按钮。

### 发布
- 读取上一个标签之后的提交，按 Conventional Commits 和中文前缀（新增 / 修复）分组生成更新说明并推荐版本（不兼容 → 主版本，0.x 时升次版本；新功能 → 次版本；其它 → 修订）。
- 提示：未提交的改动、未推送的提交、不在默认分支。
- 在 HEAD 上创建 annotated tag，可选推送这个标签（不推分支、不强制），可选通过 API 创建 GitHub Release（有 tag 触发的 workflow 时默认不勾选，避免重复创建）。部分步骤失败时返回已完成的步骤。
