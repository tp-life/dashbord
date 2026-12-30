// 固定模拟 Gitea 响应，覆盖核验、最小写回、丢失回执和权限撤回。无需真实账号或外部网络。
package projects

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"dashbord/modules/projects/domain/issue"
	"dashbord/modules/projects/domain/repository"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/syncer"
)

// TestIssueExchange 接收 t（测试上下文），无返回值。重复创建、越权写入、未选正文泄露或恢复丢失时终止。
func TestIssueExchange(t *testing.T) {
	// 接收 t（*testing.T），无返回值。保留成功回读路径，避免只覆盖异常恢复。
	t.Run("正常回读", func(t *testing.T) { exerciseIssueExchange(t, false) })
	// 接收 t（*testing.T），无返回值。平台已写入后更换密钥，回执失效应保留原共同版本。
	t.Run("写后换密钥", func(t *testing.T) { exerciseIssueExchange(t, true) })
}

// exerciseIssueExchange 接收 t（*testing.T）和 rotate（bool，写入后是否立即更换凭据）。
// 无返回值。两条路径最终应得到相同的共同版本与备份，重复写入、撤权后访问或恢复丢失时终止。
func exerciseIssueExchange(t *testing.T, rotate bool) {
	const base = "https://forge.invalid"
	st, p := collabFixture(t, "", base)
	if _, err := st.UpdateGitAccount(p.GitAccountID, GitAccountInput{Name: "模拟平台", Provider: GitProviderGitea, BaseURL: base, Token: "fixture-only"}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	title := "原始标题"
	writes := 0
	denied := false
	// r（平台 HTTP 请求）只可访问固定仓库和编号。返回模拟回执，无真实写入，检测到多传字段即失败。
	m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
		if denied {
			return jsonResp(403, map[string]string{}), nil
		}
		if r.URL.Path == "/api/v1/repos/team/demo" && r.Method == "GET" {
			return jsonResp(200, map[string]int64{"id": 8}), nil
		}
		if r.URL.Path != "/api/v1/repos/team/demo/issues/12" {
			t.Fatal(r.URL)
		}
		if r.Method == "PATCH" {
			var fields map[string]string
			if json.NewDecoder(r.Body).Decode(&fields) != nil || len(fields) != 1 || fields["title"] != "我的标题" {
				t.Fatal(fields)
			}
			writes++
			title = fields["title"]
			// 平台已经完成更新，但应用还没有收到回执。此刻换密钥，原连接必须停止访问，
			// 不能把未回读的结果登记为共同版本，用户下一次重新比较时也不能重复发送相同字段。
			if rotate {
				if _, err := st.UpdateGitAccount(p.GitAccountID, GitAccountInput{Name: "模拟平台", Provider: GitProviderGitea, BaseURL: base, Token: "fixture-only-new"}); err != nil {
					t.Fatal(err)
				}
			}
		} else if r.Method != "GET" {
			t.Fatal(r.Method)
		}
		return jsonResp(200, map[string]any{"id": 123, "number": 12, "html_url": base + "/team/demo/issues/12?private=1", "state": "open", "title": title, "body": "不导入的正文", "labels": []any{map[string]string{"name": "已确认"}}}), nil
	})
	router := chi.NewRouter()
	m.Mount(router)
	key := repository.IssueTaskID(p.ID, GitProviderGitea, base, 8, 123)
	// post 接收 in（浏览器选择）及 code（期望状态），返回预览。写入回执另按真实任务核对，响应异常终止。
	post := func(in issueRequest, code int) issuePreview {
		t.Helper()
		in.ImportID = key
		data, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/projects-hub/"+p.ID+"/collab/issues/12/exchange", bytes.NewReader(data)))
		var view issuePreview
		if w.Code != code || json.Unmarshal(w.Body.Bytes(), &view) != nil || bytes.Contains(w.Body.Bytes(), []byte("fixture-only")) {
			t.Fatal(w.Code, w.Body.String())
		}
		return view
	}
	first := post(issueRequest{}, 200)
	if first.ImportID != key || first.IssueNumber != 12 || first.Local != nil {
		t.Fatal("首次预览没有准确的议题身份", first)
	}
	create := issueRequest{Token: first.Token, Creating: true, Choices: issue.Choices{"title": "pull", "labels": "pull"}}
	post(create, 200)
	task, err := st.GetTask(key)
	if err != nil || task.Description != "" || task.details().Issue == nil || len(task.details().IssueLabels) != 1 {
		t.Fatal(task, err)
	}
	task.Title = "我的标题"
	if _, err = st.UpdateTask(key, *task); err != nil {
		t.Fatal(err)
	}
	post(create, 200)
	view := post(issueRequest{}, 200)
	if view.Local == nil || view.Changes["title"] != "local" {
		t.Fatal(view)
	}
	push := issueRequest{Token: view.Token, Choices: issue.Choices{"title": "push"}}
	post(push, 403)
	push.ConfirmRemote = true
	title = "平台修改"
	post(push, 409)
	view = post(issueRequest{}, 200)
	if view.Changes["title"] != "both" || writes != 0 {
		t.Fatal(view, writes)
	}
	push.Token = view.Token
	if rotate {
		post(push, 502)
		unconfirmed, err := st.GetTask(key)
		if err != nil || unconfirmed.details().Issue == nil || unconfirmed.details().Issue.Base["title"].Revision != 1 || writes != 1 {
			t.Fatal("失去回执后推进共同版本或自动重试", unconfirmed, writes, err)
		}
		post(push, 409)
		aligned := post(issueRequest{}, 200)
		if aligned.Changes["title"] != "same" || aligned.Token == view.Token {
			t.Fatal("未重新读取两端和新账号", aligned)
		}
		// 一致的标题只需确认共同版本，无需再次发起平台写入。
		post(issueRequest{Token: aligned.Token, Choices: issue.Choices{"title": "pull"}}, 200)
	} else {
		post(push, 200)
		post(push, 409)
	}
	denied = true
	post(issueRequest{}, 409)
	if writes != 1 {
		t.Fatal(writes)
	}
	records, err := NewProjectsAdapter(st).ExportAll(t.Context(), syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range records {
		if bytes.Contains(row.Payload, []byte("不导入的正文")) || bytes.Contains(row.Payload, []byte("private=1")) || bytes.Contains(row.Payload, []byte("fixture-only")) {
			t.Fatal("未确认信息进入备份")
		}
	}
	wb, other := openTestProjectsStore(t)
	if _, err := NewProjectsAdapter(other).RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	saved, err := other.GetTask(key)
	if err != nil || saved.Title != "我的标题" || saved.details().Issue == nil || saved.details().Issue.Base["title"].Revision != 2 {
		t.Fatal(saved, err)
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
