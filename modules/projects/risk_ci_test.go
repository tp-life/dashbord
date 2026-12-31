// 本机 CI 风险契约用例。临时项目和模拟 HTTP 应答均在当前模块内创建，不使用真实 Git 凭据。
package projects

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// riskAccountChange 只实现测试所需的账号存在性查询，其他端口没有实现，意外读取凭据会使测试失败。
type riskAccountChange struct {
	GitAccountStore
	st      *Store
	project string
}

// GitAccountExistsV1 接收 ctx（查询上下文）和 id（账号标识），返回存在性或数据库错误。
// 模拟查询账号时另一端已改绑默认分支。单条写入独立提交，不与项目查询共用事务。
func (c riskAccountChange) GitAccountExistsV1(ctx context.Context, id string) (bool, error) {
	_, err := c.st.db.ExecContext(ctx, "UPDATE projects_items SET default_branch='next' WHERE id=?", c.project)
	return id == "account", err
}

// TestRiskSummaryRebind 接收 t（*testing.T），无返回值。即使旧分支没有任何失败，也不能用空应答解除新分支的风险。
func TestRiskSummaryRebind(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	wb.DB().SetMaxOpenConns(1)
	p, err := st.CreateProject(Project{Name: "检查期间改绑"})
	if err != nil {
		t.Fatal(err)
	}
	repo, branch := "owner/project", "main"
	if _, err = st.UpdateProjectMeta(p.ID, ProjectMeta{GithubRepo: &repo, DefaultBranch: &branch}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	st.hooks.GitAccounts = riskAccountChange{st: st, project: p.ID}
	now := time.Now()
	// 测试不启动观察器，模拟缓存只在读取前设置一次，避免依赖定时器或真实平台。
	m.ci.by[p.ID] = &ciState{repo: repo, resolved: "account", fetched: now}
	rows, missing, err := m.cachedFailures(t.Context(), now)
	if !errors.Is(err, errRiskChanged) || rows != nil || missing != nil {
		t.Fatal("改绑期间交付了旧快照", err)
	}
}

// TestFailureRiskPages 接收 t（测试上下文），无返回值。跨页混入旧版本、越权展示或输出原始平台资料即失败。
func TestFailureRiskPages(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "运行明细"})
	if err != nil {
		t.Fatal(err)
	}
	repo, branch := "owner/private", "main"
	if _, err := st.UpdateProjectMeta(p.ID, ProjectMeta{GithubRepo: &repo, DefaultBranch: &branch}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	router := chi.NewRouter()
	m.mountPlan(router)
	now := time.Now()
	state := &ciState{repo: repo, fetched: now}
	// 此模块未启动后台观察器，只在两次独立请求之间替换缓存，避免引入真实计时依赖。
	for n := riskPageSize + 1; n > 0; n-- {
		state.runs = append(state.runs, WorkflowRun{ID: int64(n), WorkflowID: 88, RunNumber: n, RunAttempt: 1, HeadBranch: branch, Status: "completed", Conclusion: "failure", UpdatedAt: now, DisplayTitle: "private"})
	}
	m.ci.by[p.ID] = state
	// summary 无参数，返回完整、可核实的单组汇总版本。意外空值和分组异常均终止测试。
	summary := func() string {
		t.Helper()
		rows, unknown, err := m.cachedFailures(t.Context(), now)
		if err != nil || len(unknown) != 0 || len(rows) != 1 || len(rows[0].Revision) != 64 {
			t.Fatal(rows, unknown, err)
		}
		return rows[0].Revision
	}
	// read 接收 s（完整查询）及 want（期望状态码），返回当前页。错误结果不允许附带运行明细。
	read := func(s riskSelection, want int) riskDetails {
		t.Helper()
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/development/risks/details", bytes.NewReader(raw)))
		var page riskDetails
		if w.Code != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || strings.Contains(w.Body.String(), "private") {
			t.Fatal(w.Code, w.Body.String())
		}
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
				t.Fatal(err)
			}
		} else if strings.Contains(w.Body.String(), "target") {
			t.Fatal("错误响应附带运行")
		}
		return page
	}
	s := riskSelection{Project: p.ID, Kind: "ci", Workflow: "88", Revision: summary()}
	first := read(s, 200)
	if len(first.Items) != riskPageSize || first.Next != "2" {
		t.Fatal(first)
	}
	s.After = first.Next
	last := read(s, 200)
	if len(last.Items) != 1 || last.Next != "" || last.Items[0].Target != "1" || last.Items[0].Revision != s.Revision {
		t.Fatal(last)
	}
	state.fetched = now.Add(time.Second)
	if summary() != s.Revision {
		t.Fatal("轮询刷新改变了证据")
	}
	state.runs[riskPageSize].RunAttempt++
	read(s, 409)
	s.Revision = summary()
	if page := read(s, 200); len(page.Items) != 1 || page.Items[0].Attempt != 2 {
		t.Fatal(page)
	}
	// 翻页期间改绑默认分支。原缓存只含旧分支，旧游标不能继续读取。随后替换为编号、结论和
	// 采样时刻均相同的合成运行，隔离验证分支身份本身足以令延后版本失效。
	nextBranch := "release"
	if _, err := st.UpdateProjectMeta(p.ID, ProjectMeta{DefaultBranch: &nextBranch}); err != nil {
		t.Fatal(err)
	}
	read(s, 409)
	for i := range state.runs {
		state.runs[i].HeadBranch = nextBranch
	}
	read(s, 409)
	nextRevision := summary()
	if nextRevision == s.Revision {
		t.Fatal("默认分支改绑沿用了原风险版本")
	}
	s.Revision = nextRevision
	if page := read(s, 200); len(page.Items) != 1 || page.Items[0].Revision != nextRevision {
		t.Fatal("重新核对后没有取得新分支的末页")
	}
	s.After = "02"
	read(s, 400)
	s.After = "999"
	read(s, 409)
	s.After, s.Workflow = "", "89"
	read(s, 409)
	s.Workflow = "88"
	state.fetched = now.Add(-3 * ciIdlePoll)
	read(s, 409)
	state.fetched, state.account = now, "other"
	read(s, 409)
	state.account, state.resolved = "", "deleted"
	read(s, 409)
	state.resolved = ""
	state.runs[0].Conclusion = "success"
	read(s, 409)
}

