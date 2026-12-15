# 笔记绘图功能技术落地设计文档（AntV X6 v3 + Mermaid）

> **2026-12-15 更新：画板编辑器已由 AntV X6 换成 Excalidraw 0.18。** 下文关于 X6 编辑器、图元与连接桩的内容仅作历史参考；数据表、加密、同步、发布、Mermaid 部分仍然有效。
>
> - **数据**：`note_diagrams.kind` 新增 `excalidraw`（`scene` 为标准 `.excalidraw` JSON）。旧的 `x6` 画板照常显示预览，下次编辑时转换（`converters.ts` 的 `boardFromX6`），保存后才写回。
> - **同步归属**：沿用 `notes` 模块的 `note_diagram` 实体，载荷结构不变。旧版本应用不认识 `excalidraw` 类型，多端需一起升级。
> - **内置图形库**：`web/src/modules/notes/diagram/libraries/`。`basics.ts` 为自绘中文图形，`community/` 由 `scripts/build-diagram-libraries.mjs` 从 Excalidraw 官方社区库（MIT）生成。图形库是随程序打包的静态资源，不同步；Excalidraw 自带的「个人素材库」已隐藏，因为它没有接入持久化与同步。
> - **离线**：字体随程序打包到 `/excalidraw/fonts`，不访问 CDN。中文手写体只打包覆盖 GB 2312 的分片（共约 2.5 MB，完整为 13 MB），生僻字和繁体字用系统字体；界面语言只保留 zh-CN 与英文（见 `web/vite.config.ts` 的 `excalidrawAssets`）。

> **目标**：为 Dashbord 笔记模块打造兼具「飞书流程图/架构图级美观与顺手体验」与「极低资源占用、100% 离线自包含」的结构化绘图能力，专精**流程图、系统架构图、泳道图与 ER/关系图**，并与现有 Markdown 持久化、密码加密笔记、多端同步、独立 HTML 发布及移动端无缝打通。

---

## 1. 背景与核心设计决策

结合当前 Dashbord 笔记架构（React 19 + Tiptap 3 Markdown 编辑器、Go `go:embed` 单二进制部署、`notes` 多端同步仅同步数据库记录而不同步本地 `notes-assets/`、支持密码锁笔记与独立 HTML 发布），经选型对比（排除手绘白板向的 Excalidraw、需商业 License 的 tldraw 与体积 30–50 MB 的 Draw.io），确立以下最终方案：

