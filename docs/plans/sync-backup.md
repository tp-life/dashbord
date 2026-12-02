# 多端同步与备份恢复

> 状态：已实现 · 2026-12-02

## 1. 目标与边界

1. **多客户端选择性同步**：在多台运行 Dashbord 的电脑之间，按用户手动勾选的模块自动同步核心数据（笔记、日程、阅读状态、行情、机器与 SSH 密钥库、proxyd 代理信息、Tailscale 组网配置）。
2. **低成本且稳定**：以**独立私有 Cloudflare R2（兼容 S3）**作为默认后端，零服务端运维，通过冷热分库、压缩与硬性空间配额将云端占用长期控制在 R2 10 GB 免费额度的一小部分（默认上限 512 MB）。
3. **同步即灾备**：同一套加密存储同时提供**按设备分片增量同步**、**模块历史快照（防误删回滚）**和**按设备整机加密备份（新机按模块一键恢复）**。
4. **独立配置与端到端加密**：同步存储配置彻底独立于笔记图床（`notes.image_store`）；所有同步与备份载荷在本地经独立同步口令端到端加密后上传，支持凭据类数据安全同步。
5. **无回环、确定性收敛**：彻底消除客户端互相处理后的乒乓回写与假冲突，真并发冲突在所有设备上收敛到完全一致的结果。
6. **解决阅读库膨胀**：将 RSS 文章正文与 AI 翻译缓存从主库 `dashbord.db` 拆入独立缓存库 `cache.db`，配合压缩与增量空间回收，保证主库常年轻量。

不做：
- 不对接手机第三方协议（CalDAV / FreshRSS / Obsidian Sync），只面向 Dashbord 客户端之间同步。
- 不直接同步整份 `dashbord.db`（避免本机服务、本机 `master.key` 密文、通知流水与大缓存污染其他设备）。
- 不私自读取并上传本机 `~/.ssh/` 磁盘私钥文件（`key_file` 仅同步归一化路径，托管私钥必须由用户显式加入密钥库）。
- 不依赖额外常驻 VPS 作为主同步链路（后端抽象为 `SyncBackend`，未来按需可扩展其他存储）。

---

## 2. 总体架构与 R2 对象布局

### 2.1 分层架构

```text
┌──────────────────────────────────────────────────────────────────────┐
│                      设置 · 同步与备份 UI / API                       │
│   独立 R2 配置 · 同步口令 · 7 模块手动开关 · 空间配额 · 恢复中心        │
└──────────────────────────────────┬───────────────────────────────────┘
                                   │
┌──────────────────────────────────▼───────────────────────────────────┐
│                    Sync Engine (internal/syncer)                     │
│  HLC 逻辑时钟 · 三路基线比对 · Outbox 防抖 · 压缩+E2EE · 配额与 GC     │
└───────┬──────────────────────────┬───────────────────────────┬───────┘
        │ 模块适配器（可插拔）      │                           │
┌───────▼──────────┐    ┌──────────▼──────────┐    ┌───────────▼───────┐
│  个人数据适配器   │    │   运维/网络适配器    │    │  SyncBackend      │
│  notes / rss     │    │  hosts+ssh_keys     │    │  objstore (S3/R2) │
│  schedule/market │    │  proxyd / tailscale │    │  Put/Get/List/Del │
└──────────────────┘    └─────────────────────┘    └───────────────────┘
```

### 2.2 独立存储配置（与笔记图床彻底分离）

笔记图床（`app_settings["notes"].image_store`）面向公开读（`PublicACL` / 公开域名）；同步与备份必须使用**严格私有桶（Private Bucket）**和独立 API Token，存放在单独的 `app_settings["sync"]`（本地加密），不提供公开读选项。

底层复用并扩展 `internal/objstore/s3.go`（零 SDK SigV4），在现有 `Put` / `Delete` 基础上补齐：
- `Get(ctx, key) ([]byte, error)`
- `Head(ctx, key) (ObjectInfo, error)`
- `List(ctx, prefix, startAfter) ([]ObjectInfo, error)`（S3 `ListObjectsV2`）

