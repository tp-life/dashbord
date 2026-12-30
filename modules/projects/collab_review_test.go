// 平台评审回归样例使用本地传输替身，禁止访问真实账号、仓库或向外发送评论。
package projects

import (
	"dashbord/modules/projects/domain/repository"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// TestReviewConfirmation 接收 t（测试上下文），无返回值。对同一无本地目录的项目模拟预览、版本漂移、断线和回执查询。
// 每次仅修改一项远端事实，以区分只核验编号、只核验来源和真正核验用户批准内容的行为。
func TestReviewConfirmation(t *testing.T) {
	const base = "https://forge.invalid"
	const route = "collab/prs/12/review/"
	st, p := collabFixture(t, "", base)
	if _, err := st.UpdateGitAccount(p.GitAccountID, GitAccountInput{Name: "模拟账号", Provider: GitProviderGitea, BaseURL: base, Token: "fixture-only"}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	head, target := strings.Repeat("a", 40), strings.Repeat("b", 40)
	actor, writes := 15, 0
	lost := false
	in := reviewInput{ReviewIntent: repository.ReviewIntent{Source: repository.ReviewSource(p.ID, GitProviderGitea, base, "team/demo", p.RepoRemote), Object: "9007199254740993", Head: head, Action: "comment", Body: "保留原文\n第二行"}}
	// 接收 r（HTTP 请求），返回模拟平台响应或断线错误。未约定的路径、方法、身份或多余写入字段立即失败。
	m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "token fixture-only" {
			t.Fatal("平台身份不符")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/user":
			return jsonResp(200, map[string]any{"id": actor, "login": "tester"}), nil
		case "GET /api/v1/repos/team/demo":
			return jsonResp(200, map[string]int{"id": 8}), nil
		case "GET /api/v1/repos/team/demo/branches/main":
			return jsonResp(200, map[string]any{"name": "main", "commit": map[string]string{"id": target}}), nil
		case "GET /api/v1/repos/team/demo/pulls/12":
			return jsonResp(200, map[string]any{"id": int64(9007199254740993), "number": 12, "title": "验证来源", "state": "open", "user": map[string]int{"id": 16},
				"head": map[string]string{"sha": head, "ref": "feature"}, "base": map[string]string{"ref": "main"}}), nil
		case "POST /api/v1/repos/team/demo/issues/12/comments":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || body["body"] != in.Body {
				t.Fatal(body)
			}
			writes++
			if lost {
				return nil, errors.New("模拟响应中断")
			}
			return jsonResp(201, map[string]any{"id": 88, "user": map[string]int{"id": actor}, "body": in.Body}), nil
		default:
			t.Fatal(r.Method, r.URL)
			return nil, errors.New("不允许访问其他端点")
		}
	})
	// 无参预览只更新本次输入票据，无返回值。声明的实际账号、对象、目标分支错误时终止。
	preview := func() {
		t.Helper()
		var v reviewPreview
		in.Ticket = ""
		if code := repoBatchRequest(t, m, p.ID, route+"preview", in, &v); code != 200 || v.Ticket == "" || v.Login != "tester" || v.Base != target {
			t.Fatal(code, v)
		}
		in.Ticket = v.Ticket
	}
	// 接收 step（操作）、want（期望状态）和 count（累计外发次数），无返回值。回执不符或重复写入立即失败。
	check := func(step, want string, count int) {
		t.Helper()
		var result reviewReceipt
		if code := repoBatchRequest(t, m, p.ID, route+step, in, &result); code != 200 || result.Outcome != want || writes != count {
			t.Fatal(code, result, writes)
		}
	}
	if code := repoBatchRequest(t, m, p.ID, "collab/prs/12/close", nil, nil); code != 410 {
		t.Fatal(code)
	}
	preview()
	target = strings.Repeat("c", 40)
	check("confirm", "rejected", 0)
	preview()
	actor++
	check("confirm", "rejected", 0)
	preview()
	in.Body = "替换确认内容"
	check("confirm", "rejected", 0)
	preview()
	head = strings.Repeat("d", 40)
	check("confirm", "rejected", 0)
	in.Head = head
	preview()
	check("receipt", "ready", 0)
	check("confirm", "done", 1)
	check("confirm", "done", 1)
	preview()
	lost = true
	check("confirm", "unknown", 2)
	check("receipt", "unknown", 2)
	check("confirm", "unknown", 2)
}

// TestReviewPlatformVersions 接收 t（测试上下文），无返回值。逐平台断言批准、合并精确绑定源提交，禁止强制合并或跳过草稿保护。
func TestReviewPlatformVersions(t *testing.T) {
	in := repository.ReviewIntent{Head: strings.Repeat("a", 40), Action: "approve"}
	v := repository.ReviewVersion{Open: true, Head: in.Head, Base: strings.Repeat("b", 40), From: "work", To: "main", AuthorID: 8}
	if in.Validate(v, 8) == nil || in.Validate(v, 9) != nil {
		t.Fatal("未正确区分作者和评审人")
	}
	v.Draft = true
	if in.Validate(v, 9) == nil {
		t.Fatal("批准草稿")
	}
	v.Draft = false
	in.Action = "merge"
	if in.Validate(v, 9) == nil {
		t.Fatal("合并状态未知时继续执行")
	}
	for _, tc := range []struct{ provider, action, method, suffix, key, event string }{
		{GitProviderGitHub, "approve", "POST", "/reviews", "commit_id", "APPROVE"},
		{GitProviderGitLab, "approve", "POST", "/approve", "sha", ""},
		{GitProviderGitea, "approve", "POST", "/reviews", "commit_id", "APPROVED"},
		{GitProviderGitHub, "merge", "PUT", "/merge", "sha", ""},
		{GitProviderGitLab, "merge", "PUT", "/merge", "sha", ""},
		{GitProviderGitea, "merge", "POST", "/merge", "head_commit_id", ""},
	} {
		plan := reviewPlan{remote: ResolvedRemote{Provider: tc.provider}, detailURL: "/fixed/12"}
		in.Action = tc.action
		method, path, payload := plan.request(12, in)
		if method != tc.method || path != plan.detailURL+tc.suffix || payload[tc.key] != in.Head || payload["event"] != tc.event || payload["force_merge"] != "" {
			t.Fatal(tc, payload)
		}
	}
}
