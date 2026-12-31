// 宿主按路由和方法统一实施设备能力限制，业务模块只处理已经授权的请求。
package apphost

import (
	"net/http"

	"dashbord/internal/features"

	wbfeatures "github.com/tp-life/workbench/features"
)

// capRules maps API routes to the host capability they need, enforced by the kernel CapGate.
// Patterns use chi syntax relative to /api: {param} matches one segment, a trailing /* matches the
// rest of the path. An empty method matches every method. TestCapRulesMatchRoutes keeps this table
// in step with the real router.
var capRules = []wbfeatures.CapRule{
	// 本机服务: the whole module acts on this host (systemctl, journalctl, docker, sudo config edits).
	capRule("", "/local/*", features.CapLocalServices),

	// 批量导入直接接收本机目录，不能假设它已经通过了扫描授权。两步必须分别校验文件访问能力。
	capRule(http.MethodPost, "/projects-hub/scan", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects-hub/import", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects-hub/import-local", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects-hub/remote/import", features.CapFileBrowser),
	// 密钥候选与克隆共用本机文件权限。即使只返回名称，也不能向受限会话枚举托管标识。
	capRule(http.MethodGet, "/projects-hub/ssh-key-choices/v1", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects-hub/{id}/clone", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects-hub/{id}/bind-local", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects-hub/{id}/open", features.CapProjectScripts),
	// 归档不需要本机执行权限，快进单列。批量预览含路径、命令和票据，须与写入采用相同权限。
	capRule(http.MethodPost, "/projects-hub/batch/pull", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/batch/preview", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/batch/apply", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/batch/result", features.CapProjectScripts),
	// 源码浏览会返回整个提交文件内容，沿用本机文件读取权限，不能依赖前端是否显示入口。
	capRule(http.MethodGet, "/projects-hub/{id}/git/source", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects-hub/{id}/git/compare/view", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects-hub/{id}/git/{op}", features.CapProjectScripts),
	// 单段操作规则不覆盖下一级预览。预览可能返回本机原件、命令或确认凭据，必须与对应写入使用相同权限。
	// 工作树清单、冲突进度、储藏列表与提交记录的只读请求仍可独立使用。
	capRule(http.MethodPost, "/projects-hub/{id}/git/discard/preview", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/git/stash/preview", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/git/worktrees/preview", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/git/history/preview", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/git/sequence/preview", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/git/stage", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/git/unstage", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/git/discard", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/git/commit", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/git/stash", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/git/branch", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/collab/prs/{number}/checkout", features.CapProjectScripts),
	// 新协议仍会在本机创建分支，沿用项目脚本能力限制。
	capRule(http.MethodPost, "/projects-hub/{id}/collab/prs/{number}/checkout/v2", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/scripts/run", features.CapProjectScripts),
	// 读取本机日志、定位文件和停止命令与运行使用同一宿主权限。
	capRule(http.MethodGet, "/projects-hub/{id}/console", features.CapProjectScripts),
	// 项目时间线和复盘读取同一份本机执行索引，权限必须与控制台一致。
	capRule(http.MethodPost, "/projects-hub/{id}/activity/scripts", features.CapProjectScripts),
	// 归档核对只允许读取已经授权的设备统计。服务和控制台互不代授，普通报告仍可独立生成。
	capRule(http.MethodGet, "/projects-hub/{id}/reports/active", features.CapProjectScripts),
	capRule(http.MethodGet, "/projects-hub/{id}/reports/services", features.CapLocalServices),
	capRule(http.MethodPost, "/projects-hub/{id}/console/file", features.CapProjectScripts),
	capRule(http.MethodGet, "/projects-hub/script-runs/{rid}", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/script-runs/{rid}/stop", features.CapProjectScripts),
	// 开发环境探测可执行本机工具，创建虚拟环境另需一次性确认。
	capRule(http.MethodPost, "/projects-hub/{id}/workflows/launch", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/workflows/{run}/cancel", features.CapProjectScripts),
	// 设备变量读取与保存和实际执行使用同一脚本权限，低权限界面不得探测凭据是否存在。
	capRule(http.MethodPost, "/projects-hub/{id}/run-profiles/inputs", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/run-profiles/launch", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/environment/check", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/environment/venv", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/release", features.CapProjectScripts),
	// 续办同样可能写入本机 Git 和外部平台，沿用发布权限。
	// 保存计划也要读取本机仓库，必须与执行入口同样核对脚本权限。
	capRule(http.MethodPost, "/projects-hub/{id}/release/plans", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/release/reconcile", features.CapProjectScripts),
	// 远端重试可触发构建和发布，预览与执行均需项目脚本权限。
	capRule(http.MethodPost, "/projects-hub/{id}/ci/runs/{rid}/actions/{step}", features.CapProjectScripts),
	// 手动触发与重试都可能启动发布，预览和确认使用同一权限。旧入口只返回升级提示。
	capRule(http.MethodPost, "/projects-hub/{id}/ci/dispatch/{step}", features.CapProjectScripts),
	// 本地检查可启动项目进程，预览、授权和回执读取共享同一能力边界。
	capRule(http.MethodPost, "/projects-hub/{id}/ci/check/{step}", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/release/v2", features.CapProjectScripts),
	capRule(http.MethodPut, "/projects-hub/{id}/ci/local/{file}", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/ci/templates/{tid}", features.CapProjectScripts),

	// Deploy: local filesystem, local key files, local builds.
	capRule("", "/fs/*", features.CapFileBrowser),
	capRule(http.MethodPut, "/hosts/{id}/local-key-path", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects/{id}/artifacts/import-local", features.CapFileBrowser),
	capRule(http.MethodGet, "/projects/{id}/ws/build", features.CapLocalBuild),

	// 实验室与旧题库共用代码执行权限。关闭时仍允许本机编辑、人工评阅和版本保存。
	capRule(http.MethodPost, "/practice/lab/run", features.CapCodeRunner),
	capRule(http.MethodPost, "/practice/problems/{slug}/run", features.CapCodeRunner),

	// Connectors: installing / controlling tools on this host, and its local shell.
	capRule(http.MethodPost, "/connectors/{id}/install", features.CapLocalInstall),
	capRule(http.MethodPost, "/connectors/{id}/service", features.CapLocalInstall),
	capRule(http.MethodPost, "/connectors/dynamic/{id}/service", features.CapLocalInstall),
	capRule(http.MethodPost, "/connectors/dynamic/{id}/install", features.CapLocalInstall),
	// Managed connectors (workbench-managed-v1): packages installed and run by the panel itself.
	capRule(http.MethodPost, "/connectors/managed/stage-archive", features.CapLocalInstall),
	capRule(http.MethodPost, "/connectors/managed/stage-github", features.CapLocalInstall),
	capRule(http.MethodPost, "/connectors/managed/install", features.CapLocalInstall),
	capRule(http.MethodPost, "/connectors/dynamic/{id}/managed", features.CapLocalInstall),
	capRule(http.MethodPut, "/connectors/dynamic/{id}/service-unit", features.CapLocalServices),
	capRule(http.MethodDelete, "/connectors/dynamic/{id}/service-unit", features.CapLocalServices),
	capRule("", "/x/proxyd/remote/terminal", features.CapLocalTerminal),

	// frpc on this machine.
	capRule(http.MethodPost, "/frp/clients/local", features.CapLocalFrpc),
	capRule("", "/frp/local/*", features.CapLocalFrpc),

	// The panel's own service unit.
	capRule(http.MethodPut, "/settings/autostart", features.CapAutostart),

	// Helper binaries and plugin dev paths on this host.
	capRule(http.MethodPut, "/rss/video/local-settings", features.CapToolBinaries),
	capRule(http.MethodPost, "/rss/video/ytdlp/update", features.CapToolBinaries),
	capRule(http.MethodPost, "/plugins/dev/link", features.CapToolBinaries),

	// 普通朗读和试听也可能拉起本机子进程，必须与显式启动、配置和下载安装共用权限。
	capRule(http.MethodPut, "/local-models/{id}/config", features.CapLocalInstall),
	capRule(http.MethodPost, "/local-models/tts/speech", features.CapLocalInstall),
	capRule(http.MethodPost, "/local-models/tts/preview", features.CapLocalInstall),
	capRule(http.MethodGet, "/local-models/{id}/check-update", features.CapLocalInstall),
	capRule(http.MethodPost, "/local-models/{id}/install", features.CapLocalInstall),
	capRule(http.MethodPost, "/local-models/{id}/import", features.CapLocalInstall),
	capRule(http.MethodPost, "/local-models/{id}/cancel", features.CapLocalInstall),
	capRule(http.MethodPost, "/local-models/{id}/start", features.CapLocalInstall),
	capRule(http.MethodPost, "/local-models/{id}/stop", features.CapLocalInstall),
	capRule(http.MethodPost, "/local-models/{id}/update", features.CapLocalInstall),
	capRule(http.MethodDelete, "/local-models/{id}", features.CapLocalInstall),
}

func capRule(method, pattern, capID string) wbfeatures.CapRule {
	return wbfeatures.CapRule{Method: method, Pattern: pattern, Cap: capID}
}

// capGate resolves rules for capabilityFor (tests); the App enforces capRules via WithCapRules.
var capGate = wbfeatures.NewCapGate(nil, capRules...)

// capabilityFor returns the capability an /api request needs, or "" for none.
func capabilityFor(method, apiPath string) string { return capGate.For(method, apiPath) }