| 维度 | 最终决策 | 关键考量 |
| :--- | :--- | :--- |
| **核心引擎** | **AntV X6 v3（纯 SVG 节点模式）+ `@dagrejs/dagre` 自动布局 + 完整 Mermaid 代码块** | X6 专为流程图/架构图/关系图而生（原生避障正交折线、四向连接桩、父子容器/泳道嵌套、ER 字段锚点、原生无损 SVG 导出）；纯框架无关内核零 React 19 兼容风险 |
| **离线与资源策略** | **全离线零外链**（无巨型手绘字体包，X6 + Dagre 整套仅 ~250 KB gzip，Mermaid 独立 chunk 懒加载）+ **阅读态 0 引擎内存** | 相比 Excalidraw 方案二进制体积降低一个数量级；平时浏览笔记只渲染静态矢量 SVG，打开全屏画板才动态加载 X6，关窗立即 `graph.dispose()` 释放内存 |
| **数据存储** | **Mermaid** 原生内联为 ```` ```mermaid ````；**X6 画板**存独立 `note_diagrams` 表（规范化图元 JSON + 预渲染纯 SVG），Markdown 放单行占位块 `<div data-diagram="id" ...></div>` | 源码模式清爽、阅读态零 JS 秒开、Go 服务端发布 HTML 直接内嵌无损矢量 SVG、无需 OSS 即可随 `notes` 多端同步 |
| **编辑交互** | 笔记内行内矢量 SVG 预览卡片 + 点击/双击弹出**全屏大画布**编辑；Mermaid 行内支持「预览 / 分屏 / 代码」切换 | 窄栏笔记里看图清爽、画大图视野宽敞；保证内存中同一时刻最多只存在 1 个 X6 `Graph` 实例 |
| **飞书感体验** | 自研轻量飞书风编辑器外壳：**悬停节点四向 `+` 号一键拉出下一节点并自动连线**、智能避障正交折线、一键自动美化排版、虚线分组/泳道拖入成组、ER 实体表卡片、内置模板与离线架构图标库、接入 `internal/ai` 生图 | 彻底告别白板类工具「画个流程图要反复切工具手动调线」的割裂感，界面风格与 Dashbord Tailwind 4 视觉 100% 统一 |
| **暗色模式** | 源数据按语义色板保存；编辑器画布与 SVG 预览随笔记亮/暗主题自动切换配色，卡片右上角提供「浅底/深底」临时切换 | 切暗色主题即时生效无需重开画板，兼顾自定义配色保真查看 |
| **安全与加密** | 加密笔记（`NoteLock`）关联的 `note_diagrams` 随同一笔记密码做同级 AES-256-GCM 封存 | 加锁/改密/解锁全链路事务联动，数据库绝不残留明文画板或 SVG |
| **画板贴图** | 画板支持插入图片节点时前端自动压缩为轻量 WebP 并设单图/总大小上限，随画板存库 | 无需图床即可多端同步不裂图，同时守住数据库与同步流量上限 |
| **发布与移动端** | 发布 HTML 全内嵌零 JS 矢量 SVG（含 Mermaid 预渲染）；移动端提供轻量只读 SVG + 全屏双指缩放灯箱（Mermaid 可编辑代码） | 独立 HTML 100% 离线矢量清晰；手机端省电省内存 |

---

## 2. 总体架构

```mermaid
flowchart TB
    subgraph FE["前端 web/src/modules/notes"]
        BE["BlockEditor (Tiptap 3)"]
        DB["DiagramBlock (行内 SVG 卡片)"]
        MB["MermaidCodeView (预览/分屏/代码)"]
        MODAL["DiagramEditorModal (全屏 Portal, 懒加载)"]
        X6["@antv/x6 v3 (纯 SVG 节点 + 内置插件, 独立 chunk)"]
        DAGRE["@dagrejs/dagre (一键自动排版)"]
        SHAPES["图形体系: 流程图 / 架构图标 / 分组泳道 / ER实体表"]
        SHELL["飞书风外壳: 左侧图形面板 + 悬浮样式条 + 悬停四向+续接"]
        MM["mermaid (独立 chunk, 视口懒加载)"]
        CONV["Mermaid / AI IR → X6 转换器"]
        AIUI["AI 绘图面板 (/ai-diagram + 选区菜单)"]
        PUB["PublishDialog (发布前 Mermaid 预渲染 SVG)"]
        MOB["mobile/NoteEditPage (只读 SVG 灯箱 + Mermaid 代码)"]
    end

    subgraph BE_GO["后端 Go"]
        MOD["internal/modules/notes/diagrams.go"]
        LOCK["internal/modules/notes/lock.go (同级 AES-GCM)"]
        REND["internal/modules/notes/render.go & rich.go"]
        EXP["internal/modules/notes/export.go & import.go"]
        AI["internal/ai/Service"]
        STORE["internal/store/notes_diagrams.go (SQLite)"]
        SYNC["internal/syncer/adapters/notes.go (note_diagram)"]
    end

    BE --> DB & MB & AIUI
    DB -- "点击编辑(按需 import)" --> MODAL
    MODAL --> SHELL --> X6 --> SHAPES & DAGRE
    MB -- "视口懒加载" --> MM
    MB -- "一键转可编辑画板" --> CONV --> MODAL
    AIUI --> MOD --> AI
    AIUI -- "直接进画板 / 插 Mermaid" --> CONV
    DB & MODAL --> MOD --> STORE
    MOD --> LOCK
    STORE -- "RecordSyncChange" --> SYNC
    PUB --> REND --> STORE
    MOB --> MOD
