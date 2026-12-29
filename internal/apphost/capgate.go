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

	// Projects: local scanning, cloning, git write ops, commands and external launchers.
	capRule(http.MethodPost, "/projects-hub/scan", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects-hub/import-local", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects-hub/remote/import", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects-hub/{id}/clone", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects-hub/{id}/bind-local", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects-hub/{id}/open", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/git/{op}", features.CapProjectScripts),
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
	capRule(http.MethodPost, "/projects-hub/{id}/release", features.CapProjectScripts),
	// 续办同样可能写入本机 Git 和外部平台，沿用发布权限。
	capRule(http.MethodPost, "/projects-hub/{id}/release/v2", features.CapProjectScripts),
	capRule(http.MethodPut, "/projects-hub/{id}/ci/local/{file}", features.CapProjectScripts),
	capRule(http.MethodPost, "/projects-hub/{id}/ci/templates/{tid}", features.CapProjectScripts),

	// Deploy: local filesystem, local key files, local builds.
	capRule("", "/fs/*", features.CapFileBrowser),
	capRule(http.MethodPut, "/hosts/{id}/local-key-path", features.CapFileBrowser),
	capRule(http.MethodPost, "/projects/{id}/artifacts/import-local", features.CapFileBrowser),
	capRule(http.MethodGet, "/projects/{id}/ws/build", features.CapLocalBuild),

	// Practice: compile & run user code.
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
