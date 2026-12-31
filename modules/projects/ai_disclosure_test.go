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

// interruptedAIInput 在服务端开始读取请求体时模拟另一窗口停止项目。由当前请求串行触发，无共享锁或后台定时器。
type interruptedAIInput struct {
	*strings.Reader
	stop func()
}

// Read 接收 dst（字节缓冲区），返回写入字节数或底层读取错误。只在第一段请求到达时撤销原代次。
func (in *interruptedAIInput) Read(dst []byte) (int, error) {
	if in.stop != nil {
		in.stop()
		in.stop = nil
	}
	return in.Reader.Read(dst)
}

// TestAssistantStopWhileDecoding 接收 t（*testing.T），无返回值。每种取材入口在解码期间撤销时都必须先拒绝旧请求。
// 通过读取回调串行改变现场，避免依赖网络速度、睡眠或调度顺序。候选接口也不能在撤销后进入参数校验或外部读取。
func TestAssistantStopWhileDecoding(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "本轮私有资料", LocalDir: newFixtureRepo(t)})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	client := &captureAI{model: "fixture"}
	m.AI = client
	owner := "first"
	// 接收模拟 HTTP 请求，返回当前身份字符串，无错误。身份只在读取回调中切换。
	m.DraftOwner = func(*http.Request) string { return owner }
	router := chi.NewRouter()
	m.Mount(router)
	// reject 接收路由、原始 JSON 字符串及读取时的变更回调，无返回值。请求必须读到变更位置且不产生预览、候选或外发。
	reject := func(route, raw string, change func()) {
		t.Helper()
		body := &interruptedAIInput{strings.NewReader(raw), change}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/"+p.ID+"/ai/"+route, body))
		if body.stop != nil || w.Code != http.StatusConflict || strings.Contains(w.Body.String(), p.Name) ||
			strings.Contains(w.Body.String(), "confirmation") || strings.Contains(w.Body.String(), `"items"`) || client.calls != 0 {
			t.Fatal("解码期间撤销后仍签发或交付了旧范围", route, w.Code)
		}
	}
	// 无参数及返回值。只撤销本机代次，不更新项目版本，确保项目时间戳不能掩盖漏检。
	stop := func() { st.aiRuns.cancel(p.ID) }
	// 无参数及返回值。身份切换和项目级停止分别覆盖，确保单独任一变化均能阻止取材。
	changeOwner := func() { owner = "second" }
	for _, route := range []string{"ask/preview", "commit-message/preview", "diagnose/preview", "decompose-plan/preview", "summary/preview", "report-polish/preview", "commits", "commit-files", "materials"} {
		const raw = `{"project":true,"question":"列出范围","days":7,"prompt":"列出范围","field":"next","text":"待核对"}`
		reject(route, raw, stop)
		reject(route, raw, changeOwner)
		owner = "first"
	}
	// 无参回调模拟上传期间完整停用并恢复模块，无返回值。确认已登记的读取被取消、停用期间无法新取材，
	// 旧上传在恢复后也不能补签。正常预览仍由下方用例验证，避免全部拦截造成误判。
	defer m.Stop()
	reject("summary/preview", `{"days":7}`, func() {
		inFlight, release := st.aiRuns.register(t.Context(), p.ID)
		defer release()
		m.Stop()
		paused, done := st.aiRuns.register(t.Context(), p.ID)
		defer done()
		if inFlight.Err() == nil || paused.Err() == nil {
			t.Fatal("停用期间仍可登记或继续读取")
		}
		for _, path := range []string{"ai/context", "tasks/t/workspace?handoff=1"} {
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/"+path, nil))
			if response.Code != http.StatusConflict || strings.Contains(response.Body.String(), p.Name) {
				t.Fatal("停用期间仍可读取助手或交接窗口", path, response.Code)
			}
		}
		if got := aiPost(t, m, p.ID+"/ai/summary/preview", map[string]int{"days": 7}); got.Code != http.StatusConflict {
			t.Fatal("停用期间仍可申请新的模型预览", got.Code)
		}
		m.Start()
	})
	// 无参修改项目说明，无返回值。只改项目版本，不依赖停止代次，写入失败时立即终止。
	reject("summary/preview", `{"days":7}`, func() {
		p.Description = "上传期间修改"
		if _, err := st.UpdateProject(p.ID, *p); err != nil {
			t.Fatal(err)
		}
	})

	// 第二个身份的确认恰好出现在第一个身份开始上传的请求内。不能在解码后根据新身份重新认领这份确认。
	owner = "second"
	got := aiPost(t, m, p.ID+"/ai/summary/preview", map[string]int{"days": 7})
	var preview struct{ Confirmation string }
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &preview) != nil || preview.Confirmation == "" {
		t.Fatal("未能建立对照预览", got.Code)
	}
	owner = "first"
	raw, err := json.Marshal(map[string]any{"days": 7, "confirmation": preview.Confirmation})
	if err != nil {
		t.Fatal(err)
	}
	reject("summary", string(raw), changeOwner)
}