### 2.3 R2 桶对象布局

采用 **「按设备分片增量日志（Per-Device Append-Only Logs）+ 不可变历史快照 + 按设备整机备份」** 布局，在无事务的对象存储上彻底规避并发写覆盖：

```text
<prefix>/                                      # 默认 dashbord-sync/
├── meta.json                                  # 协议版本、KDF 参数、加密口令校验块
├── sync/                                      # ① 跨设备双向同步区（共享状态层）
│   └── <module>/                              # notes | schedule | rss | market | hosts | proxyd | tailscale
│       ├── snapshots/
│       │   ├── 20261201T000000Z_<devA>.enc    # 不可变快照（新机冷启动 + 历史时间点回滚）
│       │   └── 20261202T000000Z_<devB>.enc
│       └── logs/
│           ├── <device_A>/
│           │   ├── 00000001.enc               # 设备 A 独占前缀，永远只追加不覆盖其他设备
│           │   └── 00000002.enc
│           └── <device_B>/
│               └── 00000001.enc
└── backups/                                   # ② 按设备完整灾备区（含该机完整可恢复配置）
    └── <device_id>/
        ├── 20261201T040000Z_full.enc          # 整机加密快照（不含 cache.db、artifacts、logs）
        └── 20261202T040000Z_full.enc
```

---

## 3. 端到端加密（E2EE）与凭据安全

1. **与单机 `master.key` 解耦**：每台机器的 `~/.dashbord/master.key` 各不相同，不能直接复用。同步与备份使用用户单独设定的**同步口令（Sync Passphrase）**，在本地通过 `PBKDF2-SHA256`（600,000 轮 + 桶级 32 字节随机盐）派生 32 字节加密密钥；同步口令本身不上传云端，在本地仅用本机 `master.key` 加密保存于 `app_settings["sync"]`。
2. **口令校验头（防写脏桶）**：首次初始化桶时写入 `meta.json`，包含 `version`、`kdf`、`salt` 和一段用派生密钥加密的固定校验明文（`verifier`）。另一台新设备接入该桶时，先用输入口令解密 `verifier`——失败立即拒绝接入，避免错密钥污染桶数据。
3. **载荷封装格式**：`明文 JSON → gzip 压缩 → AES-256-GCM 加密`（12 字节随机 Nonce + 密文 + 16 字节 Tag），GCM `AAD` 绑定 `protocol_version + object_key`，防止云端对象被恶意替换或跨路径挪用。
4. **凭据加密同步独立开关**：
   - 在同步设置中提供显式开关 `sync_credentials`（开启后，所有敏感凭据随模块和备份一并在本地经 E2EE 加密上云；关闭时，仅同步非敏感结构字段，不上传密码与私钥）。
   - 受该开关控制的敏感字段：`hosts.password`、`hosts.key_content`、`hosts.sudo_password`、`ssh_keys.private_key`、`ssh_keys.passphrase`、以及（若进入整机备份的）`connectors` 凭据。
   - **例外**：单篇密码锁定笔记的 `lock_salt / lock_iter / lock_data` 本身已由笔记独立密码二次加密，不依赖 `master.key`，默认随笔记模块直接同步。
5. **口令轮换**：若用户修改同步口令，以新密钥重写 `meta.json` 与各模块最新快照，并清理旧密钥加密的历史增量日志；其他设备下次同步时检测到 `key_epoch` 变更会暂停并提示输入新口令。

---

## 4. 冲突排除与防回环机制

同步系统的核心目标是消除两类问题：**假冲突（互相处理引发的乒乓回写）**与**真并发冲突（离线同时修改同一实体）**。通过 4 条机制保证数学级收敛：

