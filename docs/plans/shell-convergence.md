# 旗舰前端壳层与内核 ShellApp 收敛（内核 v0.4）

> 状态：**已确认**（2026-12-22，决策见 §9）。
> 前置：`flagship-on-workbench-app.md`（M0–M6）与 `module-data-unify.md`（U0–U6）已完成。旗舰后端运行在 `workbench.App` 上，前端用内核包 v0.3.1。
> 分支：旗舰在 `feat/host-framework-plan` 之后另开 `feat/shell-convergence`；内核从 `main` 拉 `feat/v0.4-shell`。合入 main 的约束不变：等全部完善、用户确认后再合。

## 0. 结论先行

- **问题**：后端已经只有一套（`workbench.App`），前端仍有两套壳层，模块前端因此每个都写了两条路径。
  - 旗舰壳层：`web/src/{App.tsx, shell/, workbench/, components/, mobile/}`，约 2.6 万行。
  - 内核壳层：`@workbench/shell` 的 `ShellApp.tsx`（2296 行，`ShellInner` 一个组件包办）。
  - 16 个模块各有一个 `runtime.tsx`（共 6627 行）：「宿主注入」与「回落到 `WorkbenchModuleContext`」各写一遍。旗舰再用 `web/src/shell/*Host/`（2854 行）把自己的 `useShell`、`Dialog`、`ShellLayout` 等逐个注入进去。
  - 两套壳层下的服务都各写了一份，且已分叉：broker、hostUI、SlotHost、CapabilityBusPanel、SyncSettings、APITokens（逐对 diff，改动行占 60%–90%）。
- **方向（方案 A）**：把旗舰壳层提升为内核壳层，不反过来扩写内核 `ShellInner`。
  - 旗舰壳层是实际在用、经过打磨的那套：窄屏和手机布局、二级侧栏、侧栏分组和排序、首页拖拽、媒体坞、通知中心、设置中心框架都在这里。
  - 内核 `ShellApp` 只有两个使用方，都是我们自己的示例（`starter-app`、`schedule-workbench`），v0.4 直接删除。
- **删除 `#m/` 独立移动壳**（用户决策）。主壳层的响应式布局（< 768px 收起 Rail、底部导航、全宽内容）在手机上已经够用，不需要第二套移动端页面。
  - 删除 `web/src/mobile/`（2418 行），以及 notes 模块里的 `isMobileHash`/`mobileHref` 分支。
  - 旧链接 `#m/...` 一律重定向到主壳层的对应页面（§6 C1）。
  - Web Push 客户端不属于移动壳（schedule 设置页在用），保留并迁出。
- **收敛后的形态**：
  - `@workbench/ui` 提供组件和设计令牌。
  - `@workbench/shell` 提供壳层服务、`WorkbenchShell` 布局（含响应式手机布局）、设置中心框架和媒体服务。
  - 旗舰前端只剩一份装配文件，加上旗舰专有部分：SSH 终端坞、机器抽屉、桌面桥、PWA 注册、Git/SSH/Cloudflare 设置页、旗舰本地模块、跨模块集成接线。
  - 模块只认 `ctx`（SDK 契约 v2），`runtime.tsx` 的双路径和 `*Host` 注入整体删除。
- **不变的东西**：
  - 所有 `/api/*` 后端接口、主壳层 hash 路由形状（`#<module>/<tab>?ref=`、`#settings/<tab>`）、首页块 ID。
  - localStorage 键、Web Lock 名和窗口事件名：旗舰继续用 `keyPrefix: 'dashbord'`。
  - 同步数据面完全不受影响（§7）。
- **版本**：
  - C4 结束后发布 v0.4.0-alpha：模块契约 v2，内核壳层仍是旧的，作为可停的点。
  - C8 发布 v0.4.0：破坏性版本。`createWorkbenchApp` 的选项、`WorkbenchModuleUI`/`WorkbenchModuleContext` 都会扩充，`ShellApp` 会被删除。
  - Go 侧预计没有改动，仍为 v0.3.x。

## 1. 现状盘点（2026-12-22，行数为 `.ts/.tsx` 合计）

| 位置 | 行数 | 内容 |
| --- | ---: | --- |
| 旗舰 `web/src/App.tsx` + `main.tsx` | 1077 | 鉴权/锁屏、Toast、确认框、模块切换与懒挂载、各类坞、`#m` 分流、设置/连接器弹窗、⌘K、通知中心 |
| 旗舰 `web/src/shell/`（不含 `*Host`） | 7273 | `Layout`（Rail、二级侧栏 portal、紧凑/手机布局）、`context`（`ShellApi`）、`live`（SSE、`openLink`、跨模块事件）、`hash`、`features`、`broker`、`hostUI`、`audio`/`video`/`later`/`mediaBus`、`CommandPalette`、`sidebarOrder`、`RailMorePopover`、`pwa`、`desktop`、`DesktopBridge`、`workbenchContext`（schedule 的 ctx 桥） |
| 旗舰 `web/src/shell/*Host/` | 2854 | 向 15 个模块的 `runtime.tsx` 注入宿主服务和 UI 组件；`notesHost` 另含 5 类跨模块引用卡（market/collect/warnings/article/plugin） |
| 旗舰 `web/src/workbench/` | 4443 | 首页（`HomeModule`、`homeRegistry`、各首页小组件、通知中心、TaskTray） |
| 旗舰 `web/src/components/` | 11307 | 设置中心（`PanelSettingsModal` + 12 个页签面板）、`SyncSettingsPanel`、各类坞、`HostDrawer`、连接器弹窗、`SlotHost`、`CapabilityBusPanel` 等 |
| 旗舰 `web/src/mobile/` | 2418 | `#m/...` 独立移动壳：速记、笔记列表/编辑、议程、阅读/文章、离线发件箱、Web Push 客户端。**C1 删除**（Push 客户端迁出） |
| 旗舰 `web/src/modules/` | 8407 | 尚未拆出的旗舰本地模块：proxyd、tailscale（组网）、ai |
| 模块 `modules/*/web/src/runtime.tsx` | 6627 | 16 个宿主缝，各自定义 `XxxHostRuntime` 并带回落实现 |
| 内核 `@workbench/shell` | 13260 | 其中 `ShellApp` 2296、插件运行时 `plugins/` 6851，另有 broker、hostUI、media、SyncSettingsPane、AISettingsPane、APITokensPane、ModuleDataPane、SlotHost、CapabilityBusPanel |
| 内核 `@workbench/ui` | 1113 | 组件和 `styles.css`；旗舰 `web/src/ui` 另有 644 行组件，`index.css` 有 1694 行令牌和样式 |

已经收敛的先例：
- `theme`、`visibility`、`platform`：旗舰文件只剩转发（S 阶段）。
- 插件运行时：`configurePluginHost` 服务缝（M4b/M6）。
- 本方案把这两种做法推广到整个壳层。

内核 `ShellApp` 相对旗舰壳层缺少的能力（这也是不选方案 B 的原因）：
- 布局：紧凑/手机布局、二级侧栏 portal（`ShellLayout`/`SidebarNav`/`ModuleFooterSettings`）、侧栏分组、排序、固定、「更多」浮层（`/api/workspace/sidebar`）、合并模块（如 deploy → projects）。
- 命令与搜索：⌘K 搜索源（`registerSearch`）、菜单关键词。
- 首页：主栏与侧栏间拖拽、宽度、隐藏、插件卡、告警条。内核首页只能上下移动。
- 通知：Toast 的链接和按钮、通知中心、同步告警、冲突对话框。
- 媒体：音频（进度记忆、倍速、闪避）、视频坞、听书坞、稍后看。内核 `media.tsx` 只做了合成音和简单播放。
- 其他：特性/能力闸门（服务器模式 exec caps）、PWA、桌面桥。

## 2. 目标与非目标

**目标**
1. 前端只有一套壳层实现，位于 `@workbench/shell`；旗舰是它的一个发行版（装配 + 专有扩展）。
2. 模块前端只依赖 `@workbench/{sdk,ui,shell}` 和 `ctx`，删除 `runtime.tsx` 双路径与 `web/src/shell/*Host` 注入。跨模块集成仍保留显式的集成缝，由发行版装配。
3. 第三方发行版（starter-app、schedule-workbench）用同一份 `createWorkbenchApp` 得到与旗舰一致的布局、交互（含手机布局）和设计令牌。
4. 用户可见行为不变。可以出现像素级差异，但功能、路由、快捷键、本地状态都要保持。唯一有意的变化是删除 `#m/` 移动壳（见 §6 C1 的功能取舍）。

**非目标**
- 不改后端接口、同步数据面、首页块 ID，也不重写各模块页面。
- 不做 i18n：壳层文案仍为中文，只把品牌相关字符串改为可配置。
- 旗舰本地模块 proxyd、tailscale、ai 拆为 `modules/*` 不在本方案内，另开计划；本方案只要求它们改用 `ctx`。
- 不为主壳层新做离线写入队列（原移动壳发件箱的能力）；需要时另开计划，做成内核通用能力。

## 3. 方案比较

| 方案 | 做法 | 优点 | 缺点 |
| --- | --- | --- | --- |
| **A（选定）** 旗舰壳层提升进内核 | 把旗舰 `shell/`、首页、设置中心框架和媒体服务泛化后搬入 `@workbench/shell`，删除 `ShellInner` | 保住打磨过的交互；两套服务直接合为一套；模块双路径可以整体删除 | 搬迁量大（约 1.5 万行要泛化）；旗舰专有逻辑必须先剥离 |
| B 扩写内核 `ShellApp` | 把旗舰能力逐项补进 `ShellInner`，最后旗舰切过去 | 内核 API 演进平滑 | 等于第三次重写；`ShellInner` 已是 1700 行的单组件，补完后难以维护；交互回归风险最高 |
| C 只统一模块契约 | 两套壳层都保留，旗舰也给模块提供 `ctx`，删除 `runtime.tsx` 双路径 | 量最小 | 壳层服务仍是两份，继续分叉；第三方发行版拿不到旗舰的交互 |