```

---

## 3. 数据模型与 Markdown 规范

### 3.1 SQLite 表结构：`note_diagrams`

新增文件 `internal/store/notes_diagrams.go`，在 `migrateNotes()` 中建表：

```sql
CREATE TABLE IF NOT EXISTS note_diagrams (
    id          TEXT PRIMARY KEY,              -- UUIDv4，作为同步 EntityID
    note_id     TEXT NOT NULL DEFAULT '',      -- 弱引用所属笔记 ID（不设硬外键，防同步乱序或级联误删）
    title       TEXT NOT NULL DEFAULT '',      -- 图表标题
    kind        TEXT NOT NULL DEFAULT 'x6',    -- 引擎标识：x6（预留未来扩展其他结构化图类型）
    scene_gz    BLOB,                          -- gzip 压缩后的规范化 X6 图数据 JSON（含 schemaVersion、cells、meta）
    preview_svg TEXT NOT NULL DEFAULT '',      -- 服务端清洗后的纯矢量 SVG 预览（阅读态与发布 HTML 直接复用）
    width       INTEGER NOT NULL DEFAULT 0,    -- 导出 SVG 原始宽（px），前端用于占位防布局抖动
    height      INTEGER NOT NULL DEFAULT 0,    -- 导出 SVG 原始高（px）
    lock_iter   INTEGER NOT NULL DEFAULT 0,    -- >0 表示随加密笔记密码封存
    lock_salt   BLOB,                          -- 复用所属笔记 salt
    lock_data   BLOB,                          -- AES-256-GCM 密文：封存 gzip({title, kind, scene, preview_svg})
    lock_aad    TEXT NOT NULL DEFAULT '',      -- AAD 绑定 ID（冲突副本/独立解锁透传）
    deleted_at  DATETIME,                      -- 软删除时间戳（配合回收站与同步墓碑）
    created_at  DATETIME NOT NULL,
    updated_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_note_diagrams_note ON note_diagrams(note_id);
CREATE INDEX IF NOT EXISTS idx_note_diagrams_updated ON note_diagrams(updated_at);
```

**图数据 JSON 规范（`scene`）**：
```json
{
  "schemaVersion": 1,
  "theme": "feishu",
  "direction": "LR",
  "cells": [
    {
      "id": "n1",
      "shape": "arch-node",
      "x": 120, "y": 160, "width": 160, "height": 56,
      "data": { "label": "API 网关", "subtitle": "Nginx / Envoy", "icon": "gateway", "palette": "blue" }
    }
  ]
}
```
- 只持久化语义化图元状态（位置、尺寸、层级/父子 `parent`、`shape`、`ports`、边端点/顶点/路由、`data` 业务属性），剥离 X6 渲染时生成的瞬态 DOM 属性与默认重复样式，常规 50 节点架构图 gzip 后仅 **2–4 KB**。
- **体积与安全上限常量**：
  - `maxDiagramTitle = 200`（字符）
  - `maxDiagramSceneRaw = 3 << 20`（解压后场景 JSON 上限 3 MiB）
  - `maxDiagramPreviewSVG = 1 << 20`（清洗后 SVG 上限 1 MiB）

### 3.2 Markdown 占位规范

1. **Mermaid 代码块**：严格标准 Markdown 围栏，源码模式与其他编辑器原生可读：
   ````markdown
   ```mermaid
   flowchart LR
       A["客户端"] --> B["API 网关"]
       B --> C[("主数据库")]
   ```
   ````
2. **X6 画板块**：遵循 [rich.go](file:///home/tp/Work/dashbord/internal/modules/notes/rich.go) 与 [attachmentNodes.tsx](file:///home/tp/Work/dashbord/web/src/modules/notes/attachmentNodes.tsx) 的单行 `div` 白名单规范：
   ```html
   <div data-diagram="550e8400-e29b-41d4-a716-446655440000" data-title="订单微服务架构图"></div>
   ```
   - `data-diagram` 校验正则：`^[A-Za-z0-9_-]{8,64}$`；
   - `data-title` 人类可读标题（同步/导出回退用）；
   - `data-height` 可选预览卡片高度（范围 `160..960`）。

### 3.3 画板内外部图片节点压缩策略

若用户在画板中插入「自定义图片节点」（如粘贴截图或 Logo）：
- 前端管线 `web/src/modules/notes/diagram/imageCompress.ts` 自动经离屏 `<canvas>` 等比缩放到最长边 ≤ 1600px，按质量阶梯（0.82 → 0.68 → 0.55）压成 `image/webp`；
- **单图上限**：300 KB；**单画板所有图片节点总计上限**：1.5 MB（超限明确提示用户缩小图片或改插正文图片块）；
- 压缩后的 DataURL 随 `image-node` 存库，无需配图床也能跨设备同步不裂图。

### 3.4 孤儿画板回收策略

- 笔记进入回收站时不立即硬删关联画板；仅在**回收站彻底清空（Purge）**或「笔记设置 → 附件与资源清理」中扫描无引用画板：
  - 引用源覆盖：未彻底删除的 `notes.content`、`note_revisions` 的 `content_gz`（保障历史版本回滚不裂图），以及加密笔记在 `note_sealed_assets` 中登记的 `diagram:<id>` 列表；
  - 创建不足 1 小时的画板豁免清理，防止编辑中误回收。

---

## 4. 安全与加密笔记（`NoteLock`）联动

### 4.1 同级密码加密

完全复用 [lock.go](file:///home/tp/Work/dashbord/internal/modules/notes/lock.go) 的密码派生与 `X-Note-Unlock` 会话机制（零面板主密钥参与）：

- 加密画板使用所属笔记的 `salt`、`iter`（600,000 轮 PBKDF2-SHA256）及解锁会话密钥 `key`，以 `AAD = "dashbord-note-diagram:" + diagramID`（或 `lock_aad`）对 `gzip(json{title, kind, scene, preview_svg})` 做 AES-256-GCM 加密写入 `lock_data`，清空明文 `title`、`scene_gz`、`preview_svg`。
- **全链路原子联动**：
  1. **已解锁加密笔记中新建/修改画板**：校验 `X-Note-Unlock` 对应 `note_id`，后端加密存库；
  2. **读取画板 / 预览**：`lock_iter > 0` 时必须携带有效 `X-Note-Unlock` 才解密返回，否则返回 `423 Locked`；
  3. **笔记上锁（`POST /notes/{id}/lock`）**：解析正文提取全部 `data-diagram` ID，**同一事务**封存正文与关联画板；
  4. **修改密码（`POST /notes/{id}/password`）**：同一事务旧密解封、新密重封正文与关联画板；
  5. **移除密码（`POST /notes/{id}/lock/remove`）**：同一事务解封正文与关联画板写回明文；
  6. **密文引用登记**：加密笔记保存时同步登记 `note_sealed_assets` 中的 `diagram:<id>`，防止孤儿清理误删加密画板。

### 4.2 SVG XSS 双重防护

由于纯 SVG 节点导出不含 `foreignObject`，清洗边界比 React Flow 等方案清晰得多：
- **前端**：导出 SVG 后过 `DOMPurify` SVG 严格配置（禁用 `<script>`、`<iframe>`、`<foreignObject>`、`<object>`、`<embed>`、`on*` 事件属性与外链 `http(s)://` 资源）；
- **后端**：`internal/modules/notes/svg_sanitize.go` 实现 XML token 级白名单清洗（仅放行安全矢量标签、内部 `#id` 引用与 `data:image/(png|jpeg|webp);base64,`），**所有入库与发布渲染的 SVG 均强制过服务端清洗**。

---

## 5. 多端同步与备份设计（严格对照 `AGENTS.md` §1）

### 5.1 同步归属决策

- **纳入现有 `notes` 同步模块**（`AGENTS.md` §1.1-1），新增实体类型 `note_diagram`，EntityID = `note_diagrams.id`。
- **明确排除项**（代码注释注明）：
  - 前端内存/IndexedDB 中的 Mermaid 渲染 SVG 缓存（可由正文再生）；
  - 画板编辑器视口临时态（缩放倍率、画布平移偏移、当前选中节点、右侧面板开关）。

### 5.2 八项清单逐项落实

1. **Outbox 写入钩子一致**：新建、更新、软删、彻底清除、上锁/改密/解锁重封等所有本地写操作均调用 `s.RecordSyncChange(store.SyncModNotes, "note_diagram", d.ID, deleted)`；与 `ExportAll` / `ExportEntity` / `sync_state` 的 `EntityID` 严格一致。
2. **严格防回环与规范化导出（二次同步 0 字节）**：
   - 新增 `s.SyncUpsertNoteDiagram(d)`、`s.SyncDeleteNoteDiagram(id)`，**严禁**调用 `RecordSyncChange`；
   - 导出 payload `noteDiagramPayload` 剔除 `updated_at` 等本地字段；`scene` 以确定性 key 排序后的纯 JSON 字符串（不依赖不定时间的 gzip header）参与同步序列化，确保双端收敛后二次同步 `Pushed == 0 && Pulled == 0`。
3. **跨模块弱引用与级联安全**：`note_diagrams.note_id` 无 SQLite 硬外键，不触发 `ON DELETE CASCADE`；同步合入允许悬空 `note_id`（画板早于笔记到达时仍可正常落库）。
4. **凭据与本机路径隔离**：无本机路径与凭据；加密画板仅同步 `lock_data` 密文。
5. **离线并发与确定性收敛**：
   - `ApplyRemote` 检测到 `base != nil && base.LocalDirty` 且实质内容分歧时，按 HLC 决定主记录胜出方，同时为败方生成**确定性冲突 ID** `uuid.NewSHA1(nsDiagramConflict, id + ":" + loserHash)` 的冲突画板副本并在冲突报告/笔记提示中保留，确保双端离线并发不静默丢图、也不反复生成重复副本。
6. **快照与整机备份往返**：完善 `NotesAdapter` 的 `ExportAll`、`ExportEntity("note_diagram", id)`、`ApplyRemote`、`RestoreSnapshot`，确保模块时间点回滚与整机备份按模块恢复后所有画板（含加密密文）完整还原。
7. **SSE 刷新与 UI 文案同步**：
   - 同步落盘复用 `emitModuleChanged(store.SyncModNotes)` 推送 `notes.changed`；
   - 前端 `DiagramBlock` 监听事件自动刷新 SVG 预览（若该画板正在弹窗编辑中则弹出非侵入提示，不覆盖未保存改动）；
   - 更新 [SyncSettingsPanel.tsx](file:///home/tp/Work/dashbord/web/src/components/SyncSettingsPanel.tsx) `MODULE_META.notes.include`，补充「流程图/架构图画板（含加密画板密文与内置贴图）」。
8. **同步回归测试**：新增 `internal/syncer/adapters/notes_diagrams_sync_test.go`，覆盖双向增删改、加密画板跨端解锁、乱序弱引用、双端离线并发冲突收敛、二次同步 0 字节防回环、以及快照/整机备份恢复往返。

---

## 6. 后端 API、AI 生图与发布导出

### 6.1 画板 CRUD 接口（`internal/modules/notes/diagrams.go`）

挂载于 [module.go](file:///home/tp/Work/dashbord/internal/modules/notes/module.go)：

| 方法与路径 | 说明 | 关键行为 |
| :--- | :--- | :--- |
| `POST /api/notes/diagrams` | 新建画板 | 入参 `{ note_id, title, kind, scene, preview_svg, width, height }`；加密笔记校验 `X-Note-Unlock` 并加密存库 |
| `GET /api/notes/diagrams/{did}` | 获取画板完整数据（供全屏编辑弹窗） | 返回 `{ id, note_id, title, kind, scene, preview_svg, width, height, updated_at }`；加密画板需 `X-Note-Unlock` |
| `GET /api/notes/diagrams/{did}/preview` | 仅获取轻量元数据与 SVG（供阅读卡片与移动端） | 不解压不传输 `scene_gz`，支持 `ETag` / `304` |
| `PUT /api/notes/diagrams/{did}` | 保存画板 | 校验大小上限 + 服务端 SVG 白名单清洗 + 可选 `expected_updated_at` 乐观锁 + 发送 `notes.changed` SSE |
| `DELETE /api/notes/diagrams/{did}` | 软删除画板 | 设置 `deleted_at` 并写同步 outbox |

### 6.2 AI 生成图表接口（`internal/modules/notes/ai_diagram.go`）

在 `notes.Module` 新增 `AI *ai.Service`，在 [main.go](file:///home/tp/Work/dashbord/cmd/dashbord/main.go) 注入 `notesMod.AI = aiSvc`：

- **`POST /api/notes/diagrams/ai-generate`**
  - 入参：
    ```json
    {
      "prompt": "电商订单从下单到支付回调、库存扣减与消息通知的系统架构图",
      "context_text": "可选：从当前笔记选中的段落",
      "target": "x6 | mermaid",
      "diagram_type": "auto | flowchart | architecture | swimlane | er | sequence",
      "current_source": "可选：已有 IR JSON 或 Mermaid 源码，用于对话式迭代修改",
      "note_id": "可选：校验 ai_exclude 隐私标记"
    }
    ```
  - **双目标生成（比单 Mermaid 更强）**：
    - `target = "x6"`（流程图 / 架构图 / 泳道图 / ER 图默认推荐）：让 AI 输出精简、强 Schema 校验的 **Diagram IR JSON**（`groups` 分组/泳道 + `nodes` 语义节点如 `gateway`/`service`/`db`/`cache`/`queue`/`decision`/`er-table` + `edges` 带标签关系），前端一键交由 **Dagre 自动排版**并直接载入 X6 画板——节点带图标、分组自动嵌套、配色协调、立即可拖拽修改！
    - `target = "mermaid"`（时序图 / 状态图 / 甘特图 / 简单文本图）：输出严格双引号包裹中文标签的 Mermaid 源码，前端 `mermaid.parse()` 校验失败时支持一键「AI 自动修复语法」。

### 6.3 发布独立 HTML 与 ZIP 导入导出

1. **发布独立 HTML（[render.go](file:///home/tp/Work/dashbord/internal/modules/notes/render.go)、[rich.go](file:///home/tp/Work/dashbord/internal/modules/notes/rich.go)）**：
   - `rich.go` 新增 `diagramBlockRe` 放行 `<div data-diagram="..." data-title="..." data-height="..."></div>`；
   - 后端查询 `note_diagrams`（加密笔记用 `X-Note-Unlock` 解密）直接内嵌 `<figure class="note-diagram"><svg>...</svg><figcaption>...</figcaption></figure>`；
   - `PublishDialog.tsx` 的 `beforePublish` / 发布请求附带前端预渲染的 `mermaid_svgs`（按源码 SHA-256 映射），后端清洗后直接替换 ```` ```mermaid ```` 为内嵌矢量 SVG；
   - 最终 HTML **0 外部脚本、100% 离线矢量清晰**，加密笔记连同内嵌 SVG 一起 AES-GCM 封存供 `unlock.js` 解密。
2. **ZIP 导出与导入（[export.go](file:///home/tp/Work/dashbord/internal/modules/notes/export.go)、[import.go](file:///home/tp/Work/dashbord/internal/modules/notes/import.go)）**：
   - 导出 ZIP 时将非加密画板同步写入 `diagrams/<id>.x6.json` 与 `diagrams/<id>.svg`；
   - 导入 ZIP 时识别 `diagrams/<id>.x6.json` 与 `.svg`，无损重建 `note_diagrams` 并写入同步 outbox。

---

## 7. 前端架构与「飞书感」结构化制图器设计

### 7.1 依赖与 Vite 分包（极简、零字体搬运插件）

在 [web/package.json](file:///home/tp/Work/dashbord/web/package.json) 仅需新增 **3 个纯 MIT 包**：
- `@antv/x6`（`^3.x`，v3 已统一内置 `Snapline` / `Selection` / `History` / `Keyboard` / `Transform` / `Clipboard` / `Export`，无需装一堆子包）
- `@dagrejs/dagre`（轻量分层自动布局，~30 KB gzip）
- `mermaid`（`^11.x`，完整 Mermaid 引擎）

在 [web/vite.config.ts](file:///home/tp/Work/dashbord/web/vite.config.ts) 配置独立分包：
- `/node_modules\/(@antv\/x6|@dagrejs\/)/` → `diagram-x6-vendor`（仅点击编辑画板时加载，~250 KB gzip）
- `/node_modules\/(mermaid|cytoscape|dagre|elkjs|khroma|stylis)\//` → `mermaid-vendor`（仅打开含 Mermaid 块的笔记且滚入视口时加载）
- 字体完全采用系统与 Dashbord 现有无衬线/中文/等宽字体栈，**100% 离线且零额外字体文件膨胀**。

### 7.2 模块目录规划

```text
web/src/modules/notes/diagram/
├── types.ts                # Diagram DTO、Diagram IR、色板与模板类型
├── api.ts                  # /api/notes/diagrams/* 与 ai-generate 封装
├── palette.ts              # 飞书风 8 组亮/暗双语义配色板（浅底填充 + 清晰描边 + 文本对比度）
├── shapes.ts               # 纯 SVG 节点与连线注册（流程节点、架构图标卡片、分组/泳道容器、ER实体表、图片节点、四向端口）
├── archIcons.ts            # 离线内置矢量架构 SVG 图标（客户端/浏览器/移动端/网关/LB/微服务/数据库/Redis/MQ/OSS/CDN/用户/云/防火墙）
├── layout.ts               # 基于 @dagrejs/dagre 的一键自动排版（支持 LR/TB 方向与分组容器尺寸自适应）
├── DiagramBlock.tsx        # Tiptap 3 原子块 + 行内 SVG 预览卡片（悬停栏、灯箱、导出 SVG/PNG、切浅/深底）
├── X6EditorModal.tsx       # 全屏飞书风编辑器（懒加载入口，关窗 dispose 释放内存）
├── X6CanvasToolbar.tsx     # 左侧精简图形面板 + 选中态顶部悬浮样式条 + 顶部标题/撤销/自动排版/模板/AI/保存栏
├── quickSpawn.ts           # 飞书核心手感：悬停节点四向「+」按钮，点击/拖拽一键生成下一节点并自动连线对齐
├── templates.ts            # 6 套开箱模板（标准流程图、微服务架构图、分层架构图、跨部门泳道图、ER 数据库关系图、时序图）
├── converters.ts           # Diagram IR → X6（+Dagre）、Mermaid(flowchart/er) → X6 转换器
├── imageCompress.ts        # 图片节点自动 WebP 压缩与配额校验
├── mermaidEngine.ts        # Mermaid 懒加载单例 + 飞书亮/暗双主题 + IntersectionObserver + LRU 缓存
├── MermaidCodeView.tsx     # CodeBlockView 的 mermaid 专享视图（预览/分屏/代码 + 「转为自由画板」按钮）
├── AiDiagramDialog.tsx     # AI 生成图表弹窗（一句话 / 选中段落 → 生成可编辑 X6 画板或 Mermaid）
└── LightboxViewer.tsx      # 桌面端与移动端共用的轻量 SVG 全屏缩放/双指捏合/拖拽查看器
```

### 7.3 「飞书感」核心交互与美学细化

1. **四大类纯 SVG 节点（全部零 `foreignObject`，无损导出纯 SVG）**：
   - **流程图图形**：开始/结束胶囊、流程圆角矩形、判断菱形、输入/输出平行四边形、文档波形、子流程、注释文本框；
   - **系统架构图形**：内置 15+ 离线矢量图标卡片（图标+主标题+副标题），例如「API 网关」「微服务」「PostgreSQL / MySQL 圆柱」「Redis 缓存」「消息队列」「对象存储」「CDN」「客户端/App」「第三方服务」；
   - **分组与泳道容器（基于 X6 `embedding`）**：
     - 虚线/浅底架构域分组框（VPC / K8s 集群 / 业务域），拖入节点自动成为子元素、拖分组框整体联动、双击顶部栏改名；
     - 水平/垂直泳道容器（带标题头、支持加减泳道列）；
   - **ER / 关系图实体表卡片**：
     - 表头（表名）+ 多行字段（主键 PK 标识、字段名、类型），每行两侧带独立连接桩（Port），连线支持 `1:1` / `1:N` / `N:M` 语义标签与端头符号。
2. **飞书标志性顺手交互**：
   - **悬停四向 `+` 号快速衍生（`quickSpawn.ts`）**：鼠标悬停任意节点，上下左右出现柔和蓝色小 `+` 按钮；点一下直接在对应方向按标准间距生成一个同风格新节点并自动用正交折线连上、立刻进入双击改字态！画 10 步流程图全程不用切一次工具；
   - **Manhattan 智能避障正交折线**：默认 `router: { name: 'manhattan' }` + `connector: { name: 'rounded', args: { radius: 8 } }`，拖动节点时折线自动绕开其他盒子、拐角圆润；也支持在悬浮样式条一键切直线 / 平滑贝塞尔曲线、切实线/虚线、双击连线加标签；
   - **智能对齐线与等距分布**：内置 `Snapline` 磁吸对齐 + 多选后悬浮条提供「左/中/右对齐、顶/中/底对齐、水平/垂直等距分布」；
   - **一键自动整理排版**：点击顶部「自动排版（横向 / 纵向）」，调用 `@dagrejs/dagre` 自动重新排布杂乱节点并自适应父分组框大小（纳入 `History` 栈，不满意 `Ctrl+Z` 一键撤销）；
   - **纯键盘效率**：双击画布空白快速建节点、双击节点直接原地编辑文字、`Ctrl/Cmd+C/V/D/Z/Y`、`Delete`、`Space+拖动` 平移、滚轮缩放、`F` 居中适配全图。
3. **精炼的 UI 外壳（拒绝 Visio 式堆砌）**：
   - **左侧窄面板（可折叠）**：仅按「常用流程 / 架构组件 / 容器泳道 / ER 关系」4 个分组展示清晰预览，支持拖拽上画布或单击插入；
   - **顶部极简栏**：图表标题输入框 + 撤销/重做 + 一键排版 + 模板库 + AI 生成 + 导出 SVG/PNG + 保存状态 + 完成退出；
   - **上下文悬浮样式条**：未选中时完全隐藏保持画布干净；选中节点/连线时在上方浮现小巧气泡条（8 色飞书色板、线型、箭头、字号、置于顶层/底层、删除），像飞书一样克制美观。
4. **暗色模式原生双语义渲染**：
   - 节点色板按语义名（`blue` / `green` / `teal` / `amber` / `rose` / `purple` / `slate` / `neutral`）存储，而非死写硬编码白底黑字；
   - 在暗色模式下编辑画布原生切换到深色语义色板；阅读态预览 SVG 可通过 CSS 变量或浅/深适配样式即时跟随主题，卡片右上角提供一键切回浅底查看。

### 7.4 编辑器入口、互转与移动端

- **斜杠命令（[slash.tsx](file:///home/tp/Work/dashbord/web/src/modules/notes/slash.tsx)）**：
  - `/diagram` / `/画板` / `/流程图` / `/架构图` / `/关系图` → 插入 X6 画板并弹出全屏编辑器（空画板居中显示快速模板/AI 起步浮条）；
  - `/mermaid` / `/文本绘图` → 插入 Mermaid 代码块并默认分屏预览；
  - `/ai-diagram` / `/ai绘图` → 打开 AI 绘图弹窗。
- **选区悬浮菜单（[BlockEditor.tsx](file:///home/tp/Work/dashbord/web/src/modules/notes/BlockEditor.tsx) `BubbleMenu`）**：新增「生成图表」，带入选中文段直出可编辑架构图/流程图。
- **Mermaid → X6 自由画板一键转换**：在 `MermaidCodeView` 工具栏点击「转为自由画板」，解析 `flowchart`/`graph`/`erDiagram` 节点、子图 `subgraph`（自动转为 X6 分组容器！）和边关系，经 Dagre 排版后直接进入 X6 全屏编辑，保存时可选「替换原 Mermaid 块」或「下方追加画板」。
- **移动端（[NoteEditPage.tsx](file:///home/tp/Work/dashbord/web/src/mobile/NoteEditPage.tsx)）**：画板默认只读轻量 SVG + 点击打开 `LightboxViewer` 双指缩放/平移查看，不加载 X6 chunk；Mermaid 支持预览与展开代码编辑。

---

## 8. 分阶段实施计划与验收标准

### Phase 1：后端存储、加密联动、API 与多端同步
- **交付文件**：
  - `internal/store/notes_diagrams.go`（建表、CRUD、`SyncUpsert*`/`SyncDelete*`、outbox、孤儿扫描）
  - `internal/modules/notes/svg_sanitize.go`（服务端 XML token 级 SVG 白名单清洗 + 单测）
  - `internal/modules/notes/diagrams.go`（画板 REST API + 加密校验）
  - `internal/modules/notes/lock.go`（加锁/改密/解锁事务联动画板）
  - `internal/syncer/adapters/notes.go`（`note_diagram` 同步、冲突收敛、快照/备份往返）
  - `internal/syncer/adapters/notes_diagrams_sync_test.go`（双设备同步回归测试）
  - `web/src/components/SyncSettingsPanel.tsx`（更新 `notes` 同步说明）
- **验收标准**：
  - `go test ./internal/store/... ./internal/modules/notes/... ./internal/syncer/...` 全绿；
  - 双设备同步二次同步 0 字节防回环；加密笔记上锁后数据库无明文画板字段。

### Phase 2：AntV X6 v3 飞书风结构化画板 + Mermaid 飞书主题
- **交付文件**：
  - `web/package.json`、`web/vite.config.ts`（接入 `@antv/x6`、`@dagrejs/dagre`、`mermaid` 与独立分包）
  - `web/src/modules/notes/diagram/*`（纯 SVG 图形体系、离线架构图标、悬停四向 `+` 续接、Manhattan 避障路由、分组/泳道、ER 实体表、Dagre 一键排版、6 套模板、WebP 贴图压缩、Mermaid 视口懒加载与飞书主题、灯箱）
  - `web/src/modules/notes/BlockEditor.tsx`、`CodeBlockView.tsx`、`slash.tsx`、`markdown.ts`
- **验收标准**：
  - 断网环境下新建流程图/架构图/泳道图/ER 关系图，所有图标、字体、排版、导出均 100% 离线工作，0 外链请求；
  - 阅读含图笔记时不加载 `diagram-x6-vendor` chunk；全屏画板关闭后 `graph.dispose()` 释放实例；
  - 悬停节点四向 `+` 号快速衍生节点、拖入分组自动嵌套、一键自动排版、明暗主题切换流畅稳定。

### Phase 3：AI 智能生图 + Mermaid 一键转 X6 画板
- **交付文件**：
  - `internal/modules/notes/ai_diagram.go`（`POST /api/notes/diagrams/ai-generate`，同时支持 X6 IR 与 Mermaid）
  - `cmd/dashbord/main.go`（注入 `notesMod.AI = aiSvc`）
  - `web/src/modules/notes/diagram/AiDiagramDialog.tsx`、`converters.ts`
- **验收标准**：
  - 一句话或选中笔记段落可直接生成带分组与图标的 X6 架构图/流程图，落画板即可拖改；
  - Mermaid 流程图/ER 图可一键转换为可拖拽的 X6 画板（含 `subgraph` 分组保留）。

### Phase 4：独立 HTML 发布、ZIP 往返、移动端与清理完善
- **交付文件**：
  - `internal/modules/notes/rich.go`、`render.go`（`<div data-diagram>` 与 `mermaid_svgs` 零 JS 矢量 SVG 内嵌）
  - `web/src/modules/notes/PublishDialog.tsx`（发布前自动预渲染 Mermaid SVG）
  - `internal/modules/notes/export.go`、`import.go`（ZIP 导出与导入画板无损往返）
  - `internal/modules/notes/cleanup.go`（孤儿画板扫描与清理集成）
  - `web/src/mobile/NoteEditPage.tsx`（移动端只读 SVG 灯箱验证）
- **验收标准**：
  - 发布的独立 `.html`（含普通与加密笔记）断网打开，X6 与 Mermaid 均清晰渲染、零外链脚本；
  - ZIP 导出再导入后画板可继续编辑；
  - 移动端阅读与双指缩放流畅无卡顿。

---

## 9. 风险评估与缓解预案

| 风险点 | 影响 | 缓解措施 |
| :--- | :--- | :--- |
| **X6 纯 SVG 节点多行中文文本换行与溢出** | SVG 原生 `<text>` 不自动折行，长中文节点标签易出框 | 在 `shapes.ts` 封装统一的中文/英文字符宽度估算与 `<tspan>` 自动折行 + 节点高度自适应工具（或节点双击改字时用浮层 `<textarea>` 覆盖编辑、提交时按测量结果重算尺寸与 `<tspan>`），确保画布内与导出 SVG 100% 像素一致 |
| **分组容器嵌套 + Dagre 自动排版联动** | `dagre` 复合图（compound graph）对多层嵌套与边避障偶有重叠 | 封装 `layout.ts` 先对同层子节点/顶层节点分层排布，再根据子元素包围盒自动重算父分组框 `padding` 与尺寸，并纳入 `History` 支持 `Ctrl+Z` 随时回退 |
| **Mermaid → X6 语法覆盖面** | Mermaid 图型众多，完整 AST 转换全部图型成本高 | 聚焦高频可编辑图型（`flowchart`/`graph` 含 `subgraph`、以及 `erDiagram`）做高质量原生矢量转换；时序图/甘特图等保留在 Mermaid 内编辑并给出清晰引导 |
| **历史版本回滚与画板一致性** | `note_revisions` 只存本机 Markdown 快照，不冗余存历史画板快照 | 孤儿清理保留所有仍被 `note_revisions` 引用的画板 ID，确保回滚历史 Markdown 仍能正常展示对应画板不裂图 |
