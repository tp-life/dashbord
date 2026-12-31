// 远端 CI 使用模块自己的隔离仓库和模拟平台。回归用例不得触发真实重试、取消或下载。
package projects

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// TestCICommandScope 接收测试上下文 t，无返回值。旧写入口可用、确认前外发、过期运行仍可执行或票据可重放时失败。
func TestCICommandScope(t *testing.T) {
	st, p := collabFixture(t, "", "https://git.example.org")
	if _, err := st.UpdateGitAccount(p.GitAccountID, GitAccountInput{Name: "测试账号", Provider: GitProviderGitLab, BaseURL: "https://git.example.org", Token: "fixture-private"}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	router := chi.NewRouter()
	m.Mount(router)
	sha := strings.Repeat("a", 40)
	at := time.Date(2026, 12, 30, 1, 2, 3, 0, time.UTC)
	posts := 0
	runID := "42"
	// 接收模拟平台请求，返回仓库、流水线或受理结果。只允许目标流水线的失败重试，拒绝其它外发。
	m.testTransport = rtFunc(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("PRIVATE-TOKEN") != "fixture-private" {
			t.Fatal("凭据变化")
		}
		switch {
		case req.Method == "GET" && strings.HasSuffix(req.URL.Path, "/team/demo"):
			return jsonResp(200, map[string]int{"id": 71}), nil
		case req.Method == "GET" && strings.HasSuffix(req.URL.Path, "/pipelines/42"):
			return jsonResp(200, map[string]any{"id": 42, "sha": sha, "ref": "main", "status": "failed", "updated_at": at}), nil
		case req.Method == "POST" && strings.HasSuffix(req.URL.Path, "/pipelines/42/retry"):
			posts++
			return jsonResp(200, map[string]int{"id": 42}), nil
		}
		t.Fatal("非预期请求", req.Method, req.URL.Path)
		return nil, nil
	})
	source := ciSource(p, m.resolveProjectRemote(t.Context(), p))
	run := WorkflowRun{ID: 42, HeadBranch: "main", HeadSHA: sha, Status: "completed", Conclusion: "failure", UpdatedAt: at}
	command := ciCommand{Source: source, Revision: ciRevision(source, run), Action: "rerun-failed"}
	// 接收路径后缀和期望状态，返回本机 JSON 字节。复用同一个模块以验证进程内一次性确认。
	send := func(suffix string, want int) []byte {
		t.Helper()
		raw, err := json.Marshal(command)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/"+p.ID+"/ci/runs/"+runID+"/"+suffix, bytes.NewReader(raw)))
		if w.Code != want || strings.Contains(w.Body.String(), "fixture-private") {
			t.Fatalf("状态 %d，期望 %d，响应 %s", w.Code, want, w.Body.String())
		}
		return w.Body.Bytes()
	}
	send("rerun", 410)
	send("actions/confirm", 400)
	var reply struct{ Approval, Source, Revision, Action string }
	if err := json.Unmarshal(send("actions/preview", 200), &reply); err != nil || reply.Approval == "" ||
		reply.Source != source || reply.Revision != command.Revision || reply.Action != command.Action {
		t.Fatal("预览与选定运行不一致", err)
	}
	command.Approval = reply.Approval
	// 已发给浏览器的确认不能在停用后恢复。新预览应再次核对同一条运行，避免把拒绝误归因于尝试变化。
	m.setExecutionEnabled(false)
	m.setExecutionEnabled(true)
	send("actions/confirm", 409)
	command.Approval = ""
	if err := json.Unmarshal(send("actions/preview", 200), &reply); err != nil {
		t.Fatal(err)
	}
	command.Approval = reply.Approval
	// 编号无法解析也会消耗票据，不能在修正路径后重放。
	runID = "invalid"
	send("actions/confirm", 400)
	runID = "42"
	send("actions/confirm", 409)
	command.Approval = ""
	if err := json.Unmarshal(send("actions/preview", 200), &reply); err != nil {
		t.Fatal(err)
	}
	command.Approval = reply.Approval
	at = at.Add(time.Minute)
	send("actions/confirm", 409)
	// 即使平台随后返回旧尝试，也不能恢复已经领取过的确认。
	at = at.Add(-time.Minute)
	send("actions/confirm", 409)
	at = at.Add(time.Minute)
	if posts != 0 {
		t.Fatal("旧尝试仍触发重试")
	}
	run.UpdatedAt = at
	command.Revision = ciRevision(source, run)
	command.Approval = ""
	if err := json.Unmarshal(send("actions/preview", 200), &reply); err != nil {
		t.Fatal(err)
	}
	command.Approval = reply.Approval
	send("actions/confirm", 200)
	send("actions/confirm", 409)
	if posts != 1 {
		t.Fatal("平台调用次数不符", posts)
	}
}