A 与 B 的终点相同（内核只剩一套壳层），区别在于以谁的代码为底：A 搬旗舰现有代码，B 在内核 `ShellInner` 上把旗舰功能重写一遍。

方案 C 的「模块只认 `ctx`」本来就是方案 A 的 C4 批次，所以 A 可以分批落地：先收敛服务和契约（C2–C4），这时旗舰已经从中受益；再整体替换壳层（C5–C7）。即使中途停在 C4，也得到了方案 C 的全部收益。

## 4. 目标形态

### 4.1 包分层

```
@workbench/sdk     契约：WorkbenchModuleUI v2、WorkbenchModuleContext v2、ShellServices 类型、RouteTarget、HomeBlockSpec …
@workbench/ui      组件（合并旗舰 web/src/ui：kit/forms/FullscreenComposer/RowMenu/Tag/Notice …）+ 设计令牌 tokens.css（旗舰 index.css 的 @theme 与基础层）
@workbench/shell   服务：routing（hash + 别名表）、live（SSE/openLink/跨模块事件）、features/caps、broker（唯一实现）、hostUI（toast/confirm/drawer）、
                         commands + search、settings 总线、media（音频/视频/稍后看/媒体互斥）
                   布局：WorkbenchShell（Rail、二级侧栏 portal、紧凑/手机布局与底部导航、侧栏分组/排序/更多）、CommandPalette、NotificationCenter
                   首页：HomeModule + homeRegistry（registerHomeBlock）
                   设置中心：SettingsCenter 框架 + 内核页签（通用与模块/特性/AI/接入令牌/模块数据/同步与备份/扩展）
                   插件运行时（已在内核）
旗舰 web/src       main.tsx 装配：模块清单、侧栏分组、品牌覆盖、旗舰专有扩展
                   专有：TerminalDock + HostDrawer（SSH）、DesktopBridge（Tauri）、PWA 注册、Web Push 客户端（shell/push.ts，对接 modules/push）、
                         设置页签（桌面、Git 账号、SSH 密钥、Cloudflare、本机 sudo）、跨模块集成接线（integrations.ts）
```

### 4.2 `createWorkbenchApp` v2（发行版入口）

```ts
createWorkbenchApp({
  modules: WorkbenchModuleUI[],            // 顺序即默认侧栏顺序
  sidebarGroups?: string[],                // 例：['工作','效率','信息','学习','扩展']
  brandOverride?, keyPrefix?: string,      // 旗舰 'dashbord'，保持全部本地键
  routeAliases?: Record<string, string | { module: string; tab?: string }>, // 旗舰 MERGED_MODULES（deploy/local → projects …）
  legacyRedirects?: (hash: string) => string | null, // 启动和 hashchange 时改写旧地址（旗舰：#m/... → 主壳层路由）
  settingsTabs?: SettingsTab[],            // 发行版专有设置页（已有 extraSettingsTabs，改名并支持分组/排序）
  homeBlocks?: HomeBlockRegistration[],    // 不属于任何模块的首页块（旗舰：getting-started、weekly-review、github-trending …）
  overlays?: ComponentType[],              // 常驻浮层/坞：旗舰 TerminalDock、HostDrawer、DesktopBridge
  providers?: ComponentType<{children}>[], // 外层 Provider（旗舰 ProjectsCapabilityHost 等）
  shellServices?: Partial<ShellServicesOverrides>, // 罕用：替换 api 客户端、鉴权丢失处理等
}).mount('#root')
```

### 4.3 模块契约 v2（`@workbench/sdk`）

`WorkbenchModuleUI` 新增字段，取代旗舰 `BUILTIN_MODULES` 与 `CONNECTOR_MODULES` 里的元数据：
`sub`、`group`、`mergedInto`、`isNew`、`color`（连接器的颜色块）、`homeBlocks`（替代 `HomeWidgets`，带 `defaultSpan`/`side`/`feature`）、`searchProviders`。
- `defaultEnabled`、`locked` 由后端清单决定，不放进前端声明。
- 不设 `mobilePages`：移动端只有主壳层的响应式布局，模块页面自己适配窄屏。

`WorkbenchModuleContext` 新增服务，取代 `runtime.tsx` 里的注入项：

| 现 `runtime.tsx` 注入项 | v2 去处 |
| --- | --- |
| `api`、`ApiError` | `ctx.apiFetch`（已有）+ `@workbench/sdk` 导出 `ApiError` |
| `useShell().notify/confirm/openPanelSettings/openPalette` | `ctx.ui.toast/confirm/openDrawer`（已有）+ `ctx.ui.openSettings(tab)`、`ctx.ui.openPalette()` |
| `useShell().mobileLayout/compactLayout/sidebarCollapsed` | `useShellLayout()` hook（`@workbench/shell`） |
| `useFeatures`、`useCapability`、`useHostInfo` | `ctx.features`、`useCapability()`（`@workbench/shell`） |
| `useLiveEvent` | `ctx.events.subscribe`（已有）+ `useLiveEvent()` hook |
| `useRegisterCommands`、`useRegisterSearch` | `ctx.commands`（已有）+ `ctx.search.register()` |
| `useSettingsChanged`、`emitSettingsChanged`、`moduleSettingsTab` | `ctx.settings.onChanged/emitChanged`、`ctx.ui.openSettings('mod:<id>')` |
| `readHash`、`writeHash`、`openLink` | `ctx.navigate`（已有）+ `ctx.route.current()` / `useRoute()` |
| `isMobileHash`、`mobileHref`（notes） | 删除（C1） |
| `ShellLayout`、`SidebarNav`、`ModuleFooterSettings` | `@workbench/shell` 直接导出（布局 portal 由 `WorkbenchShell` 提供） |
| `Dialog`/`Drawer`/`Field`/`EmptyState`/`Pill`/`Tag`/`Notice`/`RowMenu`/`Segmented`/`FullscreenComposer`/`PaneSaveBar` | `@workbench/ui` 直接导出 |
| `SlotActionBar`、`AIStatusCard` | `@workbench/shell` 直接导出 |
| schedule 的 `setSchedulePushAdapter` | 保留为集成缝，由旗舰装配文件传入 `shell/push.ts` |
| 跨模块：`collectApi`、`warningsApi`、`assetsApi`、引用卡、`openDeployHost` … | **保留** `configureXxxIntegrations` 集成缝，由发行版装配文件统一调用（旗舰 `web/src/integrations.ts`）；能用 broker 能力表达的（如「打开机器」）逐步改为 `ctx.capabilities.call` |

**原则**：模块通过 `ctx` 和内核包拿通用壳层服务，通过集成缝拿其他模块的能力。集成缝是发行版选择「哪些模块一起装」的结果，不属于壳层。

### 4.4 一处实现的取舍（两边都有时）

| 服务 | 保留 | 说明 |
| --- | --- | --- |
| broker | 内核 `WorkbenchBrokerRuntime` | 已原生提供 `clientFor`/`slotsFor`，插件运行时用的就是它；旗舰 `shellBroker` 的 `useSlotActions`/`useSlotCards`/`touchSlot`/模块开关检查补进内核后删除 |
| hostUI（toast/confirm/drawer） | 旗舰行为 + 内核 SDK 形状 | 旗舰的 Toast（时长按长度、链接、按钮、退场动画）、确认框和抽屉栈搬进内核 `HostUIProvider` |
| 媒体 | 旗舰 `audio`/`video`/`later`/`mediaBus` | 实现 SDK `MediaServiceApi`，内核 `media.tsx` 的合成音并入；听书坞依赖 AI TTS，随 `ai` 能力启用 |
| 同步设置 | 以内核 `SyncSettingsPane` 为底，补旗舰差异 | 旗舰的 proxyd 待应用、模块元数据文案、冲突跳转；`MODULE_META` 改由发行版传入 |
| 接入令牌 / 模块数据 / 能力总线面板 / SlotHost | 逐项 diff 后取功能超集，放进内核 | 旗舰文件删除 |
| 首页 | 旗舰 `HomeModule` + `homeRegistry` | 内核首页删除；`/api/workspace/*` 后端已是同一实现（M5） |
| 设置中心框架 | 旗舰 `PanelSettingsModal` | 内核设置弹窗删除；内核页签以注册方式提供 |
| 视觉令牌 | 旗舰 `DESIGN.md` / `index.css` | 内核现有 `ui-*` 样式与之冲突处一律按旗舰改 |

## 5. 文件去向（旗舰 `web/src`）

