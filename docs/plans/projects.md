# 项目管理

> 状态：第一、二期已实现 · 2026-12-01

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

## 4. 第三期：GitHub Actions（待做）

- 认证：`gh auth token` → 回退 PAT（`app_settings` key `github`，只返回 `has_token`）。
- workflow 列表、运行记录、作业日志、重跑 / 取消、workflow_dispatch；提交列表显示 CI 状态。
- 按 service_type 生成 workflow 模板写入本地仓库（不覆盖、不提交）。
- 运行结束发事件进通知中心，失败进工作台告警。
