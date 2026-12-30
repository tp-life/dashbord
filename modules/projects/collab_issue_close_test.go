// 平台关闭只在内存模拟的三种托管服务上执行，不对真实账号或仓库发起写入。
package projects

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestIssueCloseBinding 接收 t（*testing.T），无返回值。项目切换、同号重建、更新冲突、虚假成功或重放导致额外关闭时失败。
// 先按列表导入本地任务，再独立关闭远端，核对本地状态和版本不受影响。
func TestIssueCloseBinding(t *testing.T) {
	const base = "https://forge.invalid"
	for _, provider := range []string{GitProviderGitHub, GitProviderGitLab, GitProviderGitea} {
		// 接收 t（*testing.T，当前平台的独立临时库），无返回值。请求路径、身份或最小写入字段不符时立即失败。
		t.Run(provider, func(t *testing.T) {
			st, p := collabFixture(t, "", base)
			account := GitAccountInput{Name: "核验账号", Provider: provider, BaseURL: base, Token: "fixture-token"}
			if _, err := st.UpdateGitAccount(p.GitAccountID, account); err != nil {
				t.Fatal(err)
			}
			m := NewWithStore(st)
			prefix := map[string]string{"github": "/api/v3/repos/team/demo", "gitlab": "/api/v4/projects/team/demo", "gitea": "/api/v1/repos/team/demo"}[provider]
			repo, title, state := 8, "待确认", "open"
			writes, apply, rotate := 0, false, false
			// 接收 r（*http.Request），返回平台响应与空错误。可在详情等待期间切换凭据，或模拟成功响应后状态仍开放。
			m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == prefix && r.Method == "GET" {
					return jsonResp(200, map[string]int{"id": repo}), nil
				}
				if r.Method != "GET" {
					method, field, value := "PATCH", "state", "closed"
					if provider == GitProviderGitLab {
						method, field, value = "PUT", "state_event", "close"
					}
					var body map[string]string
					if r.Method != method || r.URL.Path != prefix+"/issues/12" ||
						json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || body[field] != value {
						t.Fatal("关闭中夹带其他字段或路径错误", r.Method, r.URL.Path, body)
					}
					writes++
					if apply {
						state = "closed"
					}
					return jsonResp(200, map[string]string{"state": "closed"}), nil
				}
				link := base + "/team/demo/issues/12"
				item := map[string]any{"id": 123, "number": 12, "title": title, "state": state, "body": "本期", "labels": []string{}, "html_url": link}
				if provider == GitProviderGitLab {
					item["iid"], item["web_url"], item["description"] = 12, link, "本期"
					if state == "open" {
						item["state"] = "opened"
					}
				}
				switch r.URL.Path {
				case prefix + "/issues":
					return jsonResp(200, []any{item}), nil
				case prefix + "/issues/12":
					if rotate {
						rotate = false
						account.Token = "fixture-token-next"
						if _, err := st.UpdateGitAccount(p.GitAccountID, account); err != nil {
							t.Fatal(err)
						}
					}
					return jsonResp(200, item), nil
				default:
					t.Fatal(r.URL.Path)
					return nil, nil
				}
			})
			router := chi.NewRouter()
			m.Mount(router)
			// 接收 suffix（string，议题操作）、input（任意请求值，空值表示读取列表）、code（int，预期状态）。
			// 返回响应字节。HTTP 状态不符或响应包含模拟令牌时中止。
			call := func(suffix string, input any, code int) []byte {
				t.Helper()
				method := "GET"
				if input != nil {
					method = "POST"
				}
				raw, err := json.Marshal(input)
				if err != nil {
					t.Fatal(err)
				}
				w := httptest.NewRecorder()
				router.ServeHTTP(w, httptest.NewRequest(method, "/projects-hub/"+p.ID+"/collab/issues"+suffix, bytes.NewReader(raw)))
				if w.Code != code || bytes.Contains(w.Body.Bytes(), []byte("fixture-token")) {
					t.Fatal(w.Code, w.Body.String())
				}
				return w.Body.Bytes()
			}
			// 无参数，返回实际列表提供的来源和版本。缺少任一项则不能进行本次关闭。
			selection := func() map[string]string {
				t.Helper()
				var result struct{ Issues []RemoteIssue }
				if err := json.Unmarshal(call("", nil, 200), &result); err != nil || len(result.Issues) != 1 ||
					result.Issues[0].CloseVersion == "" || result.Issues[0].ImportID == "" {
					t.Fatal("没有可复核的列表版本", result, err)
				}
				return map[string]string{"import_id": result.Issues[0].ImportID, "close_version": result.Issues[0].CloseVersion}
			}
			const closePath = "/12/close"
			old := selection()
			call("/12/import-task/v2", old, 200)
			local, err := st.GetTask(old["import_id"])
			if err != nil {
				t.Fatal(err)
			}
			call(closePath, map[string]string{}, 400)
			repo++
			call(closePath, old, 409)
			repo--
			title = "另一端修改"
			call(closePath, old, 409)
			current := selection()
			rotate = true
			call(closePath, current, 409)
			call(closePath, current, 409)
			if writes != 0 {
				t.Fatal("过期确认触发了写入", writes)
			}
			current = selection()
			call(closePath, current, 409)
			if writes != 1 {
				t.Fatal("回读不符时自动重试或未发出写入", writes)
			}
			apply = true
			current = selection()
			var receipt RemoteIssue
			if err := json.Unmarshal(call(closePath, current, 200), &receipt); err != nil || receipt.ImportID != local.ID ||
				receipt.Number != 12 || receipt.State != "closed" {
				t.Fatal("未核实平台关闭结果", receipt, err)
			}
			call(closePath, current, 409)
			after, err := st.GetTask(local.ID)
			if err != nil || writes != 2 || after.Status != TaskTodo || !after.UpdatedAt.Equal(local.UpdatedAt) {
				t.Fatal("重复关闭或连带修改了本地任务", writes, after, err)
			}
		})
	}
}