// TestCIReadScope 接收 t（*testing.T），无返回值。若来源重复时访问平台或授权切换后交付原作业则失败。
func TestCIReadScope(t *testing.T) {
	const base = "https://git.example.org"
	st, p := collabFixture(t, "", base)
	account := GitAccountInput{Name: "测试账号", Provider: GitProviderGitLab, BaseURL: base, Token: "fixture-private"}
	if _, err := st.UpdateGitAccount(p.GitAccountID, account); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	router := chi.NewRouter()
	m.Mount(router)
	source := ciSource(p, m.resolveProjectRemote(t.Context(), p))
	path := "/projects-hub/" + p.ID + "/ci/runs/42/jobs?source=" + source
	reads := 0
	// 接收 req（*http.Request），同步切换账号凭据后返回原作业响应和空错误。串行写临时库，无并发和跨请求事务。
	m.testTransport = rtFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || !strings.HasSuffix(req.URL.Path, "/pipelines/42/jobs") {
			t.Fatal("非预期的平台读取", req.URL.Path)
		}
		reads++
		if reads == 1 {
			// 只改变启用周期，保证同一个账号、同一个运行号也不能取回停用前的作业。
			m.setExecutionEnabled(false)
			m.setExecutionEnabled(true)
		} else {
			account.Token = "rotated-private"
			if _, err := st.UpdateGitAccount(p.GitAccountID, account); err != nil {
				t.Fatal(err)
			}
		}
		return jsonResp(200, []map[string]any{{"id": 3, "name": "旧账号作业", "status": "success"}}), nil
	})
	// 这些条件都无法唯一指向一页运行，不能退回未筛选列表，更不能访问模拟平台。
	for _, query := range []string{"sha=a&sha=b", "target=%ZZ", "page=0", "branch=main&branch=test"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/ci/runs?"+query, nil))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("无效运行筛选未被拒绝，状态 %d", w.Code)
		}
	}
	for i, suffix := range []string{"&source=" + source, "", ""} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+suffix, nil))
		if w.Code != http.StatusConflict || reads != i || strings.Contains(w.Body.String(), "旧账号作业") || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("来源变化时错误交付作业，状态 %d，读取 %d 次", w.Code, reads)
		}
	}
}

