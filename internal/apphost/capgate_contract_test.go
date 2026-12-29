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
		{"POST", "/projects-hub/demo/scripts/run"},
		{"POST", "/projects-hub/demo/collab/prs/12/checkout/v2"},
		{"POST", "/projects-hub/demo/release/v2"},
		{"GET", "/projects/demo/ws/build"},
		{"POST", "/practice/problems/demo/run"},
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