### 4.1 防回环（Ping-Pong Elimination）
1. **写入来源隔离（No Re-Emit）**：本地业务写入产生 `sync_outbox` 记录；同步引擎将远端变更合入本地 SQLite 或写入 proxyd 时，显式标记为 `source = sync`，**只更新业务表与 `sync_state` 基线，绝不产生新的 Outbox 记录**。
2. **规范化内容哈希（Canonical Hash）**：推送前将实体序列化为键名有序、剔除运行态/排版噪声的规范化结构并计算 `SHA-256`。只有 `current_hash != base_hash` 时才判定为有效本地改动。对于 proxyd 这类导入再导出可能改变 YAML 键序或缩进的外部工具，可彻底杜绝虚假回写。

### 4.2 混合逻辑时钟（HLC）与全序判决
每条变更携带全序逻辑时间戳 `HLC = (wall_ms, counter, device_id)`：
- 本地生成新变更时：`wall_ms = max(now_ms, last_hlc.wall_ms)`，同毫秒则 `counter++`。
- 收到远端变更时，将本地时钟推进至 `max(local_hlc, remote_hlc)`，克服多台电脑系统时钟偏差。
- 任意两笔并发变更按 `(wall_ms, counter, device_id)` 字典序比较，在全网任意设备上**胜负判定 100% 唯一且一致**。

### 4.3 三路基线比对（Three-Way Check）
每个被同步实体在本地 `sync_state` 记录基线 `base_hash / base_hlc` 和 `local_dirty`。拉取远端更新 `remote` 时固定走 `Pull → Merge → Push` 顺序：

| 本地状态 | 远端相对基线状态 | 处理动作 |
|---|---|---|
| `!local_dirty` | 有变更 | 无冲突，直接合入 `remote`，刷新 `base`（不回推） |
| `local_dirty` | `remote_hash == local_hash` | 无冲突（双方改成同一结果），对齐 `base`，清除 `local_dirty` |
| `local_dirty` | 无变更 | 无冲突，推送本地变更 |
| `local_dirty` | `remote_hash != base_hash && != local_hash` | **真并发冲突**，执行模块确定性合并策略 |

### 4.4 确定性收敛（Deterministic Convergence）
无论设备 A 先处理 B 的日志，还是设备 B 先处理 A 的日志，所有模块合并算法都满足**交换律与幂等性**：两端独立计算出的最终状态完全一致，绝不会二次触发反向同步。

---

## 5. 七个可选同步模块的规格

所有 7 个模块均在设置页提供独立手动开关；每个模块只同步**状态层**，绝不同步可再生缓存或本机环境绑定项。

### 5.1 总览表

| 模块 ID | 名称 | 同步内容（状态层） | 排除内容（不同步） | 主键策略 | 真并发冲突策略 |
|---|---|---|---|---|---|
| `notes` | 笔记 | 笔记树、标题、图标、Markdown 正文、置顶、排序、锁定笔记密文（`lock_*`）、排版设置 | 本地图片文件（`notes-assets/`）、`note_publish_targets` | UUID | 元数据字段级 LWW；**正文生成确定性冲突副本** |
| `schedule` | 日程 | 事件标题、描述、起止时间、全天、地点、重复规则、提前提醒、逻辑关联 `note_id`/`project_id` | 本机弹窗流水 | UUID | 字段级 HLC LWW |
| `rss` | 阅读 | 订阅源列表、阅读外观与保留设置、**收藏文章快照**、近 30 天已读状态 | **普通文章 HTML 正文**、未收藏 AI 缓存、ETag / 抓取错误计数 | 订阅源：`uuid5(kind, url)`；文章状态：`uuid5(feed_key, guid)` | 订阅源字段级 LWW；`read` 与 `starred` 独立 HLC（同毫秒 `true` 优先） |
| `market` | 行情 | `market_watchlist`、分组与排序、`market_note_links`、`market_alerts`、`MarketSettings` | 内存行情/K 线缓存 | 自选：`ref`；关联：`(ref, note_id)`；预警：UUID | 字段级 HLC LWW；预警 `triggered` 单调优先 |
| `hosts` | 机器与密钥 | `hosts` 静态配置、分组、跳板机、主机指纹 `host_key_fp`、`ssh_keys` 密钥库；开凭据开关时含加密密码/私钥 | 探活运行态（`status`/`cpu`/`mem`/`disk`/`uptime`/`last_checked_at`/`installed_tools`）、**本机 `key_file` 磁盘文件** | UUID（`hosts` / `ssh_keys`） | 字段级 HLC LWW；`key_file` 走 `~/` 归一化 + 本机路径覆盖 |
| `proxyd` | proxyd 代理 | 订阅源、手动节点、策略组、自定义规则、规则集 URL、去广告、`tailscale_compat.control_hosts` | `api-listen`/`api-secret`、TUN/系统代理/局域网共享、端口映射、远程隧道 `keyfile` 与节点身份 | 按子集合键（`name` / 规范化节点标识） | **按子集合独立合并**；同行并发按 HLC LWW；下发本机走 `import/preview` |
| `tailscale` | Tailscale 组网 | `login_servers`、`headscale_user`、`headscale_host` | `binary`（macOS/Linux 路径）、`privilege`、`target`、Tailscale 客户端本机登录态与私钥 | 固定单例 + 服务器地址集合 | `login_servers` 带墓碑集合合并；单字段 HLC LWW |

