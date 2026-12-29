// 项目助手出口测试使用临时仓库和模拟模型，直接检查最终交给模型的请求，不依赖真实账号。
package projects

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/ai"
)

// captureAI 保留模拟服务收到的最后一次请求及调用次数，测试在同一协程顺序执行。
type captureAI struct {
	calls int
	last  ai.Request
	model string
}

// Configured 无参数，返回模拟模型是否启用，无异常。
func (c *captureAI) Configured() bool { return c.model != "" }

// Settings 无参数，返回测试模型的公开标识和空错误，用于模拟预览之后切换模型。
func (c *captureAI) Settings() (ai.Settings, error) {
	return ai.Settings{Provider: "fixture", Model: c.model}, nil
}

// Stream 接受上下文、最终模型请求和增量回调，返回固定任务数组及空错误，不进行网络访问。
func (c *captureAI) Stream(_ context.Context, req ai.Request, delta func(string)) (ai.Result, error) {
	c.calls++
	c.last = req
	delta(`[{"title":"建议任务"}]`)
	return ai.Result{Model: c.model}, nil
}

// aiPost 以 t（*testing.T）管理请求，m 为同一 *Module，route 是相对项目路由，body 为 JSON 可编码对象。
// 返回 HTTP 记录器，编码失败时终止。每次重新挂载路由以检查确认权确实归属于实例。
func aiPost(t *testing.T, m *Module, route string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	m.Mount(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/"+route, bytes.NewReader(raw)))
	return w
}

// TestProjectAIRequiresReview 使用 t（*testing.T）验证旧客户端不得隐式发送代码、日志或跨项目运行记录。
// 无返回值，任何未经本次确认的模型调用都会失败。
func TestProjectAIRequiresReview(t *testing.T) {
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "demo", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("TOKEN=fixture-private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package demo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "add", ".env", "main.go")
	m := NewWithStore(st)
	c := &captureAI{model: "fixture"}
	m.AI = c
	m.runs.byID = map[string]*ScriptRun{"other": {RunInfo: RunInfo{ID: "other", ProjectID: "unrelated"}, buf: []byte("foreign-log")}}
	for _, test := range []struct {
		action string
		body   any
	}{
		{"commit-message", map[string]string{}},
		{"diagnose", map[string]string{"source": "script", "run_id": "other"}},
		{"summary", map[string]int{"days": 7}},
		{"decompose-plan", map[string]string{"prompt": "需求"}},
	} {
		w := aiPost(t, m, p.ID+"/ai/"+test.action, test.body)
		if w.Code != http.StatusConflict || c.calls != 0 {
			t.Errorf("%s 未确认返回 %d，累计外发 %d", test.action, w.Code, c.calls)
		}
	}
}

// TestProjectAIReviewAndSend 用临时项目、模拟 CI 和模型检查预览、外发和重放。参数 t 管理测试生命周期。
// 无返回值。任何未授权字段、预览差异或重复调用都会失败；不请求外部 Git 平台或模型。
func TestProjectAIReviewAndSend(t *testing.T) {
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "public-demo", LocalDir: dir, Description: "项目简介\nTOKEN=fixture-private\n/Users/secret-dir"})
	if err != nil {
		t.Fatal(err)
	}
	repo := "org/demo"
	if _, err = st.UpdateProjectMeta(p.ID, ProjectMeta{GithubRepo: &repo}); err != nil {
		t.Fatal(err)
	}
	// write 接收相对文件名和测试正文（string），只写临时仓库；写入失败终止，无返回值。
	write := func(name, body string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("main.go", "package allowed\nAPI_KEY=fixture-private\n// /Users/secret-dir\n")
	write("second.go", "package never_selected")
	write(".env", "hidden-file-value")
	write(".hidden/file.go", "hidden-file-value")
	write("auth.pem", "hidden-file-value")
	fixtureGit(t, dir, "add", ".")
	write(".untracked", "hidden-file-value")
	write("new.go", "untracked-content")
	m := NewWithStore(st)
	c := &captureAI{model: "demo-model"}
	m.AI = c
	m.runs.byID = map[string]*ScriptRun{
		"own":     {RunInfo: RunInfo{ID: "own", ProjectID: p.ID, Command: "bad-command"}, buf: []byte("script-error\nAuthorization: Bearer fixture-private\n/Users/secret-dir")},
		"foreign": {RunInfo: RunInfo{ID: "foreign", ProjectID: "other"}, buf: []byte("foreign-log")},
		"short":   {RunInfo: RunInfo{ID: "short", ProjectID: p.ID}, start: 1, buf: []byte("truncated-log")},
	}
	// CI 仅接受当前仓库与指定作业，不回传真实凭据，其他路径返回不存在。
	var ciRequests atomic.Int32
	ci := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ciRequests.Add(1)
		if r.URL.Path != "/repos/org/demo/actions/jobs/42/logs" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("ci-error\nTOKEN=fixture-private"))
	}))
	defer ci.Close()
	m.gh.base = ci.URL
	m.gh.auth.fixed = "fixture-auth"
	// 显式绑定的账号尚未同步时，不能改用默认凭据请求其他身份可见的日志。
	unbound := *p
	unbound.GithubRepo = repo
	unbound.GitAccountID = "missing-account"
	if _, _, err = m.fetchCIJobLog(t.Context(), &unbound, 42); err == nil {
		t.Fatal("悬空账号被自动替换")
	}
	base := p.ID + "/ai/"
	// 无确认时不应触发带凭据的上游请求，即使作业标识合法。
	if w := aiPost(t, m, base+"diagnose", map[string]any{"source": "ci", "job_id": 42}); w.Code != http.StatusConflict || ciRequests.Load() != 0 {
		t.Fatalf("未确认时读取了 CI 或响应错误，状态 %d，请求数 %d", w.Code, ciRequests.Load())
	}
	for _, test := range []struct {
		action string
		body   map[string]any
		want   string
	}{
		{"commit-message", map[string]any{}, "main.go"},
		{"commit-message", map[string]any{"files": []string{"main.go"}}, "package allowed"},
		{"diagnose", map[string]any{"source": "script", "run_id": "own", "command": "bad-command", "log_tail": "forged-log"}, "script-error"},
		{"diagnose", map[string]any{"source": "ci", "job_id": 42, "log_tail": "forged-log"}, "ci-error"},
		{"summary", map[string]any{"days": 14}, "最近 14 天"},
		{"decompose-plan", map[string]any{"prompt": "拆分功能\nPASSWORD=fixture-private"}, "拆分功能"},
	} {
		before := c.calls
		route := base + test.action
		w := aiPost(t, m, route+"/preview", test.body)
		var preview struct{ Confirmation, Content, System, Model string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preview) != nil || preview.Confirmation == "" || !strings.Contains(preview.Content, test.want) || !strings.Contains(preview.Model, c.model) || c.calls != before {
			t.Fatalf("%s 预览不符合预期 %d %s", test.action, w.Code, w.Body.String())
		}
		for _, bad := range []string{"fixture-private", "fixture-auth", "secret-dir", "hidden-file-value", ".env", ".hidden", ".untracked", "auth.pem", "never_selected", "untracked-content", "bad-command", "foreign-log", "forged-log"} {
			if strings.Contains(w.Body.String(), bad) {
				t.Fatalf("%s 预览含禁止字段 %s", test.action, bad)
			}
		}
		if test.action == "commit-message" && test.body["files"] == nil && strings.Contains(preview.Content, "package allowed") {
			t.Fatal("默认附带了差异正文")
		}
		test.body["confirmation"] = preview.Confirmation
		sent := aiPost(t, m, route, test.body)
		if sent.Code != 200 || c.calls != before+1 || len(c.last.Messages) != 1 || c.last.Messages[0].Content != preview.Content || c.last.System != preview.System {
			t.Fatalf("%s 发送与预览不一致 %d %s", test.action, sent.Code, sent.Body.String())
		}
		if replay := aiPost(t, m, route, test.body); replay.Code != 409 || c.calls != before+1 {
			t.Fatalf("%s 重放未拒绝", test.action)
		}
	}
	if ciRequests.Load() != 2 {
		t.Fatalf("仅预览与首次发送可以读取作业，实际请求 %d 次", ciRequests.Load())
	}
	before := c.calls
	for _, run := range []string{"foreign", "short", "missing"} {
		w := aiPost(t, m, base+"diagnose/preview", map[string]any{"source": "script", "run_id": run, "log_tail": "forged-log"})
		if w.Code < 400 || strings.Contains(w.Body.String(), "foreign-log") {
			t.Fatal("错误接受日志来源", run)
		}
	}
	for _, name := range []string{".env", "auth.pem", "new.go", ".hidden/file.go", "*", "../main.go", ":(glob)*"} {
		if w := aiPost(t, m, base+"commit-message/preview", map[string]any{"files": []string{name}}); w.Code != 400 {
			t.Fatal("错误接受文件", name)
		}
	}
	// 用户确认前模型切换或已选源码变化，即便文件名相同也必须重新授权。
	for _, change := range []string{"model", "source", "scope"} {
		body := map[string]any{"files": []string{"main.go"}}
		w := aiPost(t, m, base+"commit-message/preview", body)
		var preview struct{ Confirmation string }
		if json.Unmarshal(w.Body.Bytes(), &preview) != nil || preview.Confirmation == "" {
			t.Fatal(w.Body.String())
		}
		switch change {
		case "model":
			c.model = "another"
		case "source":
			write("main.go", "package modified")
			fixtureGit(t, dir, "add", "main.go")
		case "scope":
			body["files"] = []string{"second.go"}
		}
		body["confirmation"] = preview.Confirmation
		if got := aiPost(t, m, base+"commit-message", body); got.Code != 409 || c.calls != before {
			t.Fatal("确认未随变化失效", change)
		}
	}
}

// TestAIReviewConcurrency 通过 t 同时消费同一授权并检查到期边界，无返回值。并发重复消费或到期后可用则失败。
func TestAIReviewConcurrency(t *testing.T) {
	var table aiReviews
	now := time.Now()
	var digest [32]byte
	token := table.check("", digest, now)
	var successes atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		// 每个协程无参数、无返回值。独立模拟一次并发发送，原子累加获准次数。
		go func() {
			defer wg.Done()
			if table.check(token, digest, now) != "" {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatal(successes.Load())
	}
	token = table.check("", digest, now)
	if table.check(token, digest, now.Add(5*time.Minute)) != "" {
		t.Fatal("过期确认仍可用")
	}
}
