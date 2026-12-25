# B5：宿主装配方式与双 schema 路径（已完成）

> 服务注册收尾的最后一项（`docs/plans/service-registry-execution.md` Phase 6 · B5）。B5.1 / B5.2 / B5.3 与 `workbench v0.5.2` 发版均已完成并全量验证通过。

## 1. 现状核查（2026-12-24，旗舰 cf81133，内核 v0.5.1）

### 1.1 装配
- `cmd/dashbord/main.go` 共 346 行，手工构造宿主服务：数据目录锁、主密钥、`dashbord.db`、事件总线、特性开关（存放在 `app_settings`）、broker（经 `appRef` 回调判断模块是否启用）、AI、proxyd / Tailscale 集成和连接器管理器、前端插件和 pluginhost、外部连接器、活动流、同步引擎（`internal/syncer`）、moduledata、首页 / 每周回顾 / 热门。
- `internal/apphost.build` 把这些服务通过约 20 个 `With*` 选项交给 `workbench.New`。其中会造成「两套路径」的是：
  - `WithExistingStore`：库由旗舰打开、加锁、校验。这是合理的，旗舰的库早于内核出现。
  - `WithHostSchema`：内核跳过模块自带的 `Migrations()`。
  - `WithHostLifecycle`：模块启停由 main 负责，包括 `bindFeatures`、`featReg.StartEnabled()`，以及 `localMod` / `connectors` / `pluginsMod` / `extConns` / `hub` / `syncMod` 各自的 `Start()`。
  - `WithoutKernelSettings` / `WithoutSync` / `WithoutExtensions`：用旗舰自己的设置、同步引擎和扩展。
- 模块经宿主 store 工厂（`internal/store/module_stores.go` 的 `st.XxxStore()`）构造，不走模块自己的 `New(wb, …)`。工厂额外做的事情有：
  - GitHub：缓存表名 `devtools_github_cache`，令牌从旗舰设置读取。
  - 阅读：`reading_chats` 和 3 张 `video_*` 表名。
  - 书架：删除书时一并删除伴读对话。
  - 部署：项目查询、sudo 密码、托管 SSH 密钥。
  - 笔记：digest 桥（为兼容 R2 线上格式，数据实际在日程的表里）。
  - 项目：Git 账号桥。
  - 各模块：事件发布器。

### 1.2 schema（用临时测试实测）
实测方法：把每个模块的 `Migrations()` 迁移到空库，再与新建的旗舰 schema 28 库逐表比较列、索引和外键。
- **主库业务表完全一致**，只有一处索引名不同：`schedule_todo_subtasks` 上，旗舰叫 `idx_todo_subtasks_todo`，模块叫 `idx_schedule_todo_subtasks_todo`。
- 24 张缓存类表（不含 FTS 影子表）：独立宿主由模块迁移建在主库，旗舰则由 `internal/store/cache.go` 建在 `cache.db`。模块 store 经 `CacheDB()` 读写，内核没有配置缓存库时回落到主库。另有 5 张表两边名字不同，靠上面的工厂覆盖：
  - `github_cache` → `devtools_github_cache`；
  - `rss_video_subtitles` / `rss_video_ai_summaries` / `rss_video_subtitle_translations` → `video_*`；
  - `rss_chats` → `reading_chats`。它在主库，是宿主自有表，按设备保存，不同步。
- 18 个模块的迁移都还停在 v1。`legacy_schema.go`（1529 行）和 `migrate_*_v25–27` 只负责把旧库升级到 28。
- `_module_schema_versions` 基线（`SyncLegacyModuleSchemaBaseline`）给 17 个模块写入 v1，但有两处错误：本机服务写成了 `localsvc`（模块真实 ID 是 `local`），推送 `push` 漏登记。现在迁移被跳过，所以没出问题；一旦打开迁移就会暴露。

### 1.3 真正的问题
1. **改表要改两处，而且没有门禁**：模块以后加 v2 迁移，旗舰因为 `WithHostSchema` 不会执行，必须再到 `legacy_schema.go` 写一遍 DDL 并升 `SchemaVersion`。两边一致只是碰巧，没有任何测试在保证。
2. **缓存表迁移会跑错库**：内核 `MigrateModule` 只对主库执行。哪个模块的 v2 改了缓存表，在旗舰里会改到主库里那张空表。
3. **启动顺序靠手排**：`localMod.Start()` 和 `connectors.Start()` 在 `srv.App()` 之前执行，也就是早于模块注册和迁移。一旦打开模块迁移，`local` 的 v2 迁移会和它的后台任务竞争。