### 5.2 关键模块设计细则

#### 笔记冲突副本防爆炸机制
- 仅当同一篇笔记的正文在两端同时离线修改时触发冲突副本。
- 比较 `(hlc, device_id)`：胜者保留原 `note_id`；败者内容由冲突检测逻辑以**确定性 ID** `uuid5(note_id + ":" + loser_hlc)` 生成新笔记，标题为 `<原标题> (冲突副本 · <设备名> <MM-DD HH:mm>)`，挂在同一 `parent_id` 下。
- 因为两端算出的主笔记与副本 ID 完全相同，副本不会在同步后二次分裂；同步引擎在 `sync_conflicts` 记录一条提示，方便用户在界面一键比对并清理。

#### 跨模块外键弱化
- `schedule_events.note_id`、`schedule_events.project_id` 等跨模块引用不再依赖 SQLite 硬外键（或同步合入时允许悬空逻辑 ID），避免只勾选同步「日程」未勾选「笔记/项目」时因外键约束导致同步失败。

#### 机器（`hosts`）与 SSH 密钥库（`ssh_keys`）
为兼顾「多台服务器共用一把私钥」和「不上传本机私有磁盘密钥」两种场景：
1. **新增轻量 SSH 密钥库（`ssh_keys`）**：
   - 录入一次名称、私钥 PEM、可选 passphrase、自动计算公钥指纹；多台主机可将 `auth_type` 设为 `managed_key` 并引用 `ssh_key_id`。
   - 同步到 R2 时每把共享密钥只存一份加密载荷，轮换一处全机生效，新电脑开箱即连。
2. **保留 `key_file` 本机安全模式**：
   - 绝不自动读取磁盘 `~/.ssh/` 文件上传。
   - 同步 `key_path` 时自动将当前用户家目录前缀归一化为 `~/`（`sshkit` 已支持 `expandHome`）。
   - 新增本地表 `host_local_overrides(host_id, local_key_path)`，允许另一台机器为某台主机指定**仅本机生效的私钥路径覆盖**，绝不回推云端；若目标机缺失对应私钥文件，UI 给出温和提示而非报错阻断同步。
3. **零破坏兼容**：现有 `password` 和 `key_content` 保持原样，在开启 `sync_credentials` 后随主机一起 E2EE 加密同步。

#### proxyd 代理子集同步流程
- **导出与提取**：通过 `GET /api/config/export` 获取当前 YAML，在同步适配器中解析出代理白名单子集（订阅、手动节点、策略组、规则、规则集、去广告、`control_hosts`），拆分为子集合实体并计算规范化哈希。
- **合并与安全下发**：远端代理变更拉取合并后，**不直接盲目覆盖正在运行的网络守护进程**：
  - 默认模式（**预览确认**）：将合并后的代理片段与本机非同步字段（`api-listen`、`api-secret`、TUN、端口、远程隧道等）拼装为完整 YAML，调用 `POST /api/config/import/preview` 生成变更摘要并推送 `sync.proxyd_pending` 提示，用户点击「确认应用」后再调用 `POST /api/config/import`（应用失败或异常可直接走 proxyd 自带的 `/api/config/history` 回滚）。
  - 可选模式（**自动应用**）：用户显式勾选后，无冲突的代理子集变更可直接应用并立刻刷新本地 `base_hash`。

