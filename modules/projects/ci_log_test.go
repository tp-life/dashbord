// 使用模块内的模拟平台复现日志尚未返回时更换凭据的顺序，不访问真实平台。
package projects

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestCILogChangedDuringRead 接收 t（测试上下文），无返回值。旧响应返回日志、允许缓存或以新凭据自动重试时失败。
func TestCILogChangedDuringRead(t *testing.T) {
	const base = "https://git.example.org"
	st, p := collabFixture(t, "", base)
	// setToken 接收 token（模拟凭据），无返回值。顺序提交独立账号更新，不持有跨平台调用的事务，写入失败终止。
	setToken := func(token string) {
		t.Helper()
		if _, err := st.UpdateGitAccount(p.GitAccountID, GitAccountInput{Name: "模拟平台", Provider: GitProviderGitLab, BaseURL: base, Token: token}); err != nil {
			t.Fatal(err)
		}
	}
	setToken("first-fixture")
	m := NewWithStore(st)
	source := ciSource(p, m.resolveProjectRemote(t.Context(), p))
	reads := 0
	// 接收 req（出站请求），返回旧身份可见的内容。先完成账号轮换再交付响应，固定复现交错次序，不依赖计时或网络。
	m.testTransport = rtFunc(func(req *http.Request) (*http.Response, error) {
		reads++
		if req.Method != "GET" || !strings.HasSuffix(req.URL.Path, "/jobs/42/trace") || req.Header.Get("PRIVATE-TOKEN") != "first-fixture" {
			t.Fatal("非预期作业或授权")
		}
		setToken("second-fixture")
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("old-visible"))}, nil
	})
	router := chi.NewRouter()
	m.Mount(router)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/ci/jobs/42/log?source="+source, nil))
	if w.Code != http.StatusConflict || reads != 1 || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "old-visible") {
		t.Fatalf("旧身份的日志未失效，状态 %d，读取次数 %d", w.Code, reads)
	}
}