| 现位置 | 去向 |
| --- | --- |
| `mobile/`（除 `push.ts`） | **删除**（C1） |
| `mobile/push.ts` | 旗舰 `shell/push.ts`（对接 `modules/push` 的 `/api/push/*`，经集成缝交给 schedule 设置页） |
| `shell/{context,live,hash,features,broker,hostUI,menuKeywords,globalSearch,sidebarOrder,motion}` | 内核 `@workbench/shell/src/services/*`；旗舰专有的事件（`openDeployHost`/`openDeployProject`/`openTask`）移到 `integrations.ts` |
| `shell/{Layout,RailMorePopover,CommandPalette}` | 内核 `@workbench/shell/src/layout/*`；`HOME_MODULE`、`MERGED_META` 改由模块声明与 `routeAliases` 推导 |
| `shell/{audio,video,later,mediaBus}`、`components/{AudioDock,VideoDock,ListenDock,LaterDrawer}` | 内核 `@workbench/shell/src/media/*` |
| `shell/builtinModules.ts` | 拆散：元数据写进各模块的 `WorkbenchModuleUI`；分组列表进装配文件 |
| `shell/{pwa,desktop,DesktopBridge}` | 留旗舰 |
| `shell/*Host/` | 删除；`notesHost` 的引用卡和 `projectsHost` 的能力宿主移到旗舰 `integrations/`（跨模块装配） |
| `shell/{pluginHost,workbenchContext,builtinSlots}` | 删除：内核壳层自己配置插件运行时、给每个模块建 ctx、桥接内置 slot |
| `workbench/{HomeModule,homeRegistry,shared,NotificationCenter,TaskTray}` | 内核 `@workbench/shell/src/home/*`、`notifications/*` |
| `workbench/` 其余首页小组件（GettingStarted、WeeklyReview、Market/Network/TodayFocus …） | 归各自模块的 `homeBlocks`；不属于模块的留旗舰，经 `homeBlocks` 选项注册 |
| `components/PanelSettingsModal` + `settings/{modulePanes,useModuleSettingsTab,PaneSaveBar,AIStatusCard,ExtensionSettingsPane,ModuleDataExplorer,APITokensPanel}`、`SyncSettingsPanel`、`SyncConflictDialog` | 内核设置中心 |
| `components/settings/{DesktopSettingsPanel,GitAccountsPanel,SSHKeysPanel,CloudflareSettingsPanel,LocalSudoSection}` | 留旗舰，经 `settingsTabs` 注册 |
| `components/{TerminalDock,HostDrawer}` | 留旗舰，经 `overlays` 注册；`openTerminal` 作为旗舰能力（broker `shell.terminal.open`）暴露给模块 |
| `components/{ConnectorsModal,DynamicConnectors,ConnectorInstaller,ConnectorRuntime,InstallPanel,CapabilityUnavailable,ModuleDisabled,ConfirmModal,SlotHost,CapabilityBusPanel,Markdown,MarkdownView,CodeEditor,EnvVarsEditor,GenerateCardsModal}` | 逐个判定：通用的进内核（多数），依赖旗舰业务的留旗舰 |
| `ui/` | 内核 `@workbench/ui` |
| `index.css` | 令牌和基础层进 `@workbench/ui/tokens.css`；旗舰只保留 `@import` 和自己的 `@source` |
| `App.tsx` | 缩为 `main.tsx` 装配（目标不超过 200 行） |

## 6. 批次（每批：内核与旗舰各一次本地提交，测完再进下一批）

内核包未发布期间，沿用 v0.3.1 的做法：把 `web/node_modules/@workbench/*` 替换为本地构建产物的拷贝，手动构建，不跑 `make web`。C4 后发布 v0.4.0-alpha，C8 发布 v0.4.0；每次发布、打 tag 都要先征得用户同意。

| 批次 | 内容 | 验收 |
| --- | --- | --- |
| **C0 基线** | ① 用内核 `webui` 壳层跑旗舰后端（临时构建：`apphost` 的 `WebFS` 换成内核 `webui.FS()`），列出接口缺口：内核壳层依赖的 `/api/brand`、`/api/broker/v1/topology`、`/api/settings` 形状等；旗舰开着 `WithoutKernelSettings`/`WithoutSync`/`WithoutExtensions`。② 定稿 SDK v2 类型：只加不删，`ShellServices`/`WorkbenchModuleUI v2`。③ 新增壳层 e2e 脚本 `scripts/e2e-shell.mjs`，覆盖：路由、侧栏分组/排序、⌘K 搜索、首页拖拽保存刷新、设置页签直达、窄屏（< 1024px）与手机（375px）布局、Toast 链接、媒体坞续播、localStorage 键清单快照 | 旗舰现状下 e2e-shell 全绿，作为后续每批的回归基线；e2e-plugins 45/45 |
| **C1 删除 `#m/` 移动壳**（仅旗舰，不依赖内核） | 见下方 C1 细则 | 见下方 C1 细则 |
| **C2 UI 与令牌** | 旗舰 `web/src/ui` 与 `index.css` 令牌并入 `@workbench/ui`，与内核现有 `ui-*` 类对齐，冲突以旗舰 `DESIGN.md` 为准；旗舰文件改为转发 | 旗舰视觉不变（关键页截图对比）；starter-app 换上新令牌后可用 |
| **C3 壳层服务** | routing（含 `legacyRedirects`）、live、features、broker（合并到内核实现）、hostUI、commands/search、settings 总线、media 进 `@workbench/shell/services`；旗舰 `shell/*` 改为转发；内核 `ShellApp` 也改用这些服务，保证两边共用，便于 C5 切换 | e2e-shell、e2e-plugins 全绿；旗舰主包 gzip 增加不超过 5 KiB |
| **C4 模块契约 v2** | 按模块分 4 组迁移：① schedule/notes ② collect/assets/rss/hot ③ market/practice/codelab/github/devtools ④ projects/deploy/localsvc/frp/warnings。每个模块的 `runtime.tsx` 改为只读 `ctx` + 内核包，删除回落实现与 `configureXxxRuntime`；跨模块部分迁到 `configureXxxIntegrations`；旗舰 `*Host` 随之收缩到只剩集成接线；proxyd/tailscale/ai 改用 `ctx`。完成后发布 **v0.4.0-alpha** | 每组：模块功能冒烟 + e2e 全绿；`schedule-workbench` 在内核壳层下仍可用；`runtime.tsx` 合计少于 1500 行 |
| **C5 WorkbenchShell** | 旗舰 `Layout`/`RailMorePopover`/`CommandPalette`/`HomeModule`/`homeRegistry`/`NotificationCenter` 泛化进内核，作为新的 `createWorkbenchApp`；元数据从 `BUILTIN_MODULES` 迁入各模块声明；`routeAliases` 取代 `MERGED_MODULES`；删除内核 `ShellInner`；starter-app、schedule-workbench 迁移 | 旗舰 `App.tsx` 改为装配后 e2e-shell 全绿（含 375px 手机布局）；首页按 AGENTS.md §2.3 手工验收；starter-app 无头 Chrome 冒烟 |
| **C6 设置中心** | `PanelSettingsModal` 框架与通用页签进内核；同步/令牌/模块数据/能力总线/扩展页去重；旗舰专有页签经 `settingsTabs` 注册 | `#settings/<tab>` 全部页签直达；同步设置与旧版字段等价（保存后读回 JSON 对比） |
| **C7 浮层** | TerminalDock/HostDrawer/DesktopBridge 经 `overlays` 接入；PWA 注册与 Web Push 客户端留旗舰 | 终端坞跨模块切换保持会话；桌面版（Tauri）手工冒烟 |
| **C8 发布与清理** | 内核 v0.4.0（tag + Release 3 个 tarball，需用户同意）；旗舰固定 v0.4.0；删除全部转发文件与过渡层；更新内核 README / 示例文档、本计划实施记录 | 旗舰 `make web`、`GOWORK=off go test ./...`、e2e 全绿；内核边界检查通过 |

**停顿点**：C4 结束后发布 v0.4.0-alpha（模块契约 v2，内核壳层仍是旧的），可以在这里停；C5 起再替换壳层。

### C1 细则：删除 `#m/` 移动壳

C1 放在最前，因为它不依赖内核，又能减少后面要迁移的面（App 分流、notes 的移动分支）。

**删除**：
- `web/src/mobile/` 下除 `push.ts` 外的全部文件：MobileApp、各页面、route、outbox、OutboxSheet。
- `App.tsx` 中 `isMobileHash` / `MobileApp` 分流。
- notes 模块 `runtime.tsx` 的 `isMobileHash`/`mobileHref` 与 `noteLink.tsx` 的移动分支（`noteHref` 恒为 `#notes/<id>`）。
- `notesHost` 对应注入项。

**迁出**：`mobile/push.ts` → `shell/push.ts`，`workbenchContext.tsx` 的引用随之改路径。

**旧地址重定向**：启动和 `hashchange` 时用 `history.replaceState` 改写，不留历史记录。

| 旧地址 | 新地址 |
| --- | --- |
| `#m`（速记） | `#home` |
| `#m/notes` | `#notes` |
| `#m/notes/<id>` | `#notes/<id>` |
| `#m/agenda` | `#schedule` |
| `#m/read` | `#rss` |
| `#m/read/market` | `#market` |
| `#m/read/a/<id>` | `#rss/all/<id>` |

- 实施时逐条核对主壳层的实际路由形状，以能打开同一条内容为准。
- C3 起这张表改为装配文件里的 `legacyRedirects`。
- 后端推送的 URL 已经是 `/#schedule`（`modules/push/module.go`），不受影响。
- `modules/push/webpush` 的注释和测试样例里的 `/#m/agenda` 改为 `/#schedule`。

**本机残留清理**：
- 首次启动时删除 IndexedDB `dashbord-mobile` 和 localStorage `dashbord_mobile_*` 键（`dashbord_mobile_pref`、`dashbord_mobile_note_base:*`、`dashbord_mobile_note_pending:*`）。
- 删除前若发件箱里还有未发送的条目：先按原 `Idempotency-Key` 逐条重放（服务器端幂等，重复发送不会重复写入），收到 409 冲突的另存副本，最后用 Toast 告知结果。
- 这段一次性排空代码（`shell/legacyOutboxDrain.ts`，从原 `outbox.ts` 摘出发送部分）保留到 C8，然后删除。

**功能取舍（有意放弃）**：
- 手机离线时记笔记、加待办的排队写入。主壳层离线时写入会直接失败并提示。
- 移动壳专用的「速记」首页和底部四栏。由主壳层的手机布局、首页和 ⌘K 速记承担。

**验收**：
- 375px 视口下主壳层的首页、笔记、日程、阅读可正常使用。
- 上表每条旧地址都落到对应页面。
- 预置发件箱条目后启动，能排空并清理干净。
- e2e-shell、e2e-plugins 全绿，`npx tsc -b` 通过。
- 主包与 chunk 体积下降（记录数值）。

## 7. 多端同步与首页组件评估（AGENTS.md）

