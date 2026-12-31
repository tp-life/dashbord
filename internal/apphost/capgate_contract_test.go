// 宿主受限路由在服务器模式下应先拒绝请求，不能进入实际命令或文件读取流程。
package apphost

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/crypto"

	"dashbord/internal/features"
	"dashbord/internal/store"
)

// TestServerModeCapGateContract403 用宿主路由验证服务器模式的能力限制。
// 参数 t 为测试上下文，无返回值，能力可用或请求未被拦截时断言失败。
func TestServerModeCapGateContract403(t *testing.T) {
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cip)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srv := New(st)
	srv.Profile = "server"
	srv.AllowExec = false
	srv.RequireAuth = false
	caps := features.NewCapabilities(true, false)
	for _, capID := range []string{
		features.CapLocalInstall,
		features.CapLocalServices,
		features.CapFileBrowser,
		features.CapProjectScripts,
		features.CapLocalBuild,
		features.CapCodeRunner,
		features.CapLocalTerminal,
		features.CapAutostart,
	} {
		caps.Register(capID, capID, true, nil)
	}
	srv.Capabilities = caps

	// 同时验证自检面板依赖的可用性与后端强制检查，避免显示与实际授权不一致。
	for _, capID := range []string{
		features.CapLocalInstall,
		features.CapLocalServices,
		features.CapFileBrowser,
		features.CapProjectScripts,
		features.CapLocalBuild,
		features.CapCodeRunner,
		features.CapLocalTerminal,
		features.CapAutostart,
	} {
		if srv.Capabilities.Available(capID) {
			t.Fatalf("expected capability %q to be unavailable in server mode with AllowExec=false", capID)
		}
		if err := srv.Capabilities.Check(capID); err == nil {
			t.Fatalf("expected Check(%q) error in server mode", capID)
		}
	}

	// 健康检查必须正常，才能排除路由启动失败导致所有请求均被拒绝的假阳性。
	h := srv.Router()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/health", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected /api/health 200, got %d", w.Code)
	}
	// 每种受限能力选取一条真实路径，包含动态参数、通配符和不同 HTTP 方法。
	for _, tc := range []struct{ method, path string }{
		{"POST", "/local-models/tts/speech"},
		{"POST", "/local-models/tts/preview"},
		{"PUT", "/local-models/neutts-mini-1/config"},
		{"GET", "/local-models/neutts-mini-1/check-update"},
		{"POST", "/local-models/neutts-mini-1/start"},
		{"GET", "/local/services"},
		{"POST", "/projects-hub/scan"},
		// 文件受限时应在解析目录、创建项目或发起克隆前拒绝请求。仅检查路由，不接触真实仓库。
		{"POST", "/projects-hub/import"},
		{"POST", "/projects-hub/import-local"},
		{"POST", "/projects-hub/remote/import"},
		{"GET", "/projects-hub/ssh-key-choices/v1"},
		{"POST", "/projects-hub/demo/bind-local"},
		{"POST", "/projects-hub/demo/clone"},
		{"POST", "/projects-hub/demo/open"},
		{"POST", "/projects-hub/demo/git/push"},
		// 使用具体操作名验证单段写入和多段预览。缺少能力时不应进入业务校验或生成确认凭据。
		{"POST", "/projects-hub/demo/git/stage"},
		{"POST", "/projects-hub/demo/git/unstage"},
		{"POST", "/projects-hub/demo/git/partial"},
		{"POST", "/projects-hub/demo/git/commit"},
		{"POST", "/projects-hub/demo/git/branch"},
		{"POST", "/projects-hub/demo/git/discard/preview"},
		{"POST", "/projects-hub/demo/git/discard"},
		{"POST", "/projects-hub/demo/git/stash/preview"},
		{"POST", "/projects-hub/demo/git/stash"},
		{"POST", "/projects-hub/demo/git/worktrees/preview"},
		{"POST", "/projects-hub/demo/git/worktrees"},
		{"POST", "/projects-hub/demo/git/history/preview"},
		{"POST", "/projects-hub/demo/git/history"},
		{"POST", "/projects-hub/demo/git/sequence/preview"},
		{"POST", "/projects-hub/demo/git/sequence"},
		{"POST", "/projects-hub/demo/scripts/run"},
		// 读取本机日志、定位文件和停止命令与运行使用同一宿主权限。
		{"GET", "/projects-hub/demo/console"},
		{"POST", "/projects-hub/demo/activity/scripts"},
		// 即使只返回汇总，服务器也不能用报告入口推断本机正在执行的工作。
		{"GET", "/projects-hub/demo/reports/active"},
		{"GET", "/projects-hub/demo/reports/services"},
		{"POST", "/projects-hub/demo/console/file"},
		{"GET", "/projects-hub/script-runs/demo-run"},
		{"POST", "/projects-hub/script-runs/demo-run/stop"},
		// 探测与修复均须在缺少项目命令能力时被宿主拒绝。
		{"POST", "/projects-hub/demo/workflows/launch"},
		{"POST", "/projects-hub/demo/workflows/demo-run/cancel"},
		// 设备变量读取与保存和实际执行使用同一脚本权限，低权限界面不得探测凭据是否存在。
		{"POST", "/projects-hub/demo/run-profiles/inputs"},
		{"POST", "/projects-hub/demo/run-profiles/launch"},
		{"POST", "/projects-hub/demo/environment/check"},
		{"POST", "/projects-hub/demo/environment/venv"},
		{"POST", "/projects-hub/batch/pull"},
		{"POST", "/projects-hub/demo/batch/preview"},
		{"POST", "/projects-hub/demo/batch/apply"},
		{"POST", "/projects-hub/demo/batch/result"},
		{"GET", "/projects-hub/demo/git/source"},
		{"POST", "/projects-hub/demo/git/compare/view"},
		{"POST", "/projects-hub/demo/collab/prs/12/checkout/v2"},
		// 保存计划也要读取本机仓库，必须与执行入口同样核对脚本权限。
		{"POST", "/projects-hub/demo/release/plans"},
		{"POST", "/projects-hub/demo/release/reconcile"},
		// 远端重试可触发构建和发布，预览与执行均需项目脚本权限。
		{"POST", "/projects-hub/demo/ci/runs/17/actions/confirm"},
		{"POST", "/projects-hub/demo/ci/dispatch/preview"},
		{"POST", "/projects-hub/demo/ci/dispatch/confirm"},
		{"PUT", "/projects-hub/demo/ci/local/build.yml"},
		{"POST", "/projects-hub/demo/ci/templates/go"},
		{"POST", "/projects-hub/demo/ci/check/launch"},
		{"POST", "/projects-hub/demo/release/v2"},
		{"GET", "/projects/demo/ws/build"},
		{"POST", "/practice/problems/demo/run"},
		// 实验室不可绕过宿主的服务端运行开关。
		{"POST", "/practice/lab/run"},
		{"GET", "/x/proxyd/remote/terminal"},
		{"PUT", "/settings/autostart"},
	} {
		request := httptest.NewRequest(tc.method, "http://127.0.0.1/api"+tc.path, nil)
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Errorf("%s %s 期望 403，实际 %d", tc.method, tc.path, response.Code)
		}
	}
}
