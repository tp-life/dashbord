// 交付 CI 能力使用项目自己的只读平台替身。拒绝外部身份、越权操作和错提交，避免使用真实账号或部署夹具。
package projects

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/broker"
)

// TestDeploymentCIScope 接收 t（*testing.T，测试上下文），无返回值。未核对权限就发起请求、复用旧结果或泄露平台私有数据均失败。
func TestDeploymentCIScope(t *testing.T) {
	st, p := collabFixture(t, "", "https://git.example.org")
	if _, err := st.UpdateGitAccount(p.GitAccountID, GitAccountInput{Name: "核对账号", Provider: GitProviderGitLab, BaseURL: "https://git.example.org", Token: "fixture-token"}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	commit := strings.Repeat("a", 40)
	status := "success"
	calls := 0
	// 接收 req（*http.Request，平台读操作），返回模拟远端仓库或运行详情。任何其他目标或请求方法均使测试失败。
	m.testTransport = rtFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != http.MethodGet || req.Header.Get("PRIVATE-TOKEN") != "fixture-token" {
			t.Fatal("请求方法或绑定不正确")
		}
		if strings.HasSuffix(req.URL.Path, "/team/demo") {
			return jsonResp(200, map[string]int{"id": 11}), nil
		}
		if strings.HasSuffix(req.URL.Path, "/pipelines/17") {
			return jsonResp(200, map[string]any{"id": 17, "ref": "main", "sha": commit, "status": status, "updated_at": "2026-12-30T01:02:03Z"}), nil
		}
		t.Fatal("不应访问其他平台资源")
		return nil, nil
	})
	raw, err := json.Marshal(deploymentCIQuery{Project: p.ID, Run: 17, Commit: commit, Digest: strings.Repeat("b", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.readDeploymentCI(t.Context(), broker.BuiltinCaller("unknown"), json.RawMessage(raw)); !errors.Is(err, broker.ErrCapabilityDenied) || calls != 0 {
		t.Fatal(err, calls)
	}
	caller := broker.BuiltinCaller("deploy")
	value, err := m.readDeploymentCI(t.Context(), caller, json.RawMessage(raw))
	data, ok := value.([]byte)
	var result deploymentCIResult
	if err != nil || !ok || json.Unmarshal(data, &result) != nil || !result.Passed || result.Matched || result.Commit != commit || result.Revision == "" ||
		strings.Contains(string(data), "fixture-token") || strings.Contains(string(data), "git.example.org") {
		t.Fatal("响应字段不合约定", err)
	}
	status = "failed"
	if _, err = m.readDeploymentCI(t.Context(), caller, json.RawMessage(raw)); err == nil {
		t.Fatal("沿用了上次成功结果")
	}
	status = "success"
	commit = strings.Repeat("c", 40)
	if _, err = m.readDeploymentCI(t.Context(), caller, json.RawMessage(raw)); err == nil {
		t.Fatal("接受不同提交")
	}
}

// TestCIArchiveLifetime 接收 t（*testing.T，测试上下文），无返回值。摘要不符、已过期和未知有效期都不能证明同包。
func TestCIArchiveLifetime(t *testing.T) {
	now := time.Now()
	until := now.Add(time.Hour)
	digest := strings.Repeat("a", 64)
	page := ciArtifactPage{Artifacts: []ciArtifact{{Digest: "sha256:" + digest, Bytes: 3, Expires: &until}}}
	if !matchesCIArchive(page, digest, now) || matchesCIArchive(page, digest, until) || matchesCIArchive(page, strings.Repeat("b", 64), now) {
		t.Fatal("失效时间或摘要核对异常")
	}
	page.Artifacts[0].Expires = nil
	if matchesCIArchive(page, digest, now) {
		t.Fatal("无有效期仍宣称命中")
	}
}

// TestDeploymentBranchEvidence 接收 t（*testing.T，测试上下文），无返回值。只使用本模块的平台替身。
// 同名外仓分支、分支推进或取证期间重新运行不能生成可用于自动发布的肯定答复，否则失败。
func TestDeploymentBranchEvidence(t *testing.T) {
	const base = "https://forge.invalid"
	st, p := collabFixture(t, "", base)
	if _, err := st.UpdateGitAccount(p.GitAccountID, GitAccountInput{Name: "模拟 GitHub", Provider: GitProviderGitHub, BaseURL: base, Token: "test-only"}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	commit, digest := strings.Repeat("a", 40), strings.Repeat("b", 64)
	head, repo, reads, rerun := commit, 8, 0, false
	// 接收 req（*http.Request，只读平台调用），返回固定仓库样本及空错误。额外请求或非只读操作直接报告失败。
	m.testTransport = rtFunc(func(req *http.Request) (*http.Response, error) {
		path := strings.TrimPrefix(strings.TrimPrefix(req.URL.Path, "/api/v3"), "/repos/team/demo")
		switch req.Method + " " + path {
		case "GET ":
			return jsonResp(200, map[string]int{"id": 8}), nil
		case "GET /actions/runs/17":
			reads++
			attempt := 1
			if rerun && reads > 1 {
				attempt = 2
			}
			return jsonResp(200, map[string]any{"id": 17, "workflow_id": 13, "run_attempt": attempt, "event": "push", "status": "completed", "conclusion": "success", "head_sha": commit, "head_branch": "main", "head_repository": map[string]int{"id": repo}, "updated_at": "2026-12-30T01:02:03Z"}), nil
		case "GET /actions/runs/17/artifacts":
			return jsonResp(200, map[string]any{"artifacts": []any{map[string]any{"size_in_bytes": 12, "expires_at": time.Now().Add(time.Hour), "digest": "sha256:" + digest}}}), nil
		case "GET /branches/main":
			return jsonResp(200, map[string]any{"name": "main", "commit": map[string]string{"sha": head}}), nil
		}
		t.Fatal("意外的平台操作", req.Method, path)
		return nil, nil
	})
	raw, err := json.Marshal(deploymentCIQuery{Project: p.ID, Run: 17, Commit: commit, Digest: digest})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		reads = 0
		switch i {
		case 1:
			head = strings.Repeat("c", 40)
		case 2:
			head, repo = commit, 9
		case 3:
			repo, rerun = 8, true
		}
		value, err := m.readDeploymentCI(t.Context(), broker.BuiltinCaller("deploy"), json.RawMessage(raw))
		if rerun {
			if !errors.Is(err, errDeploymentCI) {
				t.Fatal("取证期间重跑仍通过", err)
			}
			continue
		}
		var result deploymentCIResult
		data, ok := value.([]byte)
		if err != nil || !ok || json.Unmarshal(data, &result) != nil || !result.Matched || result.BranchHead != (i == 0) || i == 0 && reads != 2 {
			t.Fatal("分支来源判断不一致", i, err)
		}
	}
}
