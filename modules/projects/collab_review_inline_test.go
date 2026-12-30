// 行内评论与保护规则使用模拟平台，不连接真实仓库，不外发任何用户内容。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/repository"
)

// TestReviewInlineRoundTrip 接收 t（测试上下文），无返回值。模拟同一提交的差异变化与保护规则变化，禁止错位写入。
func TestReviewInlineRoundTrip(t *testing.T) {
	const base = "https://forge.invalid"
	const route = "collab/prs/12/review/"
	st, p := collabFixture(t, "", base)
	if _, err := st.UpdateGitAccount(p.GitAccountID, GitAccountInput{Name: "模拟 GitHub", Provider: GitProviderGitHub, BaseURL: base, Token: "test-only"}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	head, target := strings.Repeat("a", 40), strings.Repeat("b", 40)
	patch := "@@ -1 +1 @@\n-旧\n+新"
	writes, required := 0, 1
	// 传入 r（固定仓库请求），返回平台 JSON 或错误。只允许正确版本、左右侧和正文的单条评论。
	m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
		endpoint := strings.TrimPrefix(r.URL.Path, "/api/v3")
		if endpoint == "/user" {
			return jsonResp(200, map[string]any{"id": 3, "login": "alice"}), nil
		}
		endpoint = strings.TrimPrefix(endpoint, "/repos/team/demo")
		switch r.Method + " " + endpoint {
		case "GET ":
			return jsonResp(200, map[string]int{"id": 8}), nil
		case "GET /pulls/12":
			return jsonResp(200, map[string]any{"id": 22, "number": 12, "state": "open", "user": map[string]int{"id": 7}, "head": map[string]string{"sha": head, "ref": "work"}, "base": map[string]string{"sha": target, "ref": "main"}, "mergeable": true, "mergeable_state": "clean"}), nil
		case "GET /pulls/12/files":
			return jsonResp(200, []any{map[string]string{"filename": "new.go", "previous_filename": "old.go", "patch": patch}}), nil
		case "GET /branches/main":
			return jsonResp(200, map[string]any{"name": "main", "protected": true, "commit": map[string]string{"sha": target}}), nil
		case "GET /branches/main/protection":
			return jsonResp(200, map[string]any{"required_pull_request_reviews": map[string]int{"required_approving_review_count": required}}), nil
		case "GET /commits/" + head + "/check-runs":
			return jsonResp(200, map[string]any{"total_count": 1, "check_runs": []any{map[string]string{"head_sha": head, "name": "CI", "conclusion": "success"}}}), nil
		case "GET /commits/" + head + "/status":
			return jsonResp(200, map[string]string{"sha": head}), nil
		case "POST /pulls/12/comments":
			var data map[string]any
			if json.NewDecoder(r.Body).Decode(&data) != nil || data["line"] != float64(1) || data["side"] != "RIGHT" || data["path"] != "new.go" || data["body"] != "评论" || data["commit_id"] != head {
				t.Fatal(data)
			}
			writes++
			data["id"] = 88
			data["user"] = map[string]int{"id": 3}
			return jsonResp(201, data), nil
		default:
			t.Fatal(r.URL)
			return nil, errors.New("未预期的请求")
		}
	})
	in := reviewInput{ReviewIntent: repository.ReviewIntent{Source: repository.ReviewSource(p.ID, GitProviderGitHub, base, "team/demo", p.RepoRemote), Object: "22", Head: head, Action: "inline", Body: "评论"}}
	var page reviewDiffPage
	if code := repoBatchRequest(t, m, p.ID, route+"lines", map[string]any{"page": 1, "object_id": in.Object, "source_key": in.Source, "head_sha": head}, &page); code != 200 || len(page.Files) != 1 || len(page.Files[0].Lines) != 2 {
		t.Fatal(code, page)
	}
	in.Anchor = page.Files[0].Lines[1].Anchor
	// 无参预览，返回版本快照。无法领取票据时终止，防止随后使用上一轮回执。
	preview := func() reviewPreview {
		t.Helper()
		var v reviewPreview
		in.Ticket = ""
		if code := repoBatchRequest(t, m, p.ID, route+"preview", in, &v); code != 200 || v.Ticket == "" {
			t.Fatal(code, v)
		}
		in.Ticket = v.Ticket
		return v
	}
	// 接收 want（期望状态）、count（累计外发次数），无返回值。错误通过或重复发送时失败。
	confirm := func(want string, count int) {
		t.Helper()
		var receipt reviewReceipt
		if code := repoBatchRequest(t, m, p.ID, route+"confirm", in, &receipt); code != 200 || receipt.Outcome != want || writes != count {
			t.Fatal(code, receipt, writes)
		}
	}
	preview()
	patch += "内容变化"
	confirm("rejected", 0)
	patch = "@@ -1 +1 @@\n-旧\n+新"
	preview()
	confirm("done", 1)
	confirm("done", 1)
	in.Action, in.Anchor, in.Body = "merge", nil, ""
	v := preview()
	if v.Policy == nil || v.Policy.Approvals == nil || *v.Policy.Approvals != 1 || len(v.Policy.Checks) != 1 {
		t.Fatal(v.Policy)
	}
	required = 2
	confirm("rejected", 1)
}

// TestInlineProviderPositions 以 t（测试上下文）校验 GitLab 与 Gitea 的旧行、重命名和待发表单，无返回值。错误侧写入立即失败。
func TestInlineProviderPositions(t *testing.T) {
	files, more := giteaReviewPage("diff --git a/a b/b\n--- a/a\n+++ b/b\n@@ -1 +1 @@\n-old\n+new\n", 1, 20)
	if more || len(files) != 1 || files[0].Previous != "a" || files[0].Filename != "b" {
		t.Fatal(files)
	}
	rows, err := repository.ReviewLines(repository.ReviewAnchor{OldPath: "a", Path: "b", Head: "head"}, files[0].Patch)
	if err != nil {
		t.Fatal(err)
	}
	plan := reviewPlan{actor: 4, remote: ResolvedRemote{Provider: GitProviderGitLab}, preview: reviewPreview{Line: &rows[0]}, refs: reviewDiffRefs{Base: "base", Start: "start", Head: "head"}}
	position := plan.inlinePayload("说明")["position"].(map[string]any)
	if position["old_line"] != 1 || position["new_line"] != nil || position["start_sha"] != "start" || position["old_path"] != "a" || position["new_path"] != "b" {
		t.Fatal(position)
	}
	plan.remote.Provider = GitProviderGitea
	plan.detailURL = "https://forge.invalid/api/v1/repos/team/demo/pulls/1"
	comment := plan.inlinePayload("说明")["comments"].([]any)[0].(map[string]any)
	if comment["old_position"] != 1 || comment["new_position"] != nil {
		t.Fatal(comment)
	}
	_, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	// 接收 r（评审列表请求），返回含本人未发布草稿的完整单页，无额外错误。
	m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
		reply := jsonResp(200, []any{map[string]any{"id": 1, "state": "PENDING", "user": map[string]int{"id": 4}}})
		reply.Header.Set("X-Total-Count", "1")
		return reply, nil
	})
	if m.ensureNoPendingReview(context.Background(), plan) == nil {
		t.Fatal("可能连带发布待提交评论")
	}
}