- **§1 同步归属**：本方案是纯前端重构，不新增或修改 SQLite 表、`app_settings` 键或同步模块，归属不变。
  - 涉及持久化的前端状态：侧栏顺序和固定（`/api/workspace/sidebar`，随 `preferences` 同步）、首页布局（`/api/workspace/layout`，随 `preferences` 同步）、本机 UI 状态（`localStorage` 的 `dashbord_*` 键：侧栏折叠、坞宽度、播放进度等）。按 §1.1-3 本机 UI 状态继续不同步。
  - 被删除的移动壳发件箱原本就按 §1.1-3 排除在同步之外（本机未发送草稿）；C1 的一次性排空保证删除时不丢这部分数据。
  - **约束**：现在这些键多是写死的字面量，分隔符有 `dashbord_xxx` 和 `dashbord:xxx` 两种（如 `dashbord_audio_positions`、`dashbord:collect-settings`），窗口事件名同样如此（`dashbord:auth-lost`）。搬进内核时改为 `hostKey('_audio_positions')` 这种「前缀 + 原后缀」写法，旗舰用 `keyPrefix: 'dashbord'`，生成的键必须与现在逐字一致。C0 的 e2e 记录键清单快照，之后每批对比。
- **§2 首页组件**：块 ID 一律不变。
  - 前端注册表从 `web/src/workbench/HomeModule.tsx` 的 `blocks` 移到内核 `homeRegistry` + 模块 `homeBlocks` + 发行版 `homeBlocks` 选项。
  - 后端 `defaultHomeOrder`/`defaultHomeSide`/`defaultBlockFeature` 不动，默认顺序必须与前端推导结果一致：C5 加一个单测，比对前端默认顺序与 `GET /api/workspace/summary` 的 `blocks`。
  - AGENTS.md §2.1 的路径届时需要更新：新增首页组件改为在模块 `homeBlocks` 或装配文件里登记。C5 一并修改 AGENTS.md。

## 8. 验证

- **每批**：`npx tsc -b`、旗舰 web 构建、`GOWORK=off go test ./...`（Go 侧应无变化，C1 只改 webpush 注释和测试样例）、`make e2e-plugins`（45/45；§6.5 拖宽检查已知不稳定，失败时重跑）、`scripts/e2e-shell.mjs`（C0 新增）。
- **体积**：记录旗舰主包和首屏 chunk 的 gzip；内核壳层要保持按模块代码拆分（沿用旗舰 `useLazyVisitMount` 语义：首次访问才挂载，之后常驻）。
- **行为等价**：C5/C6 用同一份数据目录，分别以旧、新二进制启动，跑同一套 CDP 操作脚本，对比截图和最终的 `/api/workspace/*`、`/api/settings/*` JSON（沿用 M5 的 ws-equiv 做法）。
- **手机**：主壳层是唯一的移动端体验，e2e-shell 的 375px 用例从 C0 起每批都跑。
- **第三方发行版**：starter-app、schedule-workbench 各做一次无头 Chrome 冒烟。

## 9. 决策记录（2026-12-22）

1. **Q1 方向**：方案 A，旗舰壳层提升进内核。
2. **Q2 旧内核 ShellApp**：v0.4 直接删除，不保留 legacy 入口。
3. **Q3 移动端**：**删除 `#m/` 独立移动壳**（用户决策）。理由：主壳层适配手机后已经满足使用需求。Web Push 客户端保留并迁出，旧地址重定向，未发送的离线条目一次性排空（§6 C1）。
4. **Q4 PWA 与桌面桥**：留旗舰。
5. **Q5 发布节奏**：C4 后发布 v0.4.0-alpha，C8 发布 v0.4.0。
6. **Q6 视觉基线**：冲突处以旗舰 `DESIGN.md` 为准。

Q2、Q4–Q6 按推荐默认值执行。

## 10. 风险

| 风险 | 缓解 |
| --- | --- |
| 工作量大（约 1.5 万行要泛化，16 个模块要迁移） | 分 9 批，每批可回退；C4 后有停顿点；搬迁以「先转发后删除」进行，旗舰始终可运行 |
| 旗舰专有逻辑混在通用壳层里（`HOME_MODULE`、`MERGED_MODULES`、`openDeployHost`、组网合并入口等） | C0 先逐文件标注「通用/专有」；专有逻辑以 `routeAliases`、集成缝、`overlays` 外移；内核边界检查新增规则：`@workbench/shell` 不得出现旗舰模块 ID |
| 本地状态丢失（键名变化导致侧栏折叠、坞宽、播放进度复位） | 全部走 `hostKey()`；C0 键清单快照 + 每批对比 |
| 删除移动壳后手机端回退（旧书签、主屏快捷方式、未发送条目） | 旧地址重定向表；一次性排空发件箱；`manifest.webmanifest` 的快捷方式本就指向主壳层路由，无需改动；375px e2e 每批都跑 |
| 交互回归（拖拽、portal、懒挂载时序、跨模块事件排队 `notifyModuleMounted`） | e2e-shell 覆盖；跨模块事件队列原样搬迁，不改语义 |
| 包体积增长（Tailwind 类、媒体代码进入内核后被所有发行版加载） | 媒体坞、设置中心、⌘K 全部懒加载；记录 gzip 预算 |
| 内核仓库与旗舰版本交错（旗舰提交依赖未发布的内核） | 与 M/U 阶段相同：本地覆盖 node_modules 测试，alpha 与正式版统一发布；发布、打 tag 都需用户同意 |

## 11. 实施记录

### C0 基线（2026-12-22）

- **e2e-shell**：`scripts/e2e-shell.mjs`（`make e2e-shell`），CDP 公共部分抽到 `scripts/lib/e2e-harness.mjs`（e2e-plugins 暂不改用）。
  - 覆盖：冷启动深链与别名路由（`#deploy`、`#local/services`、`#tailscale`、`#codelab`、`#devtools/github`、未知模块回落）、带 tab 的深链、更多浮层分组、Rail 右键「下移」保存并刷新、⌘K（模块、笔记搜索源、菜单关键词）、首页编辑（移入侧栏、隐藏、保存、刷新后仍在侧栏）、设置页签直达（7 个）与设置中心目录、收起导航面板与主题持久化、900px 与 375px 布局（底部导航、抽屉、笔记/日程/阅读无横向溢出）、插件 `ctx.ui.toast` 带链接的 Toast、音频坞续播（≥ 4 s）、localStorage 键清单（`scripts/e2e-shell-keys.json`，`--update-keys` 重写）。
  - 运行前打开全部功能开关（codelab/devtools/assets 默认关闭）。
  - 基线：e2e-shell 58/58，e2e-plugins 45/45。
  - 旗舰主包体积（gzip）：`index` 244006、`react-vendor` 69211、`icons` 23455、`index.css` 34494 字节；`dist/assets` 合计 16120887 字节（未压缩）。
- **与计划的出入**：旗舰没有 `#settings/<tab>` 这种 hash 路由。设置页签直达走 `dashbord:open-panel` 事件（`openLink({module:'settings'})`），且只认 8 个页签。`#settings/<tab>` 路由由 C6 补上，届时 e2e 改为按地址直达全部页签。
- **内核壳层跑旗舰后端的接口缺口**（C5/C6 要处理）：
  - `GET /api/brand` 404：旗舰不挂内核 core 的品牌路由，`/api/auth/status` 里带 `app_id`/`app_name`。
  - `GET /api/settings` 404：旗舰开着 `WithoutKernelSettings`。
  - `GET /api/sync/modules` 404：旗舰用自己的 syncer 模块（`WithoutSync`），模块元数据在 `flagshipModules`。
  - `GET /api/collections/v1/stats` 404：旗舰只挂 `/api/module-data/v1/*`。
  - `GET /api/api-tokens/scopes` 405：旗舰的令牌路由形状不同。
  - 其余（`/api/activity`、`/api/ai/settings`、`/api/broker/v1/topology`、`/api/host`、`/api/modules`、`/api/sync/{settings,status,conflicts}`、`/api/workspace/*`）可用。
  - 结论：C5 起内核壳层的品牌信息改由发行版提供（或旗舰补 `/api/brand`）；内核设置页签（同步、令牌、模块数据）在 C6 去重时按旗舰接口取超集。
- **SDK v2 类型**（内核 `packages/sdk`，只加不删）：`ShellServices`、`FeatureClient`、`SearchHit`/`SearchProvider`/`SearchRegistryClient`、`SettingsBusClient`、`RouteClient`、`ShellUIExtras`（`openSettings`/`openPalette`），以及 `HomeBlockSpec`/`HomeBlockProps`/`HomeBlockSpan`。`WorkbenchModuleUI` 加 `mergedInto`、`isNew`、`color`、`homeBlocks`、`searchProviders`；`sub` 沿用已有的 `subtitle`，`group` 已有。`WorkbenchModuleContext` 新增的 `features`/`search`/`settings`/`route` 与 `ui` 的扩展项在 alpha 期间为可选，v0.4.0 改为必选。

### C1 删除 `#m/` 移动壳（2026-12-22）

- 删除 `web/src/mobile/`（Push 客户端迁到 `shell/push.ts`）、`App.tsx` 的 `#m` 分流、notes 的 `isMobileHash`/`mobileHref`（`noteHref` 恒为 `#notes/<id>`）与 `notesHost` 对应注入项；`modules/push/webpush` 注释与测试样例改为 `/#schedule`。
- 旧地址：`shell/legacyRoutes.ts` 在 `main.tsx` 渲染前安装，启动与 `hashchange` 时 `replaceState` 改写（表与 §6 C1 一致，`#m/read/a/<id>` → `#rss/all/<id>`，已核对 rss 的路由）。C3 起改为装配文件的 `legacyRedirects`。
- 一次性排空：`shell/legacyOutboxDrainHost.tsx`（主包内，只做轻量检查：`dashbord_mobile_*` 键或 IndexedDB `dashbord-mobile` 存在）发现残留才懒加载 `shell/legacyOutboxDrain.ts`。按原 `Idempotency-Key` 依次重放（含早期构建留在 localStorage 的 `dashbord_mobile_note_pending:*`），`note_conflict` 另存「（手机冲突副本）」，服务器或网络不可用时停下、留到下次启动；完成后删库删键，Toast 报告条数。C8 删除这两个文件。
- 验收：e2e-shell 74/74（新增 C1 16 项：7 条旧地址冷启动与 hashchange、不多留历史记录、`#m/notes/<id>` 打开笔记、预置 4 条发件箱条目后排空：新建一次、回执丢失的幂等键不重复、冲突另存副本且服务器版本不变、待办创建、库与键清理、第二次启动无动作）；e2e-plugins 45/45；`npx tsc -b`、`GOWORK=off go test ./...`、`modules/push` 测试通过。
- 体积（gzip）：主包 244006 → 243702，`index.css` 34494 → 34301；`dist/assets` 合计 16120887 → 16070317 字节。

