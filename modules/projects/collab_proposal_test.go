// 建单协议用例。所有平台读写经内存传输替身，不使用真实令牌、仓库或本地 Git。
package projects

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/repository"
)

// TestProposalConfirmation 接收 t（测试上下文），无返回值。验证草稿标题、双侧版本、回读、单次授权及票据隔离。
// 对同一项目先后推进目标与来源，确保旧预览即使只有目标变化也不能发起建单。
func TestProposalConfirmation(t *testing.T) {
	const base = "https://gitlab.invalid"
	const path = "collab/proposals/"
	st, p := collabFixture(t, "", base)
	if _, err := st.UpdateGitAccount(p.GitAccountID, GitAccountInput{Name: "模拟 GitLab", Provider: GitProviderGitLab, BaseURL: base, Token: "test-only"}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	head, target := strings.Repeat("a", 40), strings.Repeat("b", 40)
	proposal := repository.ReviewProposal{From: "dev/ui", To: "main", Title: "重要变更", Draft: true}
	in := reviewInput{ReviewIntent: repository.ReviewIntent{Source: repository.ReviewSource(p.ID, GitProviderGitLab, base, "team/demo", p.RepoRemote), Action: "create", Body: "逐项确认", Proposal: &proposal}}
	writes := 0
	remoteDraft := true
	switchAccount := false
	// 按 r（模拟平台请求）返回账号、分支或新对象响应。请求路径、正文或创建参数异常即终止。
	m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("PRIVATE-TOKEN") != "test-only" {
			t.Fatal("凭据错误")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v4/user":
			return jsonResp(200, map[string]any{"id": 12, "username": "tester"}), nil
		case "GET /api/v4/projects/team/demo":
			return jsonResp(200, map[string]int{"id": 8}), nil
		case "GET /api/v4/projects/team/demo/repository/branches/main":
			return jsonResp(200, map[string]any{"name": "main", "commit": map[string]string{"id": target}}), nil
		case "GET /api/v4/projects/team/demo/repository/branches/dev/ui":
			if !strings.HasSuffix(r.URL.EscapedPath(), "/dev%2Fui") {
				t.Fatal(r.URL)
			}
			return jsonResp(200, map[string]any{"name": "dev/ui", "commit": map[string]string{"id": head}}), nil
		case "POST /api/v4/projects/team/demo/merge_requests":
			var data map[string]string
			if json.NewDecoder(r.Body).Decode(&data) != nil || len(data) != 4 || data["description"] != "逐项确认" || data["title"] != "Draft: 重要变更" || data["source_branch"] != "dev/ui" || data["target_branch"] != "main" {
				t.Fatal(data)
			}
			writes++
			// 平台已创建请求，但回读前原凭据被替换。只改项目模块自身账号，不修改项目行或远端仓库。
			if switchAccount {
				if _, err := st.UpdateGitAccount(p.GitAccountID, GitAccountInput{Name: "模拟 GitLab", Provider: GitProviderGitLab, BaseURL: base, Token: "another-fixture"}); err != nil {
					t.Fatal(err)
				}
			}
			return jsonResp(201, map[string]int{"id": 25, "iid": 2}), nil
		case "GET /api/v4/projects/team/demo/merge_requests/2":
			if switchAccount {
				t.Fatal("换账号后仍在使用旧凭据回读建单")
			}
			return jsonResp(200, map[string]any{"id": 25, "iid": 2, "author": map[string]int{"id": 12}, "source_project_id": 8, "target_project_id": 8, "state": "opened", "draft": remoteDraft, "title": "Draft: 重要变更", "description": "逐项确认", "source_branch": "dev/ui", "target_branch": "main", "sha": head}), nil
		default:
			t.Fatal(r.URL)
			return nil, errors.New("未知平台请求")
		}
	})
	// 无参重新预览，无返回值。核对展示的账号、标题和完整版本，失败终止。
	preview := func() {
		t.Helper()
		var v reviewPreview
		in.Ticket = ""
		if code := repoBatchRequest(t, m, p.ID, path+"preview", in, &v); code != 200 || !v.Draft || v.Title != "Draft: 重要变更" || v.Login != "tester" || v.Head != head || v.Base != target || v.Ticket == "" {
			t.Fatal(code, v)
		}
		in.Ticket = v.Ticket
	}
	// 接收 step（确认或查询）、want（期望状态）和 count（累计写入数），无返回值。重复创建或错误回执时终止。
	check := func(step, want string, count int) {
		t.Helper()
		var result reviewReceipt
		if code := repoBatchRequest(t, m, p.ID, path+step, in, &result); code != 200 || result.Outcome != want || writes != count {
			t.Fatal(code, result, writes)
		}
	}
	preview()
	if code := repoBatchRequest(t, m, p.ID, "collab/prs/2/review/receipt", in, nil); code != 409 {
		t.Fatal(code)
	}
	target = strings.Repeat("c", 40)
	check("confirm", "rejected", 0)
	preview()
	head = strings.Repeat("d", 40)
	check("confirm", "rejected", 0)
	preview()
	proposal.Draft = false
	check("confirm", "rejected", 0)
	proposal.Draft = true
	preview()
	check("confirm", "done", 1)
	check("confirm", "done", 1)
	check("receipt", "done", 1)
	preview()
	remoteDraft = false
	check("confirm", "unknown", 2)
	check("confirm", "unknown", 2)
	remoteDraft = true
	preview()
	switchAccount = true
	check("confirm", "unknown", 3)
	check("receipt", "unknown", 3)
	check("confirm", "unknown", 3)
}

// TestProposalCapabilities 以 t（测试上下文）验证草稿能力、分支短名和平台负载，无返回值。能力与实际参数不符即失败。
func TestProposalCapabilities(t *testing.T) {
	p := repository.ReviewProposal{Title: "标题", From: "feat/界面", To: "main", Draft: true}
	if p.Validate("", false) == nil || p.Validate("", true) != nil {
		t.Fatal("草稿能力未生效")
	}
	for _, name := range []string{"../main", "fork:topic", "refs/heads/main", "dev//x", "%2e%2e", "bad\nname", "main"} {
		other := p
		other.From = name
		if other.Validate("", true) == nil {
			t.Fatal(name)
		}
	}
	for _, provider := range []string{GitProviderGitHub, GitProviderGitLab, GitProviderGitea} {
		rr := ResolvedRemote{Provider: provider, Authed: true, RepoPath: "team/demo"}
		caps := rr.Capabilities()
		if !caps.ReviewCreate || caps.ReviewDraft != (provider != GitProviderGitea) {
			t.Fatal(provider, caps)
		}
		plan := reviewPlan{remote: rr, preview: reviewPreview{ReviewVersion: repository.ReviewVersion{Title: p.Title, From: p.From, To: p.To, Draft: caps.ReviewDraft}}}
		fields := plan.proposalPayload("正文")
		if provider == GitProviderGitHub && fields["draft"] != true || provider == GitProviderGitea && fields["draft"] != nil || provider == GitProviderGitLab && fields["description"] != "正文" {
			t.Fatal(provider, fields)
		}
	}
}
