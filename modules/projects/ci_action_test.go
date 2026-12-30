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
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/"+p.ID+"/ci/runs/42/"+suffix, bytes.NewReader(raw)))
		if w.Code != want || strings.Contains(w.Body.String(), "fixture-private") {
			t.Fatalf("状态 %d，期望 %d，响应 %s", w.Code, want, w.Body.String())
		}
		return w.Body.Bytes()
	}
	send("rerun", 410)
	send("actions/confirm", 400)
	var reply struct {
		Approval string `json:"approval"`
	}
	if err := json.Unmarshal(send("actions/preview", 200), &reply); err != nil || reply.Approval == "" {
		t.Fatal("未返回确认", err)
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
