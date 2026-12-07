# 开发小工具箱（插件）· 设计方案

> 状态：✅ 已完成（2026-12-07）。原讨论稿 2026-12-04。
> 形态：**前端插件**，插件 ID `dev-toolbox`，源码放在 `examples/plugins/dev-toolbox/`。
> 规范：[`docs/plugins.md`](../plugins.md)。

## 1. 目标

1. 把 Go 后端开发中天天用到的小工具集中到工作台里，不用再到处找在线工具（也避免把 JWT、内部 JSON 贴到第三方网站）。
2. 作为插件系统的「真实用户」，验证页面、右侧面板、命令、设置、主题、多标签页这些能力。

## 2. 为什么适合做成插件

| 要求 | 插件能否满足 |
|---|---|
| 纯前端计算，不需要后端 | ✅ |
| 不需要网络 | ✅ `host_permissions` 为空 |
| 少量本机数据（最近输入、收藏） | ✅ `storage` + `localOnly` |
| 随时调出 | ✅ 右侧面板 |

所以它是插件系统最典型的使用场景，不需要占用内置模块的位置。

## 3. 工具清单

| 分类 | 工具 | 说明 |
|---|---|---|
| 数据转换 | **JSON → Go struct** | 嵌套结构生成具名类型；字段名转为驼峰并处理缩写（`ID`、`URL`、`HTTP`）；可选 `omitempty`、指针字段、`yaml` tag；数组元素类型取所有元素的合并结果；`null` 推断为 `*T` 或 `any` |
| | JSON / YAML / TOML 互转 | 任选两种格式双向转换；转换失败时标出出错的行 |
| | JSON 格式化 / 压缩 / 校验 | 可以按键排序；支持 JSONPath 查询 |
| 编码 | Base64（标准 / URL 安全）、URL、Hex、Unicode 转义 | 双向转换 |
| | **JWT 解析** | 解码 header / payload，`exp` / `iat` / `nbf` 转为本地时间并提示是否过期；**不验证签名**（界面上写明） |
| 时间 | **时间戳转换** | 秒 / 毫秒 / 纳秒自动识别；多时区同时显示；Go 的 layout 格式（`2006-01-02 15:04:05`）互转 |
| | **cron 表达式解释** | 支持 5 段和 6 段（带秒，robfig/cron 风格）；给出中文说明和接下来 5 次执行时间 |
| 文本 | **正则测试** | 使用 JS 正则引擎，同时提示与 Go `regexp`（RE2）不兼容的语法（如后向断言、反向引用） |
| | 文本对比 | 左右两栏行级 diff |
| | 大小写 / 命名风格转换 | camelCase、PascalCase、snake_case、kebab-case、SCREAMING_SNAKE |
| 生成 | UUID（v4 / v7）、ULID、随机字符串、密码 | 可以批量生成 |
| | 哈希 | MD5、SHA-1、SHA-256、SHA-512、HMAC（用 Web Crypto API；MD5 用纯 JS 实现） |
| 其他 | 数字进制转换、字节单位换算 | — |

## 4. 界面与贡献点

```json
{
  "id": "dev-toolbox",
  "name": "开发工具箱",
  "permissions": ["storage"],
  "host_permissions": [],
  "contributes": {
    "page": { "title": "工具箱", "icon": "code", "sub": "JSON / 编码 / 时间 / 正则…" },
    "right_dock": { "title": "工具箱", "icon": "code", "default_width": 420, "persistent": true }
  }
}
```

- **页面**：左侧按分类列出工具（用 `ctx.setPageNav` 放进 Dashbord 的二级侧栏），右侧是工具界面；地址 `#dev-toolbox/<工具 id>` 可以直接打开某个工具。
- **右侧面板**：顶部搜索框快速切换工具，默认显示收藏的工具；适合一边看代码一边转换。
- **智能识别**：在面板里粘贴内容时自动猜测类型（JWT、时间戳、Base64、JSON、cron），提示「用 xxx 打开」。
- 所有样式使用宿主提供的 `db-*` 类和设计变量，跟随深浅色主题。

## 5. 数据

| 键 | 内容 | 选项 |
|---|---|---|
| `favorites` | 收藏的工具 ID 列表 | 同步（体积很小，多设备共享收藏） |
| `recent:<tool>` | 每个工具最近一次的输入 | `localOnly`（可能包含 JWT 等敏感内容，不上传） |
| `prefs` | 各工具的选项（如 JSON → Go 是否加 `omitempty`） | 同步 |

- 设置（`settings_schema`）：默认时区列表、是否记住最近输入（关闭后不保存 `recent:*`）。
- 总量远小于 5 MB 的限额；`recent:*` 单个值截断到 64 KB。

## 6. 多端同步（AGENTS.md）

**归属：通过插件系统已有的 `plugins` 同步模块。** 不需要新增同步模块，也不需要改动同步引擎。

- 安装状态、启用状态、权限：由 `plugins` 模块同步（另一台设备显示「待下载」）。
- `favorites`、`prefs`：普通 KV，同步。
- `recent:*`：`localOnly`，**明确排除**（可能包含令牌等敏感输入，属于本机临时数据）。

## 7. 工程

- 第三方依赖（YAML、TOML、cron 解析、diff）用 esbuild 打包成单个 ESM 文件 `dist/index.js`；源码放在 `src/`，`manifest.json` 的 `entry` 指向 `dist/index.js`。打包后的大小目标 < 300 KB。
- 每个工具是一个独立模块（`src/tools/<id>.js`），导出 `{ id, title, category, mount(container, ctx) }`，新增工具只需要加一个文件并注册。
- 核心转换逻辑（JSON → Go struct、cron、时间戳识别）写成纯函数并加单元测试（Node 内置的 `node:test`）。
- 开发时用开发目录模式加载（`docs/plugins.md` §8），改完点「重新加载」。

## 8. 对插件系统的验证点

在开发过程中顺便检查，发现问题就回头修插件系统：
- 右侧面板拖宽、收起后保持挂载、窄窗口时以悬浮抽屉展开；
- `setPageNav` 与地址 `#dev-toolbox/<tool>` 双向联动；
- 深浅色主题切换；
- 两个标签页同时打开时，收藏通过 `storage.onChange` 同步；
- `localOnly` 的值确实没有进入同步数据（通过同步设置里的数据量统计确认）。

## 9. 实施步骤

1. 骨架：manifest、esbuild 打包、页面 + 右侧面板、工具注册机制、收藏。
2. 第一批工具：JSON → Go struct、JSON 格式化、时间戳、Base64 / URL、JWT。
3. 第二批：YAML / TOML 转换、cron、正则、UUID / ULID、哈希。
4. 第三批：文本对比、命名风格、进制与单位、粘贴时自动识别。

## 10. 风险

- **正则引擎不一致**：JS 正则与 Go RE2 有差异，界面上明确提示；以后可以考虑加一个后端接口用真正的 Go `regexp` 校验（那时需要改成内置功能或给插件宿主加能力，暂不做）。
- **打包体积**：只引入必要的库，按工具懒加载。
