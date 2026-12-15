# 乔木封面设计 · Dashbord 前端插件

将 [joeseesun/qiaomu-cover-design-agy](https://github.com/joeseesun/qiaomu-cover-design-agy)（MIT）封装为 Dashbord 原生前端插件，无需额外后台进程。

## 核心特性

- **46 套封面模板 + 12 种平台比例预设 + 34 套按需中英文字库 + Fabric.js 自由画布 + 贴纸/图标素材包**
- **双入口无缝协同**：同时注册侧栏全页（`page`）与右侧辅助面板（`right_dock`），共享同一运行时——在笔记等其他页面展开右侧栏即可直接作图，切回全页时画布与撤销栈无损承接。
- **双层存储与多端同步**：
  - 设置、API 密钥（`storage:secret` 加密，受同步凭据开关保护）以及 ≤ 200 KB 的 `.qcover` / `.md` 工程存入 `ctx.storage`，自动随 Dashbord「前端插件」模块多端同步。
  - 按需下载的字库文件、图库缓存、AI 生图结果及 > 200 KB 大文件存入浏览器本机 IndexedDB，不占用 KV 同步配额。
- **内置 AI + 多模型兼容**：支持通过 `ai:invoke` 零配置使用 Dashbord 面板已配置的文本 AI，同时保留原版所有自定义模型 / 生图服务商配置（通过 `ctx.net.fetch` 走宿主代理，无 CORS 问题）。
- **浏览器导出联动**：支持导出自动下载、复制到剪贴板以及一键创建 Dashbord 封面笔记记录。

## 构建与打包

```bash
cd plugins/qiaomu-cover-design
npm install
npm run check   # 构建 dist/、打包 release/qiaomu-cover-design-0.1.0.zip 并运行单元测试
```

## 在 Dashbord 中安装

- **方式一（推荐 · 本地 `.zip` 安装）**：在 Dashbord 扩展中心 › 前端插件 › 上传本地 `.zip`，选择 `plugins/qiaomu-cover-design/release/qiaomu-cover-design-0.1.0.zip`。
- **方式二（开发目录热加载）**：在 Dashbord 扩展中心 › 前端插件 › 添加开发目录，填写 `plugins/qiaomu-cover-design/dist`（或 `plugins/qiaomu-cover-design`）。

## 浏览器前端插件边界说明

- **本机 Codex CLI / OAuth 本地回调端口**：纯前端插件无法拉起本机子进程或监听本地端口，请改用 API Key、Magpie 网关或内置的「Dashbord AI」。
- **本机任意目录图库**：在支持 File System Access API 的浏览器中可通过「选择文件夹」临时授权目录，或直接拖入/上传图片。

## 开源许可与致谢

- 上游项目：[joeseesun/qiaomu-cover-design](https://github.com/joeseesun/qiaomu-cover-design) / [joeseesun/qiaomu-cover-design-agy](https://github.com/joeseesun/qiaomu-cover-design-agy)（MIT）
- 详见本目录 [LICENSE](LICENSE) 与 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
