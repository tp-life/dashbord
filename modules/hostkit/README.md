# hostkit（共享基础设施库）

`modules/hostkit` 是 Dashbord 各业务模块共享的纯基础设施包集合（如 `sshkit`、`hostcaps`、`gitops`、`model`、`wsx` 等），**不是独立的业务模块**（不实现 `module.Module`、无独立路由/数据表/同步状态）。

- 边界规则（由 `scripts/check-kernel-boundary.mjs` 强制保障）：
  - 业务模块可导入 `dashbord/modules/hostkit/...`；
  - `hostkit` 严禁导入任何业务模块或 `dashbord/internal/*` 宿主包。
- 业务模块全景契约请见 [docs/modules/OVERVIEW.md](../../docs/modules/OVERVIEW.md)。