// TestCIRevokedDuringSample 接收 t（测试上下文），无返回值。在模拟网络返回前撤销账号，旧响应覆盖撤权状态或误清其他绑定时失败。
func TestCIRevokedDuringSample(t *testing.T) {
	_, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	p := &Project{ID: "p", GithubRepo: "owner/repo", GitAccountID: BuiltinGitHubAccountID}
	m.gh.auth.fixed = "test"
	m.ci.by[p.ID] = &ciState{repo: p.GithubRepo, account: p.GitAccountID}
	m.ci.by["other"] = &ciState{account: "other"}
	// 模拟请求接收 *http.Request，返回成功响应且无传输错误。在同一调用栈内精确安排失效顺序，无需睡眠或真实平台。
	m.gh.http = &http.Client{Transport: rtFunc(func(*http.Request) (*http.Response, error) {
		m.invalidateCIAccount(p.GitAccountID)
		return jsonResp(200, map[string]any{"workflow_runs": []WorkflowRun{{ID: 1}}}), nil
	})}
	if _, err := m.refreshCI(t.Context(), p); !errors.Is(err, context.Canceled) || m.ci.by[p.ID] != nil || m.ci.by["other"] == nil {
		t.Fatal("撤权期间接受了旧响应", err)
	}
	m.gh.auth.fixed = ""
	m.gh.auth.ghToken = nil
	m.ci.by[p.ID] = &ciState{repo: p.GithubRepo, account: p.GitAccountID, runs: []WorkflowRun{{ID: 2}}}
	if _, err := m.refreshCI(t.Context(), p); !errors.Is(err, errNoGitHubAuth) || len(m.ci.by[p.ID].runs) != 0 {
		t.Fatal("凭据消失后仍保留旧运行", err)
	}
}