---

## 6. 阅读（RSS）冷热分库与数据库防膨胀

为避免 RSS HTML 正文和 AI 翻译把主库 `dashbord.db` 撑到数 GB（影响备份体积、WAL 体积与单连接写入延迟），在同步落地前先将阅读存储做冷热分离：

1. **物理双库分离**：
   - **`~/.dashbord/dashbord.db`（主库，常年几 MB ~ 几十 MB）**：保留 `rss_feeds`、`rss_articles` 的轻量索引元数据（`id, feed_id, guid, url, title, title_zh, author, published_at, sort_at, image, audio, summary, read, starred, created_at, updated_at, deleted_at`）以及收藏文章快照表 `rss_starred_snapshots`（仅存 `starred=1` 文章的压缩正文，保证换机后收藏文章永不丢失）。
   - **`~/.dashbord/cache.db`（缓存库，可随时清空重建，永不进同步与备份）**：存放大体积正文表 `rss_article_bodies(article_id PRIMARY KEY, content_gz BLOB, full_content_gz BLOB, full_error TEXT, updated_at DATETIME)` 与 `rss_article_ai(article_id, kind, content_gz BLOB, model, created_at)`。
2. **正文压缩**：HTML 正文与 AI 译文写入 `cache.db` 前统一 `gzip` 压缩存 `BLOB`（典型压缩比 4:1 ~ 6:1，磁盘占用减少 75%~85%）。
3. **增量空间回收**：`cache.db` 初始化开启 `PRAGMA auto_vacuum = INCREMENTAL`；每次执行 `PruneRSS` 删除过期文章后，调用 `PRAGMA incremental_vacuum(200)` 将空闲页真正归还文件系统，解决 SQLite 只涨不缩问题。
4. **未读正文超期裁剪**：保留现有 `MaxArticlesFeed = 500` 上限，同时对超过 `retention_days`（或 2×`retention_days`）的未读非收藏文章清理 `cache.db` 中的正文 BLOB，仅保留主库标题与链接（点开时可按需重抓网页全文）。
5. **平滑迁移**：首次启动检测到旧版 `dashbord.db` 的 `rss_articles` 含非空 `content / full_content` 或 `rss_article_ai` 行时，在事务中批量压缩迁移至 `cache.db`，清空主库旧正文列后对 `dashbord.db` 执行一次 `VACUUM` 立即瘦身。

---

## 7. R2 10 GB 空间控制与自动 GC

目标：常规个人多设备使用，云端总占用长期维持在 **10 ~ 200 MB**，绝不触碰 10 GB 免费红线。

1. **写入防抖与变更合并**：本地修改触发 5 秒防抖窗口，将连续编辑（如笔记打字）合并为一个增量包再上传，减少 R2 Class A 写入次数和碎文件数量。
2. **单对象体积守卫**：打包前检查单条实体未压缩大小（例如单篇笔记上限 2 MiB，若检测到内嵌 Base64 大图直接提示改用图床并跳过该条阻塞），防止单条异常数据撑爆配额。
3. **无变化跳过备份**：定时整机备份前计算本地全量内容指纹，与上一次 `backups/<device_id>/` 指纹一致时直接跳过，不重复占用空间。
4. **自动压缩与 GC 策略（可配置）**：
   - **快照压缩（Compaction）**：当某模块 `logs/` 下累计增量包超过 50 个或 1 MB 时，触发一次新快照生成。
   - **日志清理**：已被最新快照覆盖且早于保留期（默认 14 天）的 `logs/` 增量包自动删除。
   - **GFS 历史快照保留**：`sync/<module>/snapshots/` 默认保留「近 7 天每天 1 份 + 近 4 周每周 1 份」（约 11 份）。
   - **整机备份上限**：`backups/<device_id>/` 默认每台设备仅保留最新 **5 份**，超限自动删除最旧份。
