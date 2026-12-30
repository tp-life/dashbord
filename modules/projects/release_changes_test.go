// 发布草稿回归在临时仓库固定完整提交。候选仅供审阅，生成说明不能修改标签、任务或版本计划。
package projects

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/board"
)

// TestReleaseChangesScope 接收 t（隔离仓库和项目库），无返回值。范围越界、来源错配或使用短号生成成功时失败。
func TestReleaseChangesScope(t *testing.T) {
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "范围", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	from := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "tag", "-a", "v1.0.0", "-m", "stable")
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "feat: selected")
	to := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "fix: later")
	path := p.ID + "/release"
	var plan ReleasePlan
	w := taskRequest(t, st, http.MethodGet, path, nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil || plan.BaseSHA != from || plan.HeadSHA == to {
		t.Fatal(w.Body.String())
	}
	query := url.Values{"source_key": {plan.Source}, "target": {plan.Target}, "from": {from}, "to": {to}}
	w = taskRequest(t, st, http.MethodGet, path+"/changes?"+query.Encode(), nil)
	var view releaseChanges
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Count != 1 || view.Level != "minor" || !strings.Contains(view.Notes, "selected") || strings.Contains(view.Notes, "later") {
		t.Fatal("指定提交范围未被保留", w.Body.String())
	}
	query.Set("source_key", "stale")
	if w = taskRequest(t, st, http.MethodGet, path+"/changes?"+query.Encode(), nil); w.Code != 409 {
		t.Fatal("不同仓库来源被接受", w.Code)
	}
	for _, pair := range [][2]string{{to, from}, {from[:8], to}, {from, "HEAD"}, {from, ""}} {
		if _, err := releaseCommits(t.Context(), dir, pair[0], pair[1]); err == nil {
			t.Fatal("无效范围被接受", pair)
		}
	}
	if plans, err := st.releasePlans(p.ID); err != nil || len(plans) != 0 || fixtureGit(t, dir, "tag", "--list") != "v1.0.0" {
		t.Fatal("生成说明产生了写入", err)
	}
}

// TestReleaseHints 接收 t（测试上下文），无返回值。已解除、仅本机扫描或不在范围的关联被纳入以及同一任务重复时失败。
func TestReleaseHints(t *testing.T) {
	sha := strings.Repeat("a", 40)
	manual := board.DevelopmentRef{Version: 1, Value: "commit:" + sha}
	tasks := []Task{
		{ID: "both", Number: 1, Work: &board.Work{Deliveries: board.Deliveries{sha: {}}, Development: board.Development{"linked": manual}}},
		{ID: "manual", Number: 2, Work: &board.Work{Development: board.Development{"linked": manual}}},
		{ID: "removed", Number: 3, Work: &board.Work{Development: board.Development{"gone": {Version: 2}}}},
		{ID: "scan", Number: 4, Commits: []TaskCommit{{SHA: sha}}},
		{ID: "other", Number: 5, Work: &board.Work{Deliveries: board.Deliveries{strings.Repeat("b", 40): {}}}},
	}
	got := releaseHints(tasks, []Commit{{SHA: sha}})
	if len(got) != 2 || got[0].ID != "both" || got[1].ID != "manual" {
		t.Fatal("任务关联越界或未去重", got)
	}
}
