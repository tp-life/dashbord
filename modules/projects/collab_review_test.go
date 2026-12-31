// 平台评审回归样例使用本地传输替身，禁止访问真实账号、仓库或向外发送评论。
package projects

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"dashbord/modules/projects/domain/repository"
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
	owner, change := "workbench-A", ""
	// 身份回调接收当前请求，返回串行模拟的工作台用户。平台账号不随工作台切换，专门核对这两个独立的身份边界。
	m.DraftOwner = func(*http.Request) string { return owner }
	lost := false
	in := reviewInput{ReviewIntent: repository.ReviewIntent{Source: repository.ReviewSource(p.ID, GitProviderGitea, base, "team/demo", p.RepoRemote), Object: "9007199254740993", Head: head, Action: "comment", Body: "保留原文\n第二行"}}
	// 接收 r（HTTP 请求），返回模拟平台响应或断线错误。未约定的路径、方法、身份或多余写入字段立即失败。
	m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "token fixture-only" {
			t.Fatal("平台身份不符")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/user":
			if change == "before" {
				owner = "workbench-B"
			} else if change == "restart" {
				// 在确认的两次平台读取之间停用再恢复。项目版本、账号及分支均未变，只有启用周期变化。
				m.setExecutionEnabled(false)
				m.setExecutionEnabled(true)
			}
			return jsonResp(200, map[string]any{"id": actor, "login": "tester"}), nil
		case "GET /api/v1/repos/team/demo":
			return jsonResp(200, map[string]int{"id": 8}), nil
		case "GET /api/v1/repos/team/demo/branches/main":
			return jsonResp(200, map[string]any{"name": "main", "commit": map[string]string{"id": target}}), nil
		case "GET /api/v1/repos/team/demo/pulls/12":
			if change == "restart" {
				t.Fatal("启停后仍在用旧批准读取评审")
			}
			return jsonResp(200, map[string]any{"id": int64(9007199254740993), "number": 12, "title": "验证来源", "state": "open", "user": map[string]int{"id": 16},
				"head": map[string]string{"sha": head, "ref": "feature"}, "base": map[string]string{"ref": "main"}}), nil
		case "POST /api/v1/repos/team/demo/issues/12/comments":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || body["body"] != in.Body {
				t.Fatal(body)
			}
			writes++
			if change == "after" {
				owner = "workbench-B"
			}
			if lost {
				return nil, errors.New("模拟响应中断")
			}
			reply := jsonResp(201, map[string]any{"id": 88, "user": map[string]int{"id": actor}, "body": in.Body})
			if change == "truncated" {
				// 已收到完整 JSON 前缀，但后续传输意外中断。不能按可解析的前缀报告成功。
				reply.Body = io.NopCloser(io.MultiReader(reply.Body, iotest.ErrReader(io.ErrUnexpectedEOF)))
			}
			return reply, nil
		default:
			t.Fatal(r.Method, r.URL)
			return nil, errors.New("不允许访问其他端点")
		}
	})
	// 无参预览只更新本次输入票据，无返回值。声明的实际账号、对象、目标分支错误时终止。
	preview := func() {
		t.Helper()
		var v struct {
			reviewPreview
			Project string `json:"project_id"`
			Number  int    `json:"number"`
			Action  string `json:"action"`
			Source  string `json:"source_key"`
			Object  string `json:"object_id"`
		}
		in.Ticket = ""
		if code := repoBatchRequest(t, m, p.ID, route+"preview", in, &v); code != 200 || v.Ticket == "" || v.Login != "tester" || v.Base != target ||
			v.Project != p.ID || v.Number != 12 || v.Action != in.Action || v.Source != in.Source || v.Object != in.Object {
			t.Fatal(code, v)
		}
		in.Ticket = v.Ticket
	}
	// 接收 step（操作）、want（期望状态）和 count（累计外发次数），无返回值。回执不符或重复写入立即失败。
	check := func(step, want string, count int) {
		t.Helper()
		var result struct {
			reviewReceipt
			Ticket string `json:"ticket"`
		}
		if code := repoBatchRequest(t, m, p.ID, route+step, in, &result); code != 200 || result.Outcome != want || result.Ticket != in.Ticket || writes != count {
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
	// 另一身份不能领取或读取票据，也不能消耗原用户的确认。恢复快照后则双方都必须重新预览。
	owner = "workbench-B"
	for _, step := range []string{"receipt", "confirm"} {
		if code := repoBatchRequest(t, m, p.ID, route+step, in, nil); code != 409 || writes != 0 {
			t.Fatal(step, code, writes)
		}
	}
	owner = "workbench-A"
	check("receipt", "ready", 0)
	st.restoreEpoch.Add(1)
	if code := repoBatchRequest(t, m, p.ID, route+"confirm", in, nil); code != 409 || writes != 0 {
		t.Fatal(code, writes)
	}
	preview()
	// 平台读取期间换用户，原用户查询到明确拒绝。新用户不能看到原票据对应的结果。
	change = "before"
	if code := repoBatchRequest(t, m, p.ID, route+"confirm", in, nil); code != 409 || writes != 0 {
		t.Fatal(code, writes)
	}
	owner, change = "workbench-A", ""
	check("receipt", "rejected", 0)
	preview()
	check("receipt", "ready", 0)
	check("confirm", "done", 1)
	check("confirm", "done", 1)
	preview()
	lost = true
	check("confirm", "unknown", 2)
	check("receipt", "unknown", 2)
	check("confirm", "unknown", 2)
	// 外发完成、交付结果前切换用户，账本仍保存真实结果，原身份只读核对时平台写入次数不变。
	lost = false
	preview()
	change = "after"
	if code := repoBatchRequest(t, m, p.ID, route+"confirm", in, nil); code != 409 || writes != 3 {
		t.Fatal(code, writes)
	}
	owner, change = "workbench-A", ""
	check("receipt", "done", 3)
	check("confirm", "done", 3)
	// 未认领的票据在恢复后不能继续使用，已完成的评论仍可按原票据查询。
	completed := in.Ticket
	preview()
	m.setExecutionEnabled(false)
	m.setExecutionEnabled(true)
	if code := repoBatchRequest(t, m, p.ID, route+"confirm", in, nil); code != 409 || writes != 3 {
		t.Fatal(code, writes)
	}
	in.Ticket = completed
	check("receipt", "done", 3)
	preview()
	change = "restart"
	if code := repoBatchRequest(t, m, p.ID, route+"confirm", in, nil); code != 409 || writes != 3 {
		t.Fatal(code, writes)
	}
	change = ""
	check("receipt", "rejected", 3)
	preview()
	change = "truncated"
	check("confirm", "unknown", 4)
	check("receipt", "unknown", 4)
	check("confirm", "unknown", 4)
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

// TestReviewPolicyAndReceipt 接收 t（*testing.T，测试上下文），无返回值。模拟 GitLab 在读取规则时推进目标分支、
// 写入时撤权、批准后源分支更新及合并回读改投。过期确认外发、回执错认或重复发送均失败，不访问真实平台。
func TestReviewPolicyAndReceipt(t *testing.T) {
	const base = "https://gitlab.invalid"
	const route = "collab/prs/12/review/"
	st, p := collabFixture(t, "", base)
	if _, err := st.UpdateGitAccount(p.GitAccountID, GitAccountInput{Name: "测试", Provider: GitProviderGitLab, BaseURL: base, Token: "test-only"}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	head, target := strings.Repeat("a", 40), strings.Repeat("b", 40)
	in := reviewInput{ReviewIntent: repository.ReviewIntent{Action: "approve", Head: head, Object: "123",
		Source: repository.ReviewSource(p.ID, GitProviderGitLab, base, "team/demo", p.RepoRemote)}}
	mode, state, branch, writes := "", "opened", "main", 0
	// 接收 r（*http.Request，模拟请求），返回内存响应或错误。只允许已声明的读写端点，所有写入只接受精确源提交。
	m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("PRIVATE-TOKEN") != "test-only" {
			t.Fatal("使用了错误账号")
		}
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v4/projects/team/demo") {
		case "GET ":
			return jsonResp(200, map[string]int{"id": 8}), nil
		case "GET /api/v4/user":
			return jsonResp(200, map[string]any{"id": 9, "username": "reviewer"}), nil
		case "GET /merge_requests/12":
			return jsonResp(200, map[string]any{"id": 123, "iid": 12, "target_project_id": 8, "sha": head,
				"source_branch": "dev", "target_branch": branch, "author": map[string]int{"id": 7},
				"state": state, "title": "验证", "detailed_merge_status": "mergeable"}), nil
		case "GET /repository/branches/main":
			return jsonResp(200, map[string]any{"name": "main", "protected": true, "commit": map[string]string{"id": target}}), nil
		case "GET /merge_requests/12/approvals":
			if mode == "move" {
				target = strings.Repeat("c", 40)
			}
			return jsonResp(200, map[string]int{"approvals_required": 1, "approvals_left": 1}), nil
		case "POST /merge_requests/12/approve", "PUT /merge_requests/12/merge":
			var fields map[string]string
			if json.NewDecoder(r.Body).Decode(&fields) != nil || len(fields) != 1 || fields["sha"] != in.Head {
				t.Fatal("写入参数错误")
			}
			writes++
			switch mode {
			case "denied":
				return jsonResp(403, map[string]string{}), nil
			case "pushed":
				head = strings.Repeat("d", 40)
			case "retarget":
				state, branch = "merged", "release"
			case "merged":
				state = "merged"
			}
			return jsonResp(200, map[string]any{"approved_by": []any{map[string]any{"user": map[string]int{"id": 9}}}}), nil
		default:
			t.Fatal(r.Method, r.URL.Path)
			return nil, errors.New("未声明的平台请求")
		}
	})
	for _, tc := range []struct {
		action, mode, want string
		count              int
	}{
		{"approve", "move", "rejected", 0}, {"approve", "denied", "rejected", 1},
		{"approve", "pushed", "unknown", 2}, {"approve", "approved", "done", 3},
		{"merge", "retarget", "unknown", 4}, {"merge", "merged", "done", 5},
	} {
		mode, state, branch, head = "", "opened", "main", in.Head
		in.Action, in.Ticket = tc.action, ""
		var preview reviewPreview
		if code := repoBatchRequest(t, m, p.ID, route+"preview", in, &preview); code != 200 || preview.Ticket == "" {
			t.Fatal(tc, code)
		}
		mode, in.Ticket = tc.mode, preview.Ticket
		for _, step := range []string{"confirm", "receipt", "confirm"} {
			var got reviewReceipt
			if code := repoBatchRequest(t, m, p.ID, route+step, in, &got); code != 200 || got.Outcome != tc.want || writes != tc.count {
				t.Fatal(tc, step, code, got, writes)
			}
		}
	}
}