### C2 UI 与令牌（2026-12-22）

- **令牌**：内核 `packages/ui/src/tokens.css`（新导出 `@workbench/ui/tokens.css`）= 旗舰 `index.css` 的通用部分：`@theme`、明暗变量、`@layer base/components`、`ui-vivid`、右侧插件坞过渡、响应式补丁、macOS 标题栏、页面隐藏暂停动画，再加内核壳层用的 `--rail-w`/`--nav-panel-w`/`--topbar-h`/`--color-elevated`/`--color-subtle`。内核 `styles.css` 变为 `@import "tailwindcss"; @import "./tokens.css";`，`build-workbench-web.mjs` 编译时内联 tokens。
  - 内核旧 `styles.css` 里未被任何源码使用的 `.ui-dialog`/`.ui-drawer`/`.ui-drawer-backdrop`/`.ui-dot`/`.ui-pill[data-tone]` 删除（其中 `.ui-drawer` 会覆盖旗舰 LaterDrawer 的宽度，属于冲突，按 Q6 以旗舰为准）。
  - 旗舰 `index.css` 只剩 Tailwind、`@source`、xterm、`@import "@workbench/ui/tokens.css"`，以及模块样式（笔记、阅读、README、行情；随模块拆出另议）。`#m` 移动壳残留样式（`.mobile-editor`/`.is-mobile-shell`/`.mobile-article`）删除。`DESIGN.md` 改指 `tokens.css`。
- **组件**：`@workbench/ui` 新增 `guard.tsx`（旗舰的 Esc 栈 `useEscape`、`useFormGuard`、`UIConfirmProvider`）、`modal.tsx`（`useFocusTrap`、`ModalShell`）、`utils.tsx`（`copyText`、`computeLineDiff`/`computeFieldDiff`、`lazyComponent`、`LazyMount`、`useMediaQuery` + `COMPACT_QUERY`/`MOBILE_QUERY`、`IS_MAC`/`MOD_LABEL`）。`Dialog`/`Drawer` 取超集：旗舰的表单守卫与焦点陷阱、`Drawer` 的 `description` 在标题上方（旗舰语义），保留内核的 `subtitle`（`Drawer` 中显示在标题下方）与 `maxWidth`。
  - 旗舰 `ui/{forms,modal,clipboard,diff,lazyComponent,LazyMount,platform}`、`hooks/{useEscape,useFormGuard,useMediaQuery}` 改为转发（C8 删除）。`App.tsx` 用 `UIConfirmProvider` 把表单守卫接到旗舰确认框。`Logo`、`PathPickButton`（桌面桥）、`fitTerminal`（xterm）、`apiTokens`（C6）留旗舰。
  - **有意的行为变化**：日程模块原来走内核 `Dialog`（无表单守卫），现在与其他模块一致，Esc/点背景时有未保存内容会先确认。
- **验收**：
  - 生成 CSS 按规则逐条对比（C1 与 C2 两个二进制）：只少了移动壳规则和一个无人引用的浅色 `--shadow-2xl` 主题变量，多了 5 个内核布局变量，767px 媒体查询中笔记规则拆成独立块。
  - 截图对比 11 个视图（首页、笔记、日程周视图、阅读、项目、设置、⌘K、深色首页、375px 首页/笔记、900px 日程）：差异只在底部行情跑马灯与实时行情数据（每页 < 0.04%，窄屏 0.5% 为跑马灯位置）。
  - e2e-shell 78/78（新增 4 项：表单守卫确认、Esc 只关最上层、确认后关闭）；e2e-plugins 45/45；`npx tsc -b` 通过。
  - 内核：`make check-boundary` 通过；starter-app 无头 Chrome 冒烟（1440/375，无控制台错误，令牌生效）。
- 体积（gzip）：主包 243702 → 243010，`index.css` 34301 → 34218。
- **注意**：旗舰前端从 C2 起依赖未发布的内核包。本地构建先把 `web/node_modules/@workbench/{sdk,ui,shell}` 换成内核 `packages/*/{dist,package.json}` 的拷贝（不能跑 `make web`，它会按锁文件装回 v0.3.1）。alpha 发布后锁文件改指新版本。

### C3 壳层服务（2026-12-22）

分四步提交（内核 453fa18 / 23551c6 / e02205d / 68248ad，旗舰 6f2ce9a / 861607e / e0bde60 / 6dc141d）。内核新目录 `packages/shell/src/services/`，旗舰 `shell/hostConfig.ts` 在 `main.tsx` 第一行导入（ES 模块按导入顺序求值，其余模块读到的已是 `dashbord` 前缀与旗舰配置）。

- **C3a 宿主、路由、实时层、功能开关、设置总线、轮询**：
  - `host.ts`：`configureShellHost({keyPrefix, api})`，`hostKey()` 与插件运行时共用同一个前缀（`configurePluginHost` 的 `keyPrefix` 同步过来），插件运行时默认 HTTP 客户端也改走这里。
  - `routing.ts`：`readHash`/`writeHash`/`canonicalModule`/`initialTab`/`isKnownModule`/插件页 ID，发行版用 `configureRouting({modules, resolveAlias, mergedInto, legacyRedirects})` 接入；`installLegacyRedirects()` 取代旗舰的 `legacyRoutes` 安装逻辑。旗舰的合并模块表与旧地址表（`#deploy`、`#local`、`#codelab`、`#tailscale`、`#devtools/github`、`#m/…`）作为 `flagshipRouting` 传入。位置事件名为 `hostKey(':location')`。
  - `live.tsx`：SSE、工作台摘要、任务、`openLink`、跨模块事件队列（`dispatchToModule` 改为导出）。事件名 `openPanelEvent()`/`openRefEvent()`/`openTaskEvent()` 由前缀生成，旗舰常量 `OPEN_PANEL_EVENT` 等保持原值。行情原来在 `openLink` 里写死“立即派发”，改为壳层级的行情详情宿主挂载时调用 `notifyModuleMounted('market')`，效果相同。`openDeployHost`/`openDeployProject` 留在旗舰 `shell/live.tsx`（C4 移到 integrations）。
  - `features.tsx`：模块默认开关由 `configureFeatures({defaultEnabled})` 注入（旗舰传 `BUILTIN_BY_ID`）。`settingsBus.ts`、`polling.ts` 原样搬入。
- **C3b 能力总线**：`WorkbenchBrokerRuntime` 吸收旗舰实现：快照缓存（可直接用于 `useSyncExternalStore`）、`loaded`、本地插槽贡献并入拓扑、拓扑请求去重、HTTP 走宿主客户端、`shell`/`broker` 视为始终启用。新增原始插槽接口（`contributeAction`/`getActions`/`contributeCard`/`getCards`，形状由插槽宿主决定）与 `useBrokerSnapshot`/`useSlotActionEntries`/`useSlotCardEntries`。`clientFor().call` 改走同一条受控调用路径（多了循环检测、懒唤醒与 10 秒超时）。旗舰 `shellBroker` 现在就是一个 `WorkbenchBrokerRuntime` 实例，保留自己的贡献类型与 hooks。
- **C3c hostUI**：旗舰的提示（时长随文字长度、链接、按钮、悬停暂停、退场动画）、确认框（影响项、附加勾选、场景警示需确认严重项）、根级抽屉（含插件挂载）搬进内核 `HostUIProvider`，SDK 的 `HostUIApi` 形状不变（`ShellHostUIApi` 是其超集：接受字符串提示与 `scene`）。场景警示由 `configureHostUI({sceneWarnings})` 注入（旗舰接风险提示模块）。旗舰 `App` 拆成 `HostUIProvider` 包着的 `PanelApp`，删掉自己的提示/确认/抽屉状态与渲染；`components/ConfirmModal.tsx` 改为转发（素材模块还直接用它），`components/HostDrawer.tsx` 删除。内核插件桥改用同一套委托（`hostConfirm`/`hostToast`/`hostOpenPluginDrawer`），内核 `ShellApp` 的提示与确认框因此换成旗舰样式。
- **C3d 命令/搜索与媒体**：`commands.ts`（按组注册的静态命令与异步搜索，空列表保留组的位置，⌘K 顺序与原来一致）；`media/audio.tsx`、`media/video.tsx`、`media/mediaBus.ts` 原样搬入，本地键名（`_audio_positions`/`_audio_last`/`_audio_prefs`）、窗口事件与 BroadcastChannel 名改为 `hostKey()` 生成，旗舰写死的 `rss` 改为 Provider 参数（`activeModule`/`articleModule`/`commandModule`）与 `configureMedia({articleHref})`。`later.tsx`（稍后看）依赖阅读模块 API，留在旗舰，C4 随模块契约处理。
- **未做 / 偏离计划**：内核 `ShellApp` 只换了能力总线、hostUI 与插件桥；它自己的路由、实时层、功能开关和 `MediaProvider` 没有改用 services，原因是改动面接近重写 `ShellApp`，而 C5 会用基于 services 的 `WorkbenchShell` 替换它。C5 时内核 `media.tsx`、`ShellApp` 内的路由与 SSE 一并删除。
- **验收**：
  - e2e-shell 78/78，本地键快照与 C2 相同；e2e-plugins 45/45；`npx tsc -b` 通过。
  - e2e-plugins 有两个与 C3 无关的抖动：`§6.5 拖动加宽` 在 C2 二进制上同样出现（拖动距离采样不足 80px）；C3b 期间出现过两次 `e2e-net` 插件 10 秒加载超时，之后同一二进制连续 11 次未复现（加诊断后看到该文件加载耗时 2 ms，偶有 1.7 s），C2 二进制 7 次未出现。暂记为环境抖动，C4 继续观察。
  - 生成 CSS 与 C2 逐条对比：只少了旧内核 hostUI 用过、旗舰源码没有用到的 5 条规则（`-mt-0.5`、`last:mb-0`、`mt-3.5`、`top-16`、一个 `max-w-[min(420px,…)]`）。
  - 内核：`make check-boundary` 通过（Blank Host SPA 175.9 → 180.3 KiB gzip）；starter-app 无头冒烟（1440/375）无控制台错误。
