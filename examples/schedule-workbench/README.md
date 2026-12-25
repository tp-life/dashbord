# Workbench · 日程验证台 (`examples/schedule-workbench`)

本目录用于验证 **候选 1（`schedule` 日程、GTD 待办、远短期目标与今日规划模块）** 在**完全脱离原工程耦合**、仅依赖纯微内核底座（`pkg/workbench` + `@workbench/{sdk,ui,shell}`）的前提下，是否达到与现有 Dashbord 原生实现 1:1 一致的功能与交互水准。

## 核心架构特征

1. **业务代码可直接原样复用**：
   - 后端模块位于 `modules/schedule`（独立 `go.mod`，仅依赖 `pkg/workbench`、`chi/v5`、`uuid`，零引用 `dashbord/internal/*`）。
   - 前端模块位于 `modules/schedule/web`（`@workbench-modules/schedule`，仅依赖 `@workbench/{sdk,ui,shell}`、`react`、`lucide-react`，零引用 `web/src/*` 或其他兄弟模块）。
   - 装配层 `examples/schedule-workbench/web/src/main.tsx` 仅需 **5 行代码** 即可把整个复杂模块挂载到 `@workbench/shell`。
2. **与现有 Dashbord 100% 物理隔离并排对比**：
   - 默认监听地址：`http://127.0.0.1:9547`（现有主应用为 `:9527`，预览版为 `:9537`，StarterHub 为 `:9627`）。
   - 独立数据目录：`~/.schedule-workbench/schedule-workbench.db`（由 `_module_schema_versions` 独立管理全部 `schedule_*` 表）。
   - 独立会话 Cookie 与存储前缀：`schedule_workbench_session` / `schedule-workbench:`。

## 一键构建与启动对比

```bash
# 编译前端（Tailwind v4 + esbuild）与独立 Go 二进制 -> bin/schedule-workbench
make build-pilot

# 直接启动（访问 http://127.0.0.1:9547 与原版并排对比）
make run-pilot
```