5. **硬性空间配额与熔断**：
   - 配置项 `quota_mb`（默认 **512 MB**，范围 128 MB ~ 8192 MB）。
   - 每次同步后缓存并汇总桶内对象体积（按 `sync/<module>` 与 `backups/<device>` 分类统计）。
   - **≥ 80%**：写入面板通知中心并高亮空间条，提示清理旧快照。
   - **≥ 100%**：先自动执行一次激进 GC（清理全部已覆盖日志和多余旧备份，始终保底保留每个模块和每台设备的最新 1 份快照）；若仍超额则暂停新上传并明确告警，绝不静默超额扣费。

---

## 8. 本地数据库变更（SQLite）

### 8.1 同步基础设施表（`dashbord.db`）

```sql
-- 每个实体的同步基线状态（用于三路比对与回环消除）
CREATE TABLE IF NOT EXISTS sync_state (
    module      TEXT NOT NULL,
    entity_type TEXT NOT NULL,
    entity_id   TEXT NOT NULL,
    base_hash   TEXT NOT NULL DEFAULT '',
    base_hlc    TEXT NOT NULL DEFAULT '',
    field_hlcs  TEXT NOT NULL DEFAULT '{}', -- 字段级 HLC JSON（支持字段合并的模块使用）
    local_dirty INTEGER NOT NULL DEFAULT 0,
    deleted     INTEGER NOT NULL DEFAULT 0,
    updated_at  DATETIME NOT NULL,
    PRIMARY KEY (module, entity_type, entity_id)
);

-- 本机已消费的远端各设备增量日志游标
CREATE TABLE IF NOT EXISTS sync_cursors (
    module           TEXT NOT NULL,
    remote_device_id TEXT NOT NULL,
    last_seq         INTEGER NOT NULL DEFAULT 0,
    last_snapshot    TEXT NOT NULL DEFAULT '',
    updated_at       DATETIME NOT NULL,
    PRIMARY KEY (module, remote_device_id)
);

-- 本地待推送变更队列（仅由用户操作写入，同步合入不写入）
CREATE TABLE IF NOT EXISTS sync_outbox (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    module      TEXT NOT NULL,
    entity_type TEXT NOT NULL,
    entity_id   TEXT NOT NULL,
    hlc         TEXT NOT NULL,
    deleted     INTEGER NOT NULL DEFAULT 0,
    created_at  DATETIME NOT NULL
);

-- 同步冲突记录（如笔记冲突副本、proxyd 待预览差异）
CREATE TABLE IF NOT EXISTS sync_conflicts (
    id          TEXT PRIMARY KEY,
    module      TEXT NOT NULL,
    entity_type TEXT NOT NULL,
    entity_id   TEXT NOT NULL,
    copy_id     TEXT NOT NULL DEFAULT '',   -- 笔记冲突副本 ID
    summary     TEXT NOT NULL DEFAULT '',
    resolved    INTEGER NOT NULL DEFAULT 0,
    created_at  DATETIME NOT NULL
);
```

### 8.2 SSH 密钥库与本机覆盖表（`dashbord.db`）

```sql
CREATE TABLE IF NOT EXISTS ssh_keys (
    id              TEXT PRIMARY KEY,
    name            TEXT NOT NULL,
    private_key_enc TEXT NOT NULL DEFAULT '',
    passphrase_enc  TEXT NOT NULL DEFAULT '',
    fingerprint     TEXT NOT NULL DEFAULT '',
    created_at      DATETIME NOT NULL,
    updated_at      DATETIME NOT NULL,
    deleted_at      DATETIME
);

-- 仅本机生效的 key_file 路径覆盖，绝不参与同步
CREATE TABLE IF NOT EXISTS host_local_overrides (
    host_id        TEXT PRIMARY KEY,
    local_key_path TEXT NOT NULL DEFAULT '',
    updated_at     DATETIME NOT NULL
);
```

