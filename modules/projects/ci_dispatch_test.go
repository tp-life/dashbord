// 项目手动触发只使用临时库和模拟平台，覆盖无本机目录的远端绑定。不得连接真实平台。
package projects

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestCIDispatchScope 接收 t（*testing.T），无返回值。若缺少预览仍能外发、确认可重放、输入或仓库变化未阻断则失败。
func TestCIDispatchScope(t *testing.T) {
	for _, provider := range []string{GitProviderGitHub, GitProviderGitLab} {
		// 每个平台用独立的数据库和票据表，测试串行推进以精确判断每一步的外发次数。
		t.Run(provider, func(t *testing.T) {
			const base = "https://forge.invalid"
			st, p := collabFixture(t, "", base)
			account := GitAccountInput{Name: "模拟账号", Provider: provider, BaseURL: base, Token: "fixture-private"}
			if _, err := st.UpdateGitAccount(p.GitAccountID, account); err != nil {
				t.Fatal(err)
			}
			m := NewWithStore(st)
			owner := "first"
			// 身份解析器接收宿主请求（*http.Request），返回当前工作台用户，无错误。平台账号保持不变。
			m.DraftOwner = func(*http.Request) string { return owner }
			router := chi.NewRouter()
			m.Mount(router)
			path := "/projects-hub/" + p.ID + "/ci/"
			input := ciDispatch{Workflow: ".gitlab-ci.yml", Ref: "main"}
			endpoint := "/team/demo/pipeline"
			if provider == GitProviderGitHub {
				input.Workflow = "build.yml"
				input.Inputs = map[string]string{"sample": "input-private"}
				endpoint = "/team/demo/actions/workflows/build.yml/dispatches"
			}
			repoID, posts := 71, 0
			changeAccount := false
			restart := false
			// 接收 req（平台请求），返回模拟仓库标识或受理响应。任何其他调用、异常请求体或错误平台立即失败。
			m.testTransport = rtFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == "GET" && strings.HasSuffix(req.URL.Path, "/team/demo") {
					// 仓库核对成功时模拟停用又恢复，原请求已经领取确认，清空待确认表不足以阻止派发。
					if restart {
						m.setExecutionEnabled(false)
						m.setExecutionEnabled(true)
					}
					// 在返回仓库编号前串行轮换凭据，无需睡眠或并发写库，确定性覆盖读取期间授权改变的场景。
					if changeAccount {
						changed := account
						changed.Token = "rotated-private"
						if _, err := st.UpdateGitAccount(p.GitAccountID, changed); err != nil {
							t.Fatal(err)
						}
					}
					return jsonResp(200, map[string]int{"id": repoID}), nil
				}
				if req.Method != "POST" || !strings.HasSuffix(req.URL.Path, endpoint) {
					t.Fatal("非预期的平台请求", req.Method, req.URL.Path)
				}
				var body ciDispatch
				if json.NewDecoder(req.Body).Decode(&body) != nil || body.Ref != "main" || body.Approval != "" || body.Source != "" ||
					provider == GitProviderGitHub && body.Inputs["sample"] != "input-private" || provider == GitProviderGitLab && len(body.Inputs) != 0 {
					t.Fatal("平台请求内容与原始选择不符")
				}
				posts++
				return jsonResp(201, map[string]int{"id": 81}), nil
			})

			// 从页面使用的只读接口取得来源。远端项目没有工作树，也应当能在宿主授权后核对来源并运行。
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+"local", nil))
			var local struct{ Source string }
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &local) != nil || local.Source == "" {
				t.Fatal("缺少远端项目来源")
			}
			input.Source = local.Source
			// 接收 suffix（阶段路径）和 want（期望状态码），返回预览票据，其他阶段返回空串。错误信息不能泄漏凭据或输入。
			send := func(suffix string, want int) string {
				t.Helper()
				raw, err := json.Marshal(input)
				if err != nil {
					t.Fatal(err)
				}
				w := httptest.NewRecorder()
				router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path+"dispatch"+suffix, bytes.NewReader(raw)))
				if w.Code != want || strings.Contains(w.Body.String(), "private") {
					t.Fatalf("响应状态 %d，期望 %d，或内容未脱敏", w.Code, want)
				}
				var reply struct{ Approval, Source, Repository, Provider, Workflow, Ref string }
				if suffix == "/preview" && want == 200 && (json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Approval == "" ||
					reply.Source != input.Source || reply.Repository != "team/demo" || reply.Provider != provider || reply.Workflow != input.Workflow || reply.Ref != input.Ref) {
					t.Fatal("一次性确认与目标不符")
				}
				return reply.Approval
			}
			send("", 410)
			send("/confirm", 400)
			input.Approval = send("/preview", 200)
			// 接收能力名（string），返回临时宿主的权限判断，无错误。仅撤销项目脚本权限，模块和账号不变。
			m.hostAllows = func(capability string) bool { return capability != "projects.scripts" }
			send("/confirm", 409)
			m.hostAllows = nil
			send("/confirm", 409)
			input.Approval = ""
			input.Approval = send("/preview", 200)
			owner = "second"
			send("/confirm", 409)
			owner = "first"
			send("/confirm", 409)
			input.Approval = ""
			input.Approval = send("/preview", 200)
			restart = true
			send("/confirm", 409)
			input.Approval = ""
			send("/preview", 409)
			restart = false
			changeAccount = true
			send("/preview", 409)
			changeAccount = false
			if _, err := st.UpdateGitAccount(p.GitAccountID, account); err != nil {
				t.Fatal(err)
			}
			// 清空引用会在查询仓库之前失败。即使之后恢复原分支，也需要一次新的预览。
			input.Approval = send("/preview", 200)
			input.Ref = ""
			send("/confirm", 400)
			input.Ref = "main"
			send("/confirm", 409)
			input.Approval = ""
			// 来源核对失败早于平台取证。恢复原参数也不得凭同一票据触发工作流。
			input.Approval = send("/preview", 200)
			original := input.Source
			input.Source = "stale"
			send("/confirm", 409)
			input.Source = original
			send("/confirm", 409)
			input.Approval = ""
			input.Approval = send("/preview", 200)
			repoID++
			send("/confirm", 409)
			input.Approval = ""
			input.Approval = send("/preview", 200)
			if provider == GitProviderGitHub {
				input.Inputs["sample"] = "changed"
			} else {
				input.Ref = "changed"
			}
			send("/confirm", 409)
			if posts != 0 {
				t.Fatal("预览、无效确认或旧接口触发了流水线")
			}

			input.Ref, input.Approval = "main", ""
			if provider == GitProviderGitHub {
				input.Inputs["sample"] = "input-private"
			}
			input.Approval = send("/preview", 200)
			send("/confirm", 200)
			send("/confirm", 409)
			if posts != 1 {
				t.Fatal("流水线触发次数不符", posts)
			}
		})
	}
}