// TestCIRepositoryLinks 接收 t（*testing.T），无返回值。工作流和提交摘要分别经过实时查询和观察缓存，
// 任何跨仓库链接、签名残留或账号切换后仍交付旧平台内容都会导致失败。仅用临时库，不连接真实平台。
func TestCIRepositoryLinks(t *testing.T) {
	const base = "https://forge.invalid"
	const home = base + "/team/demo"
	st, p := collabFixture(t, "", base)
	account := GitAccountInput{Name: "构建", Provider: GitProviderGitHub, BaseURL: base, Token: "fixture-private"}
	if _, err := st.UpdateGitAccount(p.GitAccountID, account); err != nil {
		t.Fatal(err)
	}
	repo := "team/demo"
	p, err := st.UpdateProjectMeta(p.ID, ProjectMeta{GithubRepo: &repo})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	router := chi.NewRouter()
	m.Mount(router)
	sha := strings.Repeat("c", 40)
	rotate := false
	// 接收 req（模拟 HTTP 请求），仅允许两个只读端点，返回平台 JSON 或中止测试。写入凭据与读取响应
	// 在同一协程中依次执行，避免网络等待、并发写库或依赖不稳定的计时。
	m.testTransport = rtFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Host != "forge.invalid" {
			t.Fatal("访问了非预期平台")
		}
		if rotate {
			account.Token += "-next"
			if _, err := st.UpdateGitAccount(p.GitAccountID, account); err != nil {
				t.Fatal(err)
			}
		}
		switch {
		case strings.HasSuffix(req.URL.Path, "/team/demo/actions/workflows"):
			return jsonResp(200, map[string]any{"workflows": []Workflow{
				{ID: 1, HTMLURL: home + "-other/actions"},
				{ID: 2, HTMLURL: home + "/actions/workflows/build.yml?token=private"},
			}}), nil
		case strings.HasSuffix(req.URL.Path, "/team/demo/actions/runs"):
			return jsonResp(200, map[string]any{"workflow_runs": []WorkflowRun{{
				ID: 7, HeadSHA: sha, Status: "completed", Conclusion: "success", HTMLURL: home + "/%2e%2e/other/actions",
			}}}), nil
		}
		t.Fatal("非预期平台读取", req.URL.Path)
		return nil, nil
	})
	// 接收 endpoint（路由末段）、status（预期状态码）和 dst（解码目标），无返回值，状态或结构不符则失败。
	read := func(endpoint string, status int, dst any) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/ci/"+endpoint, nil))
		if w.Code != status || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") ||
			strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "other") ||
			dst != nil && json.Unmarshal(w.Body.Bytes(), dst) != nil {
			t.Fatal("平台响应不符合要求", endpoint, w.Code)
		}
	}
	var page struct{ Workflows []Workflow }
	read("workflows", 200, &page)
	if len(page.Workflows) != 2 || page.Workflows[0].HTMLURL != home || page.Workflows[1].HTMLURL != home+"/actions/workflows/build.yml" {
		t.Fatal("未将工作流链接限定到项目仓库")
	}
	var states map[string]CommitCI
	read("commits", 200, &states)
	if states[sha].URL != home {
		t.Fatal("提交摘要未使用受限链接")
	}
	rotate = true
	read("workflows", 409, nil)
	m.invalidateCIAccount(p.GitAccountID)
	states = nil
	read("commits", 200, &states)
	if len(states) != 0 {
		t.Fatal("凭据变化后仍交付旧提交状态")
	}
}

// TestCIEvidence 接收测试上下文 t，无返回值。未知结论被当作通过、输出含凭据、截断后展示半行或跨仓库导航时失败。
func TestCIEvidence(t *testing.T) {
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	states := commitStates([]WorkflowRun{
		{HeadSHA: a, Status: "completed", Conclusion: "success"},
		{HeadSHA: a, Status: "completed", Conclusion: "new_result"},
		{HeadSHA: b, Status: "completed", Conclusion: "success"},
		{HeadSHA: b[:8], Status: "completed", Conclusion: "success"},
	})
	if len(states) != 2 || states[a].State != "unknown" || states[b].State != "success" {
		t.Fatal("混淆提交结果", states)
	}
	raw := "编译失败\nTOKEN=fixture-private\n" + strings.Repeat("x", maxLogBytes)
	text, cut, err := readCILog(strings.NewReader(raw))
	if err != nil || !cut || !strings.Contains(text, "编译失败") || strings.Contains(text, "fixture-private") || strings.Contains(text, "xxx") {
		t.Fatal("泄漏日志正文或截断错误", err)
	}
	// 最后一行结束符不占行号。超出一行时应完整丢弃首行，保留相同位置的空白和隐藏行。
	full := strings.Repeat("正常行\n", 4999) + "\n"
	if text, cut, err = readCILog(strings.NewReader(full)); err != nil || cut || text != full {
		t.Fatal("刚好 5000 行被截断", err)
	}
	if text, cut, err = readCILog(strings.NewReader("旧行\n" + full)); err != nil || !cut || text != full {
		t.Fatal("超限后截断位置错误", err)
	}
	key := "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("普通行\n", 5100) + "私有内容"
	if text, _, err = readCILog(strings.NewReader(key)); err != nil || strings.Contains(text, "私有内容") {
		t.Fatal("密钥块起始标识被截断", err)
	}
	rr := ResolvedRemote{WebURL: "https://git.example.org/team/demo"}
	if ciWebLink(rr, rr.WebURL+"-other/actions") != rr.WebURL || ciWebLink(rr, rr.WebURL+"/actions?token=x") != rr.WebURL+"/actions" ||
		ciWebLink(rr, rr.WebURL+"/%2e%2e/other") != rr.WebURL || ciWebLink(rr, rr.WebURL+"/..%5cother") != rr.WebURL {
		t.Fatal("平台跳转越界或含签名")
	}
}