### 8.3 现有业务表补充列
- 统一补齐软删除墓碑列 `deleted_at DATETIME` 与 `updated_at DATETIME`（`notes`、`schedule_events`、`rss_feeds`、`rss_articles`、`market_watchlist`、`market_note_links`、`market_alerts`、`hosts`）；普通业务查询统一过滤 `deleted_at IS NULL`。
- `hosts` 新增 `ssh_key_id TEXT NOT NULL DEFAULT ''`（配合 `auth_type = 'managed_key'`）。
- `app_settings` 新增独立行 `key = 'sync'`（AES-256-GCM 加密），存放 R2 存储配置、同步口令、本机 `device_id`/`device_name`、7 个模块开关、凭据同步开关、配额与保留策略。

---

## 9. 后端模块与接口

新增 `internal/syncer`（核心同步引擎、HLC、加密封装、GC 与备份恢复）及模块接口挂载 `/api/sync/*`；SSH 密钥库挂载于 `/api/deploy/ssh-keys/*`。

| 接口 | 说明 |
|---|---|
| `GET·PUT /api/sync/settings` | 读写独立同步配置（`secret_key` 与 `passphrase` 永不回传明文，仅回 `has_secret` / `has_passphrase`） |
| `POST /api/sync/test` | 测试独立 R2 桶连通性、权限与 `meta.json` 口令校验 |
| `POST /api/sync/init-passphrase` | 首次初始化桶加密校验头或在新设备绑定校验口令 |
| `GET /api/sync/status` | 当前同步状态、各模块上次同步时间、待推送数、未解决冲突数、云端空间占用明细 |
| `POST /api/sync/run` `{modules?: []}` | 立即触发全部已启用模块或指定模块的一次 `Pull → Merge → Push` |
| `GET /api/sync/conflicts` / `POST /api/sync/conflicts/{id}/resolve` | 查看与标记已处理冲突（含跳转笔记冲突副本） |
| `GET /api/sync/proxyd/pending` / `POST …/apply` / `POST …/dismiss` | 查看远端合并后的 proxyd 代理变更预览 diff、确认应用或忽略 |
| `GET /api/sync/snapshots?module=` / `POST /api/sync/snapshots/restore` | 列出某模块的历史不可变快照并按时间点回滚 |
| `GET /api/sync/backups` / `POST /api/sync/backups` | 列出云端各设备的整机备份 / 立即创建本机整机加密备份 |
| `POST /api/sync/backups/restore` `{key, modules: []}` | 从指定设备的整机备份中**按模块勾选恢复** |
| `POST /api/sync/gc` | 手动立即执行一次日志与旧版本空间回收 |
| `GET·POST·PUT·DELETE /api/deploy/ssh-keys` | SSH 密钥库增删改查（私钥永不回传前端，只返回指纹与名称） |

SSE 事件（复用 `/api/events/stream`）：
- `sync.status`：同步开始/完成/失败与空间占用变化
- `sync.conflict`：产生新的笔记冲突副本或需人工关注项
- `sync.proxyd_pending`：收到远端 proxyd 代理配置更新待预览确认

---

## 10. 前端交互（设置 → 同步与备份）

遵循 `DESIGN.md` 规范，在现有「设置」中新增独立分栏 **「同步与备份」**（不放进笔记设置，彻底与图床分离）：

1. **顶部状态与空间卡片**
   - 连接状态（`Pill`）、上次同步时间、**R2 空间占用条**（`StatTile` meter，如 `18.4 MB / 512 MB`，点击可展开各模块与备份区体积明细）。
   - 主操作：`立即同步`；次操作：`立即备份`、`清理旧版本`。
2. **独立存储与加密配置卡片**
   - 存储预设（默认 Cloudflare R2，兼容 S3/COS/OSS/MinIO）、Endpoint、Bucket、Region、Prefix、AccessKey、SecretKey + `测试连接`。
   - **同步口令**输入与校验状态提示（明确说明“口令仅存本地、忘记无法找回云端密文”）。
   - 本机名称（如 `MacBook-公司`）、自动同步开关与定时拉取间隔（默认 5 分钟）。