- 体积（gzip）：主包 243010 → 243862（+852 B，预算 5 KiB），`index.css` 34218 → 34170。

### C4 模块契约 v2（2026-12-23）

内核 8fca79a / f8ac2e2 / 27e226e / 7d0db86，旗舰 6e2db85（组①）/ 2f9898f（组②）/ 8bf8a5e（组③）/ a3e2e36（组④）/ 4d41640（代理、组网、AI）/ 71768a7。

- **做法**：各模块 `runtime.tsx` 不再是「宿主注入 + 回落实现」，而是按模块原来用的名字转出内核服务（`useShellChrome as useShell`、`useRegisterShellCommands as useRegisterCommands`、`ShellSidebarNav as SidebarNav`、`type ShellCommand as CommandItem` 等），`api()` 包一层 `shellApi`。模块页面与首页组件不再绑定 `ctx`（`bindXContext` 删除），事件名在使用时读取（`openRefEvent()`、`openTaskEvent()`、`locationEvent()`、`authLostEvent()`、`hostKey(':…')`），前缀已由 `configureShellHost` 设定，所以值不变。`configureXxxRuntime` 全部删除；跨模块部件改为 `configureXxxIntegrations`（缺省为空或 null，部件不渲染）。
- **新内核服务**：
  - `ShellChromeApi`（`ShellChromeProvider`/`useShellChrome`）：旗舰 `ShellApi` 的超集形状，内核缺省按 hash、媒体查询与宿主提示合成；含 `openTerminal`（无终端坞的宿主给出提示）。`useShellLayout`、`useModuleSettingsTab`、`openPaletteEvent` 同在此处。
  - 组件接缝 `configureShellComponents`：`ShellLayout`、`SidebarNav`、`ModuleFooterSettings`、`SlotActionBar`、`SlotCardHost`、`PathPickButton`、`chooseDirectory`、`ModuleDisabled`、`Markdown`、`CodeEditor`、`AlertsBar`、`useModuleLabel`。旗舰在 `shell/shellComponents.ts` 注入自己的实现（`main.tsx` 紧接 `hostConfig` 导入），内核缺省是朴素实现。
  - `configureShellHost({isDesktop})`、`isDesktop()`、`pageNotificationsEnabled()`、`authLostEvent()`（缺省 HTTP 客户端在 401 时派发）、`listSceneWarnings`、`AIStatusCard`、`CapabilityUnavailable`/`CapabilityNotice`、`wsUrl`；`@workbench/ui` 增加 `PaneSaveBar`、`Widget`、`EnvVarsEditor`、`fmtAgo`/`formatBytes`/`formatTime`；SDK 导出 `ApiError`。AI 与令牌接口改走 `shellApi`。
  - 内核 `ShellApp`：`ctx.events` 消息按旗舰的 `activity` 字段展开；监听 `openPanelEvent`（settings/connectors）与 `openPaletteEvent`；`createWorkbenchApp` 调用 `configureRouting(modules)`。
- **各模块去向**：
  - 日程保留 broker 用的 `ctx` 绑定（`bindScheduleContext`）、`setSchedulePushAdapter` 与带 `activity` 的 `useLiveEvent`；同时监听旧的 `workbench:schedule:open-ref` 与壳层 `openRefEvent()`。
  - 部署自带 `deployHostEvent()`/`deployProjectEvent()` 与 `openDeployHost`/`openDeployProject`（`openLink` + `dispatchToModule`，从旗舰 `shell/live.tsx` 移来）；Caddy/内网地址工具从旗舰 `api.ts` 移到 `modules/deploy/web/src/caddy.ts`。
  - 新集成缝：`configureCollectIntegrations`、`configureRSSIntegrations`、`configurePracticeIntegrations`、`configureCodelabIntegrations`、`configureDeployIntegrations`（标记可部署项目）、`configureFrpIntegrations`（打开部署 · 机器）、`configureLocalIntegrations`（frp 快速暴露）；项目、热点、笔记沿用已有 integrations。
  - 旗舰 `assetsHost`、`marketHost`、`devtoolsHost`、`warningsHost` 删除，其余 `*Host` 只剩集成接线；`components/EnvVarsEditor.tsx`、`components/CapabilityUnavailable.tsx`、`useModuleSettingsTab.ts` 改为转发（C8 删除）。
  - 旗舰内的代理、组网、AI 页面各有一个 `runtime.ts`，同样转出内核服务。
- **顺带修复**：项目模块自 3e62c57（模块迁出）起监听的是无人派发的 `workbench:projects:open-ref`/`open-task`，提醒、今日规划里的项目任务链接打不开任务。改为壳事件后，`dashbord:open-ref`（`ref: 'task:<id>'`）可打开任务弹窗（C2 二进制不会）。
- **偏离计划**：
  - §4.3 写的是 `ctx.ui.openSettings`、`ctx.search.register`、`ctx.route` 等新的 `ctx` 字段；实际改为模块直接用 `@workbench/shell` 的 hook（`useShellChrome`、`useRegisterShellSearch`、`readHash`…）。原因：它们在 React 树里任何位置都能用，不需要把 `ctx` 一路传下去；SDK 形状因此不变，插件契约不受影响。`ctx` 仍是插件与 broker 的入口。
  - 「旗舰 `web/src/integrations.ts` 统一装配」没有做，集成缝仍在各 `shell/*Host` 里调用；C8 删转发时一并收拢。
  - 模块元数据（`sub`/`group`/`homeBlocks`…）进 `WorkbenchModuleUI` 留到 C5（与 `WorkbenchShell` 一起做）。
- **验收**：
  - 每组：`npx tsc -b` 通过；e2e-shell 78/78；e2e-plugins 45/45（§6.5 拖动加宽仍偶发，重跑即过，与 C2 相同）；模块冒烟与 C2 二进制逐页对比页面文字、弹窗、⌘K 与控制台错误，除热点的实时内容、设置里的二进制路径外一致。
  - `schedule-workbench` 验证台在内核壳层下可用（列表、⌘K、提醒，无控制台错误），产物已重建；starter-app 无头冒烟无错误；`make check-boundary` 通过（Blank Host 182.4 KiB gzip）。
  - 生成 CSS 与 C2 相比只少了 7 条：C3 记录的 5 条，加上 GitHub 旧 `StatusDot` 回落里的 `bg-red-500`、`bg-zinc-400`（C2 起旗舰已注入同一 kit 组件，显示不变）。
  - 模块 `runtime.tsx` 合计 6613 → 1410 行（目标 < 1500）。
- 体积（gzip）：主包 243862 → 220389（原 `*Host` 对各模块的静态引用减少）；`index.css` 34170 → 34141。

### C5 WorkbenchShell（2026-12-23）

v0.4.0-alpha 按用户决定跳过（不打标签、不发布），C4 后直接进入 C5。内核 07b71fa（C5a）/ baaa550（C5b）/ 70a0fe9（C5c）/ b6010fd（C5d），旗舰 6f55449 / 08eb012 / ace4aaa / C5d 即记录本节的提交。

- **C5a 外框**：`Layout`（Rail、模块面板、顶栏、手机底栏）、侧栏排序、「更多」浮层、⌘K 面板、任务托盘、连接器运行态迁入内核 `layout/`。模块表由 `configureShellModules` 提供（旗舰 `shell/shellModules.tsx`），Logo/顶栏托盘/底栏由 `configureShellFrame` 提供。
- **C5b 首页**：`HomeModule`、首页块注册表（`registerHomeBlock`/`buildCanonicalHomeOrder`）、通知中心迁入内核 `home/`；旗舰差异（开始使用置顶块、严重告警横幅、图标色、贪睡按钮）经 `configureShellHome` 注入（`workbench/homeConfig.tsx`），`homeRegistry.tsx` 只剩登记。
- **C5c 壳层**：内核 `shell/WorkbenchShell.tsx` 取代 `ShellApp`/`ShellInner`/`WorkbenchRoot` 与内核 `media.tsx`：鉴权与锁屏、模块页首访挂载并保活、⌘K、首页、设置/扩展中心接缝、插件、连接器页、发行版 `providers`/`overlays`/`cornerDock`/`floating`、终端请求事件 `openTerminalEvent()`。`createModuleContext` 给声明式模块提供 `ctx`；内核设置中心从旧 `ShellApp` 抽出为懒加载的 `KernelSettingsCenter`。旗舰 `App.tsx` 861 → 135 行，只做装配；`shell/pluginHost.tsx`、`builtinSlots.tsx` 删除，`useShell` 改读 `useShellChrome`。
- **C5d 收尾**：
  - 模块元数据（`title`/`subtitle`/图标/`group`/`isNew`/`mergedInto`）进各模块 `meta.ts`（SDK 新类型 `WorkbenchModuleMeta`），模块声明展开它，旗舰 `builtinModules.ts` 由它推导；组网的元数据在 `web/src/modules/tailscale/meta.ts`。声明里的占位命令（「打开 X」，与 ⌘K 菜单栏重复）和笔记、项目的占位首页卡删除；日程的页签命令保留。死代码 `WIDGET_FEATURE_MAP` 删除。
  - `createWorkbenchApp({ routeAliases })`（`addRouteAliases`，声明里的 `mergedInto` 也自动登记）。
  - `cmd/dashbord/home_frontend_test.go`：读取 `homeRegistry.tsx` 与 `GettingStarted.tsx`，核对前端块 ID ⊆ 后端 `defaultHomeOrder`、前端 `priority` 次序与后端一致、置顶块在首位、`requiresFeature`/`requiresSummary` 与 `defaultBlockFeature` 一致（加一个未登记块可让它失败）。
  - e2e-shell 增加 AGENTS.md §2.3 的宽度、换位、恢复隐藏三项（保存并刷新后核对），78 → 81 项。
  - AGENTS.md §2.1/§2.2 改为新的登记位置（`homeRegistry.tsx`、模块 `HomeBlocks()`/`homeSystemBlocks()`）与上述测试。