## 2. 目标与非目标
- 目标：
  - 模块表只有一个来源，就是模块自己的 `Migrations()`；旗舰的旧 DDL 冻结，只负责把旧库升到 28。
  - 模块启停交还内核。
  - main.go 读起来是「宿主服务 + 模块清单」两段声明。
- 非目标：
  - 不把旗舰的 store / 同步引擎 / 面板鉴权 / 特性开关存储换成内核默认实现，也不去掉 `WithExistingStore`。这些都涉及用户数据和 R2 线上格式的迁移，换了用户也看不到区别，风险却最高。
  - 不改同步 payload、entityID、首页块 ID。

## 3. 方案（三步，按序做）

### B5.1 schema 单一来源（内核 v0.5.2 小改 + 旗舰）
- **内核**：
  - `module.Migration` 新增可选字段 `CacheUpSQL`。它在 `CacheDB()` 上执行；没配缓存库时就在主库执行，行为和现在相同。版本仍记录在主库的 `_module_schema_versions`，表前缀门禁同样适用。
  - 模块 v1 迁移里的缓存表移到 `CacheUpSQL`。已经执行过 v1 的独立宿主不受影响。
  - 新模块缓存表写进 `CacheUpSQL`，这一条写入内核 README。
- **旗舰**：
  - 去掉 `WithHostSchema`，模块迁移交给内核。
  - 基线修正：`localsvc` 行改名为 `local`，补上 `push`。保留「已有更高版本不覆盖」的语义。
  - schema 29（最后一次改旧 DDL 路径）：日程子任务索引改为模块的名字。
  - 模块 schema 比旗舰新时（`ErrModuleSchemaTooNew`），和整库太新一样以 `datadir.ExitSchemaTooNew` 退出，桌面壳靠这个退出码提示升级。
  - `/api/health` 补充各模块的 schema 版本，便于排查。
- **门禁**：上面的临时比对测试转为常驻测试 `internal/store/module_schema_parity_test.go`，检查三件事：
  - 每个模块 v1 建出的主库表与旗舰一致；
  - 缓存表与 `cache.db` 一致，允许已登记的改名；
  - 宿主自有表名单固定，新增要显式登记。
- **规则**：在 AGENTS.md 增加一条。
  - 模块表的增改只写模块 `Migrations()`，版本从 v2 起；
  - `legacy_schema.go` 和 `SchemaVersion` 只用于宿主自有表；
  - 缓存表写 `CacheUpSQL`。
- **验收**：
  - 新库、v21 / v27 / v28 旧库都能启动，且指纹不变；
  - 给某个模块临时加一条 v2 迁移（只在测试里加），旗舰能执行；降级时按退出码退出；
  - `go test ./...`、e2e 三套全部通过。

### B5.2 生命周期交还内核（去掉 `WithHostLifecycle`）
- 内核本来就会做这些事：把 Lifecycle 模块绑定到它所属的特性（`FeatureOf`，也就是 `FeatureBinder` 指定的父特性），`Run` 时启动已启用的模块，并启动活动流、扩展和同步。
- 旗舰现有的三个特例改成在模块里声明，不再由 main 处理：
  1. 部署跟随「项目」启停，但不按项目开关拦截自己的 API。frp 和本机服务要用这些 API。内核需要新增一个声明：「生命周期跟随父特性，路由不拦截」，例如 `module.FeatureFollower`。
  2. 本机服务需要常驻、早于其他模块启动（连接器的运行探测依赖它）。改为在 `Register` 之后、其他模块启动之前由内核按优先级启动；或者把它的探测改成按需启动，执行时二选一。
  3. 每周回顾的调度器和同步引擎都要在所有模块注册之后启动。内核 `Run` 已经保证这个顺序，旗舰只需删掉手写的调用。
- 要核实：flagship 的插件、外部连接器、连接器管理器、活动流目前都由 main 启动。交给内核后不能重复启动，需要补测试证明「每个模块只启动一次」，并核对开关切换时的启停。
- **验收**：
  - main.go 删掉 `bindFeatures`、`StartEnabled` 和各处 `Start()`；
  - 特性开关来回切换、e2e-shell / registry / managed 全部通过；
  - 桌面画像和服务器画像的冒烟各跑一次。

### B5.3 main.go 声明化（可选，纯重构）
- 新增 `cmd/dashbord/host.go`，集中构造宿主服务（store、总线、特性、broker、AI、集成、插件、连接器、同步、moduledata）。`modules.go` 返回模块清单。main.go 只剩这几步：读配置 → 加锁 → 构造宿主服务 → 列出模块 → `srv.App()` → `Run`，预计 100 行以内。
- 工厂钩子不动。部署、笔记 digest 桥、项目 Git 账号这几处都绑着宿主自有数据或线上格式，单独改成能力的收益很小。
- 缓存表改名二选一（见第 5 节决策 2）。