3. **手动选择同步模块卡片**
   - 7 个模块各自独立 `Switch`（`SettingRow`），逐行写明**同步内容**与**排除内容**，右侧显示该模块最近同步状态：
     - `笔记` / `日程` / `阅读` / `行情` / `机器与 SSH 密钥` / `proxyd 代理`（附「收到变更时：预览确认 / 自动应用」选项）/ `Tailscale 组网`
   - 单独一行醒目的 `Switch`：**`凭据加密同步`**（控制密码、SSH 密钥库等敏感字段是否经同步口令加密同步）。
   - 取消勾选任一模块时说明：仅停止同步，不删除本地已有数据与云端历史快照。
4. **空间控制与恢复中心卡片**
   - 空间配额上限（默认 512 MB）、日志保留天数、快照保留规则、每设备备份份数。
   - **待处理提醒**（如有）：笔记冲突副本直达链接、proxyd 代理变更「预览 diff 并应用」弹窗。
   - **恢复中心**：两个标签页——「模块时间点回滚」（选模块与历史快照）与「整机备份恢复」（选源设备备份，用复选框勾选要恢复的模块，执行前用 `Dialog` 明确说明影响范围并自动先做一次本地预备份）。
5. **机器模块补充**
   - 「机器」页面新增「SSH 密钥库」管理入口；编辑主机认证方式支持 `密码` / `托管密钥（密钥库）` / `本机私钥文件（支持本机路径覆盖）` / `粘贴私钥文本`。

---

## 11. 分期实施路线与验收要点

按风险从低到高分 4 期落地，每期独立可测、可交付：

1. **第一期：阅读模块冷热分库（`cache.db`）**
   - 拆分 `rss_article_bodies` 与 `rss_article_ai` 至 `cache.db`，正文 gzip 压缩，开启 `auto_vacuum=INCREMENTAL`，新增 `rss_starred_snapshots` 与旧库自动平滑迁移。
   - *验收*：旧库升级后文章与 AI 翻译零丢失；主库 `dashbord.db` 体积大幅下降；Prune 后 `cache.db` 文件大小可实际回落。
2. **第二期：独立 R2 同步内核、加密与设置页骨架**
   - 扩展 `internal/objstore/s3.go`（`Get`/`Head`/`List`/`Delete`）；实现 `internal/syncer`（HLC、E2EE 封装、`meta.json` 校验、按设备分片日志、快照、空间配额与 GC）；新增独立「同步与备份」设置页与模块勾选开关。
   - *验收*：独立配置完全不触碰 `notes.image_store`；错误口令被拦截；达到配额阈值自动 GC 与熔断；用内存 Mock ObjectStore 跑通双客户端模拟同步。
3. **第三期：4 个个人数据模块适配器（`notes`、`schedule`、`rss`、`market`）**
   - 补齐软删除墓碑与 Outbox 钩子；实现确定性冲突副本、自然键去重、跨模块弱引用。
   - *验收*：双客户端离线并发编辑同一笔记→两端收敛为完全一致的主笔记 + 同一份冲突副本（不产生 4 份）；A 标已读 + B 收藏无互相覆盖；同步合入后二次同步上传 0 字节（零回环）。
4. **第四期：运维网络适配器（`ssh_keys`+`hosts`、`proxyd`、`tailscale`）与恢复中心**
   - 新增 SSH 密钥库与 `host_local_overrides`；实现 `hosts` 配置层同步（过滤探活字段）、`proxyd` 代理子集拆分合并与 `import/preview` 确认流、`tailscale` 接入配置同步；补齐按时间点回滚与整机按模块恢复 UI。
   - *验收*：proxyd 重复导入导出规范化哈希不变（零乒乓）；`key_file` 不上传磁盘私钥且本机覆盖不回推；新空实例输入 R2 + 口令可完整恢复勾选模块与旧机备份。