- **偏离计划**：
  - 多了 `createWorkbenchHost`：自带设置中心的发行版用它，内核设置页签（同步、令牌、模块数据、能力总线）与插槽卡端口不进其包。`createWorkbenchApp` 带内核缺省。为此顶层 `lazy(() => import(...))` 标了 `/*#__PURE__*/`，否则 rollup 会保留整块。
  - 旗舰没有改用 `routeAliases`/`sidebarGroups` 选项：路由与模块表仍在 `hostConfig.ts`/`shellModules.tsx` 里于导入期配置。原因：其他模块在导入期、首帧前就要用到前缀、路由别名与模块表，放进 `createWorkbenchApp` 选项就晚了；旗舰的别名还带页签换算（`deployTabKey` 等），不是简单映射。
  - 元数据放在单独的 `meta.ts` 而不是直接写进 `index.tsx` 的声明：旗舰若导入模块入口，模块页面代码可能被并进主包。
  - 旗舰的首页块仍在 `homeRegistry.tsx`（依赖旗舰组件与跨模块数据）；模块声明里的 `HomeWidgets` 留给独立宿主（验证台、starter）使用，`homeBlocks` 由 `createWorkbenchApp` 登记。
  - 「首页按 AGENTS.md §2.3 手工验收」改为 e2e-shell 自动化（侧栏、隐藏、宽度、换位、恢复，均在保存并刷新后核对）。
- **验收**：
  - 旗舰：`npx tsc -b` 通过；e2e-shell 81/81（含 375px 手机布局）；e2e-plugins 45/45（§6.5 拖动加宽偶发，重跑即过）；模块冒烟与 ⌘K 查询（部署、主题、设置、笔记、扩展、学习、新）对比 C2 二进制一致（只有热点的实时内容不同）；18 组截图对比只有数据（每周回顾笔记、GitHub 未读数）、行情条和一处焦点环；锁屏、错误口令、解锁、终端坞与 C2 一致；日程提醒贪睡按钮正常。
  - 内核：`make check-boundary` 通过；starter-app 无头冒烟无错误，设置中心、模块命令、插件命令可用；`schedule-workbench` 验证台页面、⌘K、导航无错误，产物已重建。
  - C5c 修过的两个壳层缺陷：懒加载页的 `lazy()` 在首挂载就挂起的组件内创建会无限挂起（改为按声明缓存）；页面回调不稳定会让命令注册与壳层渲染互相触发（`ModulePage` memo + 稳定回调）。
- 体积（gzip）：旗舰主包 222451（C5b）→ 227342（多了 `WorkbenchShell`、模块 `ctx`、锁屏，减去旧 `App.tsx`）；Blank Host 185.0 → 219.3 KiB（改用旗舰同款外框与首页，预算 250 KiB）。

### C6 设置中心（2026-12-23）

内核 56e0d82（C6a）/ b5417c2（C6b），旗舰 017d3b9（C6a）/ C6b 即记录本节的提交。

- **C6a 框架与路由**：旗舰 `PanelSettingsModal` 的外框（分组侧栏、最大化、页签头与同步徽标）进内核 `settings/SettingsCenter.tsx`，`createApp` 缺省就带它。内核页签：常规（主题、口令、锁定、发行版 `generalSections`）、功能模块、同步、AI、令牌、模块数据、插件与连接器、能力总线。另外自动生成 `module:<id>`（`moduleSettings`、声明的 `SettingsPane`、带 `settings_schema` 的后端模块，缺省用 `ModuleSchemaPane`）与 `ext:<id>` 页签。发行版用 `settings: SettingsCenterConfig` 覆盖：同 ID 页签按字段合并，`hide` 隐藏，`groups` 定组序，`password` 换口令接口。地址 `#settings/<tab>[/<focus>]`：打开时记下原地址，关闭时还原，切页签用 `replaceState`；`data` 是 `data-collections` 的别名，未知页签落到常规。旗舰改为 `shell/settingsConfig.tsx` 注册旗舰页签（桌面、Git、SSH 密钥库、Cloudflare、同步/AI/令牌的旗舰版），各面板在 `components/settings/flagshipPanes.tsx` 一个懒加载块里。旗舰的 `PanelSettingsModal`、`ExtensionSettingsPane`、`ModuleDataExplorer` 删除，内核的 `ModuleDataPane` 换成旗舰的 `ModuleDataExplorer`（`/api/module-data/v1`）。
- **C6b 去重**：
  - 同步：内核 `SyncSettingsPane` 以旗舰版为底，发行版差异改为参数：`moduleCopy`（每个同步模块同步什么、留在本机什么）、`renderModuleExtra`（模块行下的设置，如 proxyd 应用方式、书架文件）、`alerts`（如 proxyd 待预览卡）、`hideConflictTypes`、`onOpenConflictCopy`（冲突副本跳转）、`copy`（存储商与产品相关的文案）。旗舰的冲突对比框（行级 Diff、并排、字段）进内核为 `SyncConflictDialog`，替换内核原来的 JSON 并排框。旗舰只剩 `components/settings/SyncPane.tsx`：`SYNC_MODULE_COPY`（原 `MODULE_META`）、proxyd 待应用卡（`/api/sync/proxyd/*`、`focus=proxyd-preview`）、书架文件总览。旗舰 `SyncSettingsPanel`、`SyncConflictDialog`、`ui/diff.ts` 与 `types.ts` 的同步类型删除；AGENTS.md §1.1/§1.2 的登记位置同步更新。
  - 令牌：内核 `APITokensPane` 的令牌列表改为旗舰样式（权限范围标签、`*:*` 类范围高亮、创建与最近使用时间），新增 `intro`/`sections`/`showCreator`/`listTitle`/`listDescription`，增删后经设置总线 `tokens` 刷新。旗舰 `APITokensPanel` 只保留推送源卡、浏览器扩展卡与范围名称，`ui/apiTokens.ts` 的 `tokenApi` 转发内核。
  - 能力总线：内核 `CapabilityBusPanel` 换成旗舰的检视器（指标条、能力/插槽/懒激活三个子页、按提供方筛选、立即唤醒），模块名缺省取壳层模块表，`probes` 由发行版给（旗舰的笔记搜索、HTML 转 Markdown 自检）；旗舰 `CapabilityBusPanel.tsx` 只剩模块名表与自检定义。
- **偏离计划**：
  - 多了入口 `@workbench/shell/settings`：设置面板若从内核主入口静态导出，又被懒加载的设置中心使用，rollup 会把它们并进旗舰主包（C6a 首版主包 227342 → 241991）。面板改从这个入口导出，主入口只导出类型与 `SettingsCenterLazy`；AI 与令牌的接口客户端拆成 `ai.ts`、`services/apiTokens.ts`。
  - C5 记录里「`createWorkbenchHost` 不带内核设置页签」不再成立：设置中心是壳层的缺省部分，`createWorkbenchHost` 也带（Blank Host 因此变大，见体积）。`createWorkbenchApp` 另开 `manifestSwitches`（功能模块页切换后端清单模块）。
  - 旗舰原来的 `normalizeSettingsTab`/8 个页签白名单删除，`dashbord:open-panel` 与地址直达走同一套解析。
  - `SlotHost`（插槽动作条、卡片宿主）不在本批：旗舰实现依赖旗舰插件挂载，经 C4 的 `configureShellComponents` 接缝提供，留到 C8 与内核的 `ctx` 版一起定。
- **验收**：
  - 旗舰：`npx tsc -b` 通过；e2e-shell 95/95（设置 23 项：12 个页签经 `#settings/<tab>` 直达且背景模块不变、关闭还原地址、事件与点击改写地址、未知页签、冷启动 `#settings/general/panel-password` 聚焦口令框、插件 `ext:` 页签）；e2e-plugins 45/45（§6.5 偶发，重跑即过）。
  - 等价：C5d 与新二进制各起一份数据，19 个设置页签的文字一致（只差端口与热点抓取状态）；同步页填写存储、口令外全部字段、勾选模块、proxyd 自动应用、凭据同步、配额与保留后保存，读回 `/api/sync/settings` 只有 `device_id` 不同；预置三条冲突（正文副本、字段合并、proxyd 待应用），冲突中心、对比框（行级 Diff 与按钮）、两处「副本」跳转 `#notes/<id>` 一致，proxyd 条目照旧隐藏；扩展中心能力总线三个子页、带两条令牌的令牌页文字一致；21 组设置截图只差行情条与后台数据。
  - 内核：`make check-boundary` 通过；starter-app 9 个页签（含插件与连接器、能力总线、`module:pomodoro`）无控制台错误；`schedule-workbench` 页面、⌘K、9 个设置页签无错误，产物已重建。
- 体积（gzip）：旗舰主包 227342（C5d）→ 226832；Blank Host 219.3 → 236.0 KiB（内核设置中心与旗舰同款同步、冲突对比、能力总线面板，均在懒加载块，预算 250 KiB）。

### C7 浮层（2026-12-23）

内核 8eed966，旗舰即记录本节的提交。