## 4. 风险
- B5.1 要改迁移的执行时机。迁移从 main 之前挪到 `srv.App()` 里，所以本机服务必须先改成在注册之后才启动，否则会抢跑。因此 B5.1 要先把 `localMod.Start()` 和 `connectors.Start()` 挪到 `srv.App()` 之后，B5.2 再彻底交给内核。
- 内核需要发 v0.5.2：B5.1 用到 `CacheUpSQL`，B5.2 用到「跟随不拦截」。发版照旧要你确认。
- 同步不受影响：表、payload、entityID 都不变。双设备测试和「二次同步 0 字节」照常要跑。

## 5. 需要你决定
1. **范围**：建议做 B5.1 + B5.2。B5.3 是纯重构，可以放到最后再定。
2. **缓存表改名**：建议把 `cache.db` 里改过名的 4 张缓存表改回模块的名字（缓存可以直接重建），删掉 GitHub 和阅读的表名覆盖。`reading_chats` 是主库里按设备保存的对话，改名要做数据迁移，建议保持现状，继续用覆盖。
3. **内核 v0.5.2**：B5.1 和 B5.2 的内核改动合在一起，在 B5.2 完成后一次发版。

## 6. 实施记录（2026-12-24 – 2026-12-25）
- **B5.1（内核 3df2cb4 / 旗舰 c11ed5f）**：内核新增 `module.Migration.CacheUpSQL`；旗舰去掉 `WithHostSchema`，旧 DDL 冻结在 schema 29，修正基线 `local`/`push`，将 `cache.db` 中 4 张改名缓存表（`github_cache`、`rss_video_*`）平滑迁回模块原名（`reading_chats` 保持主库覆盖），补充 `ErrModuleSchemaTooNew` 退出码、`/api/health` 的 `module_schema_versions`、`AGENTS.md` 第 3 条，以及常驻比对/迁移门禁测试。
- **B5.2（内核 1f71021 / 旗舰 604cdca）**：内核新增 `module.Starter`（由 `Lifecycle` 嵌入）与 `module.FeatureFollower`（`LifecycleFeatureID()`），`App.BuildHandler` 按 `LifecycleFeatureOf` 绑定生命周期、`App.Run` 按注册顺序一次性启动常驻 `Starter` 与启用的 `Lifecycle`（同时对 `activity.Hub`、`plugins.Module`、`connectors.Module` 的 `Start()` 做幂等保护）。旗舰去掉 `WithHostLifecycle()`：`deploy.Server` 实现 `FeatureFollower`（跟随 `projects`，路由与能力不拦截，且 `NewServer` 初始化 `inspectEnabled=false`），`weekly.Module` 实现 `Starter`，`localsvc` 与 `connector.Manager` 的 `Start()` 幂等加固，删去 `main.go` 中全部 `bindFeatures` / `StartEnabled` 与 7 处手工 `Start()`。补充 `cmd/dashbord/lifecycle_test.go`。
- **B5.3（旗舰 b3ab6f3）**：拆出 `cmd/dashbord/host.go`（宿主基础设施装配与同步登记）和 `cmd/dashbord/modules.go`（业务模块清单），`cmd/dashbord/main.go` 缩至 80 行；`cmd/dashbord/lifecycle_test.go` 补充桌面/服务器双画像全装配测试。
- **验证**：内核 `go vet ./...`、`go test -race ./...`、内核边界门禁（Blank Host 255.9 KiB < 260 KiB）全绿；旗舰经仓外 `GOWORK` 执行 `go vet ./...`、`go test ./...`（含 `GOWORK=off` 复跑 `devtools` 与 `contracts` 子进程编译测试）、`cmd/dashbord` 等核心包 `-race`、`make check-kernel-boundary`（基线 0）全绿；`e2e-registry` 59/59、`e2e-managed` 23/23、`e2e-shell` 104/104，真实二进制桌面画像与服务器画像冒烟全部通过。
- **内核发版与终验（2026-12-25）**：经确认后合并 `workbench` PR #7（`feat/v0.5.2` → `main` `8b386e1`）、打 tag `v0.5.2` 并创建 Release；旗舰 `go.mod` 钉到 `v0.5.2`，`GOWORK=off` 下 `go vet ./...`、`go test ./...`、`make check-kernel-boundary`、`go build` 及 `e2e-registry` 59/59、`e2e-managed` 23/23、`e2e-shell` 104/104 全部通过。