// TestAIRequestAmbiguity 接收 t（*testing.T），无返回值。重复的选择、嵌套版本及尾随对象必须在取材前拒绝，错误不得回显正文。
func TestAIRequestAmbiguity(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "唯一选择"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	client := &captureAI{model: "fixture"}
	m.AI = client
	router := chi.NewRouter()
	m.Mount(router)
	for _, raw := range []string{
		`{"project":false,"Project":true,"question":"fixture-private"}`,
		`{"project":true,"question":"fixture-private","que\u0073tion":"覆盖"}`,
		`{"pages":[{"id":"a","id":"b"}],"question":"fixture-private"}`,
		`{"session":{"revision":"a","Revision":"b"},"question":"fixture-private"}`,
		`{"project":true,"question":"fixture-private"} {"confirmation":"extra"}`,
		"null",
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/"+p.ID+"/ai/ask/preview", strings.NewReader(raw)))
		if w.Code != 400 || strings.Contains(w.Body.String(), "fixture-private") || client.calls != 0 {
			t.Fatal("未拒绝多义请求或返回原文", w.Code)
		}
	}
}

// TestAIProjectChangeDuringRecheck 接收 t（*testing.T），无返回值。模拟外部取材已成功、项目说明恰好修改，过时的授权不得启动模型。
func TestAIProjectChangeDuringRecheck(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "发送前复核"})
	if err != nil {
		t.Fatal(err)
	}
	client := &captureAI{model: "fixture"}
	checked := false
	// 无参数，返回固定的有效登录状态，无错误。排除身份切换造成的提前拒绝。
	sameOwner := func() bool { return true }
	// 接收模型调用上下文，返回外部资料仍有效。项目写入串行完成，失败终止测试，不借助外部撤销信号。
	recheck := func(ctx context.Context) bool {
		checked = true
		p.Description = "复核期间修改"
		if _, err := st.UpdateProject(p.ID, *p); err != nil {
			t.Fatal(err)
		}
		return ctx.Err() == nil
	}
	approved := approvedAI{LLMStreamer: client, store: st, project: p.ID, version: p.UpdatedAt, generation: st.aiRuns.generation(p.ID),
		expires: time.Now().Add(time.Minute), sameOwner: sameOwner, recheck: recheck}
	if _, err := approved.Stream(t.Context(), ai.Request{}, nil); err == nil || !checked || client.calls != 0 {
		t.Fatal("外部复核没有阻止过期版本发送", err)
	}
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
	var appended atomic.Bool
	// 接收模拟平台响应与作业请求，无返回值。只改变选区后的文字，检验旧选区能否误用于新版本。
	ci := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ciRequests.Add(1)
		if r.URL.Path != "/repos/org/demo/actions/jobs/42/logs" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("outside-selection\nci-error\nTOKEN=fixture-private"))
		if appended.Load() {
			_, _ = w.Write([]byte("\nnext-stage"))
		}
	}))
	defer ci.Close()
	m.gh.base = ci.URL
	m.gh.auth.fixed = "fixture-auth"
	// 显式绑定的账号尚未同步时，不能改用默认凭据请求其他身份可见的日志。
	unbound := *p
	unbound.GithubRepo = repo
	unbound.GitAccountID = "missing-account"
	if _, _, err = m.readJobSnapshot(t.Context(), &unbound, ciSource(&unbound, m.resolveProjectRemote(t.Context(), &unbound)), 42); err == nil {
		t.Fatal("悬空账号被自动替换")
	}
	base := p.ID + "/ai/"
	// 无确认时不应触发带凭据的上游请求，即使作业标识合法。
	if w := aiPost(t, m, base+"diagnose", map[string]any{"source": "ci", "job_id": 42}); w.Code != http.StatusConflict || ciRequests.Load() != 0 {
		t.Fatalf("未确认时读取了 CI 或响应错误，状态 %d，请求数 %d", w.Code, ciRequests.Load())
	}
	// 先模拟打开日志，再用同一来源与行号提交。项目元数据已更新，重新读取当前绑定，不沿用创建时的指针。
	current, err := st.GetProject(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	source := ciSource(current, m.resolveProjectRemote(t.Context(), current))
	if _, _, err := m.readJobSnapshot(t.Context(), current, "stale", 42); err == nil || ciRequests.Load() != 0 {
		t.Fatal("旧来源触发了平台读取")
	}
	if w := aiPost(t, m, base+"diagnose/preview", map[string]any{"source": "ci", "job_id": 42}); w.Code != 409 || ciRequests.Load() != 0 {
		t.Fatal("旧客户端没有选段仍可预览")
	}
	snapshot, _, err := m.readJobSnapshot(t.Context(), current, source, 42)
	if err != nil || snapshot.Truncated || snapshot.Revision == "" || strings.Contains(snapshot.Log, "fixture-private") {
		t.Fatal("日志快照缺失或未经脱敏", err)
	}
	// selection 无参数，返回独立请求体，插入伪造日志以证明服务端只采纳快照行号，无异常。
	selection := func() map[string]any {
		return map[string]any{"source": "ci-lines", "job_id": 42, "log_source": source, "log_revision": snapshot.Revision,
			"lines": map[string]int{"from": 2, "to": 2}, "log_tail": "forged-log"}
	}
	for _, test := range []struct {
		action string
		body   map[string]any
		want   string
	}{
		{"commit-message", map[string]any{}, "main.go"},
		{"commit-message", map[string]any{"files": []string{"main.go"}}, "package allowed"},
		{"diagnose", map[string]any{"source": "script", "run_id": "own", "command": "bad-command", "log_tail": "forged-log"}, "script-error"},
		{"diagnose", selection(), "ci-error"},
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
		for _, bad := range []string{"fixture-private", "fixture-auth", "secret-dir", "hidden-file-value", ".env", ".hidden", ".untracked", "auth.pem", "never_selected", "untracked-content", "bad-command", "foreign-log", "forged-log", "outside-selection"} {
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
	if ciRequests.Load() != 3 {
		t.Fatalf("仅打开、预览与首次发送可以读取作业，实际请求 %d 次", ciRequests.Load())
	}
	before := c.calls
	// 作业读取会使用本机平台账号。即使模型最终未调用，也要检查旧确认没有带着凭据请求日志。
	for _, change := range []string{"stop", "job", "owner", "action", "lines", "source", "revision", "append"} {
		body := selection()
		route := base + "diagnose"
		if change == "action" {
			route = base + "summary"
		}
		w := aiPost(t, m, route+"/preview", body)
		var preview struct{ Confirmation string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preview) != nil || preview.Confirmation == "" {
			t.Fatalf("%s 获取预览失败 %d", change, w.Code)
		}
		body["confirmation"] = preview.Confirmation
		reads := ciRequests.Load()
		switch change {
		case "stop":
			st.aiRuns.cancel(p.ID)
		case "job":
			body["job_id"] = 43
		case "lines":
			body["lines"] = map[string]int{"from": 1, "to": 2}
		case "source":
			body["log_source"] = strings.Repeat("a", 64)
		case "revision":
			body["log_revision"] = strings.Repeat("b", 64)
		case "append":
			// 请求本身未变化，必须重新读取一次平台才知道未选中的行已经变了。
			appended.Store(true)
			reads++
		case "owner":
			// 输入为宿主请求，固定返回另一用户标识，不访问外部身份服务。
			m.DraftOwner = func(*http.Request) string { return "other" }
		}
		got := aiPost(t, m, base+"diagnose", body)
		m.DraftOwner = nil
		if got.Code != 409 || ciRequests.Load() != reads || c.calls != before {
			t.Fatalf("%s 仍重读作业或调用模型，响应 %d", change, got.Code)
		}
		// 拒绝后恢复原来的身份和选择也不能再次领取同一次确认。
		appended.Store(false)
		token := body["confirmation"]
		body = selection()
		body["confirmation"] = token
		if replay := aiPost(t, m, base+"diagnose", body); replay.Code != 409 || ciRequests.Load() != reads || c.calls != before {
			t.Fatalf("%s 被拒的确认可重放", change)
		}
	}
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
	var runs aiRunBook
	now := time.Now()
	var digest [32]byte
	binding := [32]byte{1}
	token := table.issue(&runs, "project", 0, digest, binding, now)
	var successes atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		// 每个协程无参数、无返回值。独立模拟一次并发发送，原子累加获准次数。
		go func() {
			defer wg.Done()
			if permit, ok := table.claim(token, binding, now); ok && permit.accepts(digest, now) {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatal(successes.Load())
	}
	// 取材期间跨过到期时间也要拒绝，不能只根据成功领取的时刻判断。
	token = table.issue(&runs, "project", 0, digest, binding, now)
	permit, ok := table.claim(token, binding, now.Add(time.Minute))
	if !ok || permit.accepts(digest, now.Add(5*time.Minute)) || permit.accepts([32]byte{2}, now.Add(time.Minute)) {
		t.Fatal("取材后未复核期限或内容")
	}
	token = table.check("", digest, now)
	if table.check(token, digest, now.Add(5*time.Minute)) != "" {
		t.Fatal("过期确认仍可用")
	}
}

// TestAIReviewCapacityAfterStop 接收 t（测试上下文），无返回值。当撤销后仍占用名额、清掉其他项目或恢复旧代次时失败。
// 时间固定在同一刻，确保容量的恢复来自停止动作，而非票据自然到期。
func TestAIReviewCapacityAfterStop(t *testing.T) {
	var table aiReviews
	var runs aiRunBook
	now := time.Now()
	digest, binding := [32]byte{1}, [32]byte{2}
	other := table.issue(&runs, "other", 0, digest, binding, now)
	for range 127 {
		if table.issue(&runs, "current", 0, digest, binding, now) == "" {
			t.Fatal("预览提前达到容量上限")
		}
	}
	if table.issue(&runs, "current", 0, digest, binding, now) != "" {
		t.Fatal("预览超出容量上限")
	}
	runs.cancel("current")
	if table.issue(&runs, "current", 0, digest, binding, now) != "" {
		t.Fatal("停止后允许旧取材签发确认")
	}
	fresh := table.issue(&runs, "current", runs.generation("current"), digest, binding, now)
	if fresh == "" {
		t.Fatal("停止后未回收预览名额")
	}
	if _, ok := table.claim(other, binding, now); !ok {
		t.Fatal("误清除其他项目的预览")
	}
	runs.cancel("")
	if table.issue(&runs, "other", runs.generation("other"), digest, binding, now) == "" {
		t.Fatal("整库撤销后无法签发确认")
	}
	if _, ok := table.claim(fresh, binding, now); ok {
		t.Fatal("整库撤销后未清理旧预览")
	}
}