- **前几批已完成的部分**：根级抽屉 `HostDrawer` 在 C3c 进了内核 `HostUIProvider`；`overlays`/`cornerDock`/`floating` 接缝与终端请求事件 `openTerminalEvent()` 在 C5c 就有，旗舰的终端坞（`shell/terminalHost.tsx`，挂在 `cornerDock`）、桌面桥、PWA（`shell/pwa.ts`）和 Web Push 客户端（C1 迁到 `shell/push.ts`）一直留在旗舰。
- **本批**：
  - 音频坞、视频坞进内核 `services/media/AudioDock.tsx`、`VideoDock.tsx`（§5 原定，之前没有排进哪一批）。`AudioFloatingDock`/`VideoFloatingDock` 在第一次出现音轨时才加载各自的块（gzip 3.3 KiB / 4.5 KiB）。`WorkbenchShell` 的 `cornerDock`/`floating` 缺省就是它们，发行版自己列出时由自己决定位置。starter-app 番茄钟的「三轨播放器」因此又有了悬浮控制栏：C5c 删掉内核 `media.tsx` 后，它一直没有。
  - 旗舰差异经 `configureMediaDocks({ useLater, CollectButton })` 注入（旗舰在 `App.tsx` 传入稍后看与收藏按钮）。不配置时，这两个按钮不显示。视频坞「前往阅读页」改走 `configureMedia({ articleHref })`（`openArticleSource`），地址仍是 `#rss/all/<id>`。
  - 播客卡 `EpisodePlayerCard` 从旗舰移到阅读模块（`modules/rss/web/src/EpisodePlayerCard.tsx`），改用内核导出的 `MediaCoverThumb`、`AudioVolumeControl`、`AudioActiveProgress`。`configureRSSIntegrations` 的 `EpisodePlayerCard` 项删除。
  - 旗舰 `components/AudioDock.tsx`、`VideoDock.tsx` 删除。听书坞 `ListenDock`（依赖阅读模块的朗读器与 AI TTS）和稍后看 `LaterDrawer`（依赖阅读 API）留在旗舰。
  - 桌面桥从 `ModuleHosts` 拆成独立浮层 `DesktopHost`。
- **偏离计划**：
  - §5 写的 broker 能力 `shell.terminal.open` 没有做。模块从 C4 起就用 `useShellChrome().openTerminal` 打开终端，目前没有插件需要这个能力。把 SSH 终端开放给插件，要先单独评估权限（服务器模式默认关闭 exec 能力）。
  - 桌面版（Tauri）验收：自动化部分在 Chrome 里模拟 Tauri internals，覆盖桥接逻辑（见下）。真实窗口的冒烟留给手工：本机没有 Xvfb，不在用户桌面上弹测试窗口。
- **验收**：
  - e2e-shell 95 → 107，新增 C7 共 12 项：
    - 文章音轨在内核音频坞里显示「稍后看」；关闭播放器后坞消失。
    - ⌘K「打开终端」后最小化成角落标签，切换 4 个模块后标签仍在；唤醒后是同一个 xterm 元素，只有一条 WebSocket，缓冲区里的连接错误还在；关闭后会话结束。
    - 模拟 Tauri：桥接上报 `desktop_bridge_ready`；附着后端断开 ≥ 30 秒时出现接管横幅；桌面命令事件打开 ⌘K（事件前没有面板）；通知点击事件跳到 `#notes`。
  - C6 二进制同样 107/107，说明行为不变。e2e-plugins 45/45。`go test ./cmd/dashbord` 通过。
  - 截图对比（C6 与新二进制，1440 与 375 宽，展开坞、胶囊、终端窗口、终端标签）只差行情条数字。生成的 CSS 逐字节相同。
  - 内核：`make check-boundary` 通过。starter-app 桌面与 375px 下，环境音、主音轨都在悬浮控制栏出现，没有配置的稍后看按钮不显示，无控制台错误。`schedule-workbench` 页面与 ⌘K 无错误，产物已重建。
- 体积（gzip）：
  - 旗舰主包 226832 → 219428：两个坞改为懒加载。
  - Blank Host 236.0 → 247.7 KiB，预算 250 KiB。增量是两个坞的懒加载块加上它们用到的图标；预算统计的是全部资源，含懒加载块。C8 要留意这里的余量。

### C8 发布与清理（2026-12-23）

内核 f7c2784，经 PR #4 合入 `main`（8116335），标签 `v0.4.0`，Release 附 `workbench-{sdk,ui,shell}-0.4.0.tgz`（用户同意后发布）。旗舰 6c970b6（清理与记录）与固定 v0.4.0 的提交。

- **旗舰清理**：
  - 转发层全部删除：`ui/{forms,modal,clipboard,lazyComponent,LazyMount,platform,FullscreenComposer,kit}`、`hooks/`、`shell/{Layout,audio,video,mediaBus,motion,platform,visibility,hostUI,theme,live,hash,context,legacyRoutes}`、`workbench/shared.tsx`、`components/{ConfirmModal,CapabilityUnavailable,EnvVarsEditor,ConnectorRuntime,SlotHost}`、`components/settings/{AIStatusCard,PaneSaveBar,useModuleSettingsTab}`。引用处改为直接从 `@workbench/{ui,shell}` 导入（脚本按 TypeScript AST 改写，101 + 24 处），`useShell`/`CommandItem` 等旧名改为内核名 `useShellChrome`/`ShellCommand`。
  - `shell/hash.ts` 与 `legacyRoutes.ts` 合为 `shell/routing.ts`（`flagshipRouting`：合并模块、页签换算、`#m/…` 重定向）。`#m/…` 旧地址重定向保留，只删一次性排空。
  - 一次性排空 `shell/legacyOutboxDrain{,Host}.ts(x)` 删除，e2e-shell 的 C1 排空用例（8 项）随之删除。
  - 集成缝统一装配到 `web/src/integrations/`：`index.tsx` 集中调用各模块的 `configureXxxIntegrations`（源码、学习、收藏、阅读、热点、部署、frp、本机服务、Star 管理），笔记引用卡与项目控制器在 `integrations/notes`、`integrations/projects`。旗舰 `shell/*Host/` 目录全部删除，`App.tsx` 只导入 `./integrations`。
  - `shell/workbenchContext.tsx` 不再手写日程的 `ctx`（原 289 行），改用内核 `moduleContextFor('schedule')`，只保留 Web Push 适配器的注入。
  - `shell/broker.ts` 只剩 `shellBroker` 实例；`shell/shellComponents.ts` 不再注入插槽宿主。
  - DESIGN.md 里指向已删文件的路径改为 `@workbench/ui` / `@workbench/shell`。
- **内核**：
  - 插槽宿主只剩一份：`SlotActionBar`/`SlotCardHost` 以旗舰版为底（`ui-btn-sm`/`ui-icon-btn`、出错提示、卡片标题栏与插件名），读壳层的 broker 并唤醒 `onSlot:<slot>` 插件；插件卡（带 `pluginId`）走 `PluginMount`，SDK 卡走 ShadowRoot。`ctx` 改为可选（壳层外才需要），`compact` 去掉。`ShellSlotActionBar`/`ShellSlotCardHost` 缺省就是它们。
  - `WorkbenchShell` 总是给 broker 设置模块 ctx 解析器（原来发行版自带 broker 时不设，插槽动作拿不到贡献方的 ctx）。
  - SDK 契约 v2 定稿：`ctx.features`、`ctx.search`、`ctx.settings`、`ctx.route` 与 `ctx.ui.openSettings/openPalette` 改为必选，`createModuleContext` 提供实现（`featureClient`、`settingsBusClient`、`routeClient`、按模块分组的 ⌘K 搜索源；`openSettings` 支持 `focus`）。C4 的偏离仍成立：壳层内的 React 代码用对应 hook，`ctx` 面向插件、Provider 与 React 树外的代码。
  - 修复：没有功能目录的宿主（未用 `App.WithFeatures`，如 starter-app）`/api/features` 返回 404，`useFeatures().loaded` 一直为 false，壳层因此从不运行模块 `setup`（C5c 起），番茄钟向书签注入的插槽动作不出现。404 现在按「全部启用」处理。
  - 包版本 0.4.0（peer 依赖 `^0.4.0`）；README 增加「Frontend shell (v0.4)」与「Upgrading from v0.3」；`plugins/host.ts` 注释去掉 `ShellApp`。
- **偏离计划**：
  - 模块的 `runtime.tsx` 保留：它们是模块自己的门面（把内核服务按模块代码用的名字转出，并定义集成缝），不是旗舰的转发层；合计 1430 行。
  - Go 依赖仍为 `github.com/tp-life/workbench v0.3.0`：v0.4.0 没有 Go 接口变化（只重建了内嵌 SPA），按 §0 的预期不升级。
- **验收**（本地内核产物）：
  - 旗舰：`npx tsc -b` 通过；e2e-shell 104/104（107 − C1 排空 8 项 + 插槽 5 项）。插槽 5 项（插件向 `notes.toolbar.actions` 注入动作并带载荷执行、向 `rss.article.inspector` 注入卡片并带载荷挂载，阅读文章由本地 RSS 源提供）；C7 二进制跑同一脚本结果相同（新用例打开阅读页带出既有键 `dashbord_books_style`，已加入键快照）。e2e-plugins 45/45。
  - 内核：`go test ./...`、starter-app `go test` 通过；`make check-boundary` 通过（Blank Host 247.7 → 248.1 KiB，预算 250 KiB，余量不足 2 KiB）；starter-app 无头冒烟 17 项（书签页插槽动作经 `ctx` 执行、切到专注电台并播放环境音、9 个设置页签、⌘K、375px 无横向溢出、无控制台错误）；`schedule-workbench` 验证台 11 项（页面、⌘K、7 个设置页签、首页、无错误），产物已重建。
- **发布与固定**：内核 CI 通过后合并 PR #4，在 `main` 打 `v0.4.0`，从标签重建三个包并 `npm pack` 上传。旗舰 `web/package.json` 改为 v0.4.0 的 tarball，`pnpm install` 后下载的 `dist` 与本地构建逐字节相同；`make web` 产物与覆盖构建相同（主包同一哈希）。固定后：e2e-shell 104/104、e2e-plugins 45/45、`GOWORK=off go test ./...` 通过。`pnpm peers check` 的 `lucide-react ^0.468.0` 警告 v0.3.1 时已存在。
- 体积（gzip）：旗舰主包 219428 → 218003。
