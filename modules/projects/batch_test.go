// 本文件验证列表多选与批量归档的服务端边界，防止空集合扩大为全库。
package projects

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// submitBatch 用 t（*testing.T）把 body（任意可编码请求）发给 m（*Module），返回响应记录。
// 编码失败时立即终止。使用实际模块路由，不依赖宿主或真实 Git 平台。
func submitBatch(t *testing.T, m *Module, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r := chi.NewRouter()
	m.Mount(r)
	path := "/projects-hub/batch/v2"
	if input, ok := body.(map[string]any); ok && input["action"] == "pull_behind" {
		path = "/projects-hub/batch/pull"
	}
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(b))))
	return w
}

// TestProjectBatchGuard 用 t（*testing.T）模拟筛选、项目版本漂移和旧客户端，无返回值。
// 预览写库、过期目标部分执行、隐式扩大范围或出站标识不一致时失败。
func TestProjectBatchGuard(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	a, err := st.CreateProject(Project{Name: "A", Slug: "a"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateProject(Project{Name: "B", Slug: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTask(Task{ProjectID: a.ID, Title: "保留"}); err != nil {
		t.Fatal(err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	first := map[string]any{"id": a.ID, "updated_at": a.UpdatedAt}
	second := map[string]any{"id": b.ID, "updated_at": b.UpdatedAt}
	body := map[string]any{"action": "archive", "targets": []any{first, second}, "preview": true}
	if w := submitBatch(t, m, body); w.Code != 200 || !strings.Contains(w.Body.String(), `"tasks":1`) {
		t.Errorf("预览失败 %d %s", w.Code, w.Body.String())
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("预览产生出站", err)
	}
	name := "B 已更新"
	if _, err := st.UpdateProjectMeta(b.ID, ProjectMeta{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	body["preview"] = false
	if w := submitBatch(t, m, body); w.Code != 409 {
		t.Errorf("版本冲突未拒绝 %d", w.Code)
	}
	for _, req := range []any{
		map[string]any{"action": "archive", "targets": []any{first}},
		map[string]any{"action": "pull_behind", "preview": false},
		map[string]any{"action": "pull_behind", "ids": []string{" "}},
		map[string]any{"action": "archive", "ids": []string{b.ID}},
		map[string]any{"action": "archive", "preview": false, "targets": []any{first, first}},
		map[string]any{"action": "archive", "preview": false, "targets": []any{first, map[string]any{"id": "missing", "updated_at": a.UpdatedAt}}},
	} {
		if w := submitBatch(t, m, req); w.Code < 400 || w.Code >= 500 {
			t.Errorf("缺少明确范围或版本的请求未被拒绝 %d", w.Code)
		}
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("拒绝后仍写入", n, err)
	}
	body["targets"] = []any{first}
	if w := submitBatch(t, m, body); w.Code != 200 {
		t.Fatalf("归档失败 %d %s", w.Code, w.Body.String())
	}
	if got, err := st.GetProject(a.ID); err != nil || !got.Archived {
		t.Fatal("未归档 A", err)
	}
	if got, err := st.GetProject(b.ID); err != nil || got.Archived {
		t.Fatal("隐藏的 B 被归档", err)
	}
	rows, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != 1 || rows[0].Deleted || rows[0].EntityID != a.ID {
		t.Fatal("归档出站错误", rows, err)
	}
}

// TestProjectBatchRollback 使用 t（*testing.T）运行路由与数据库故障注入，无返回值。
// 旧客户端能执行、第二条写入失败时第一条仍生效或产生出站记录时失败。
func TestProjectBatchRollback(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	r := chi.NewRouter()
	m.Mount(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/batch", strings.NewReader(`{"action":"pull_behind"}`)))
	if w.Code != http.StatusGone {
		t.Fatalf("旧协议未停用 %d", w.Code)
	}
	var targets []batchTarget
	for _, slug := range []string{"first", "last"} {
		p, err := st.CreateProject(Project{Name: slug, Slug: slug})
		if err != nil {
			t.Fatal(err)
		}
		targets = append(targets, batchTarget{ID: p.ID, UpdatedAt: p.UpdatedAt})
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	// 仅在隔离库内终止最后一个 UPDATE，避免写入前的范围校验掩盖事务部分提交。
	if _, err := st.db.Exec(`CREATE TRIGGER stop_last BEFORE UPDATE OF archived ON projects_items
		WHEN OLD.slug='last' BEGIN SELECT RAISE(ABORT, '模拟写入失败'); END`); err != nil {
		t.Fatal(err)
	}
	if w := submitBatch(t, m, map[string]any{"action": "archive", "targets": targets, "preview": false}); w.Code != 500 {
		t.Fatalf("未报告写入失败 %d %s", w.Code, w.Body.String())
	}
	for _, target := range targets {
		got, err := st.GetProject(target.ID)
		if err != nil || got.Archived || !got.UpdatedAt.Equal(target.UpdatedAt) {
			t.Fatal("回滚后状态或版本发生变化", err)
		}
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("回滚后产生出站记录", n, err)
	}
}

// TestProjectBatchPull 使用 t（*testing.T）在同一个临时仓库以本地分支模拟上游，无返回值。
// 预览提前执行、停用后复用旧批准、切换分支后继续执行、或回到已确认分支无法快进时失败。全程不访问网络。
func TestProjectBatchPull(t *testing.T) {
	dir := newFixtureRepo(t)
	fixtureGit(t, dir, "switch", "-c", "source")
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "next")
	next := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "switch", "main")
	fixtureGit(t, dir, "branch", "--set-upstream-to=source", "main")
	g, err := gitStatus(t.Context(), dir)
	if err != nil || g.Behind != 1 {
		t.Fatal("准备本地上游", err, g)
	}
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "Local", Slug: "local", LocalDir: dir, RepoRemote: "https://example.invalid/team/local.git"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProjectGit(p.ID, &g.GitSnapshot); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	target := batchTarget{ID: p.ID, UpdatedAt: p.UpdatedAt, Branch: g.Branch, Head: g.HeadSHA, Upstream: g.Upstream, Behind: g.Behind}
	body := map[string]any{"action": "pull_behind", "targets": []batchTarget{target}, "preview": true}
	preview := submitBatch(t, m, body)
	var reply struct {
		Results []batchItemResult `json:"results"`
	}
	if preview.Code != 200 || json.Unmarshal(preview.Body.Bytes(), &reply) != nil || len(reply.Results) != 1 || reply.Results[0].Pull == nil || reply.Results[0].Pull.To != next || fixtureGit(t, dir, "rev-parse", "HEAD") != target.Head {
		t.Fatal("预览失败或执行了拉取", preview.Body.String())
	}
	// 同一项目连续预览时，分支和目标完全相同也应能区分两份回执。
	again := submitBatch(t, m, body)
	if again.Code != 200 || strings.Contains(again.Body.String(), reply.Results[0].Pull.Proof) {
		t.Fatal("同一仓库复用了旧预览摘要")
	}
	body["preview"] = false
	if w := submitBatch(t, m, body); !strings.Contains(w.Body.String(), `"outcome":"skipped"`) {
		t.Fatal("未提供预览凭据仍执行", w.Body.String())
	}
	target.PullProof = reply.Results[0].Pull.Proof
	body["targets"] = []batchTarget{target}
	// 仓库状态保持不变，只切换项目模块。恢复后必须重新预览，不能用重新启用前的证明合入本地上游。
	m.setExecutionEnabled(false)
	if w := submitBatch(t, m, body); w.Code != http.StatusForbidden {
		t.Fatal("停用时未拒绝快进", w.Code)
	}
	m.setExecutionEnabled(true)
	if w := submitBatch(t, m, body); w.Code != 200 || !strings.Contains(w.Body.String(), `"outcome":"skipped"`) || fixtureGit(t, dir, "rev-parse", "HEAD") != target.Head {
		t.Fatal("恢复后复用了快进批准", w.Body.String())
	}
	old := target.PullProof
	target.PullProof = ""
	body["preview"], body["targets"] = true, []batchTarget{target}
	renewed := submitBatch(t, m, body)
	reply.Results = nil
	if renewed.Code != 200 || json.Unmarshal(renewed.Body.Bytes(), &reply) != nil || len(reply.Results) != 1 || reply.Results[0].Pull == nil || reply.Results[0].Pull.Proof == old {
		t.Fatal("恢复后没有新预览", renewed.Body.String())
	}
	target.PullProof = reply.Results[0].Pull.Proof
	body["targets"] = []batchTarget{target}
	fixtureGit(t, dir, "switch", "-c", "elsewhere")
	body["preview"] = false
	if w := submitBatch(t, m, body); w.Code != 200 || !strings.Contains(w.Body.String(), errBatchChanged.Error()) || !strings.Contains(w.Body.String(), `"outcome":"skipped"`) || fixtureGit(t, dir, "rev-parse", "HEAD") != target.Head {
		t.Fatal("未拦截实际分支漂移", w.Body.String())
	}
	fixtureGit(t, dir, "switch", "main")
	if w := submitBatch(t, m, body); w.Code != 200 || !strings.Contains(w.Body.String(), `"outcome":"success"`) || !strings.Contains(w.Body.String(), `"pull_proof":"`+target.PullProof+`"`) || fixtureGit(t, dir, "rev-parse", "HEAD") != next {
		t.Fatal("本地快进失败", w.Body.String())
	}
	// 本地分支快进只更新本机缓存，不能因仓库未配置远端而清除项目手工登记的远端。
	saved, err := st.GetProject(p.ID)
	if err != nil || saved.Git == nil || saved.Git.HeadSHA != next || saved.RepoRemote != p.RepoRemote || !saved.UpdatedAt.Equal(p.UpdatedAt) {
		t.Fatal("写后刷新覆盖了项目配置或未保存新提交", err)
	}
	if w := submitBatch(t, m, body); w.Code != http.StatusConflict {
		t.Fatal("未拒绝重复提交", w.Body.String())
	}
}

// TestBatchArchiveReceipt 接收 t（测试上下文），无返回值。范围漂移、待登记误报为未执行或重复补登记均导致失败。
func TestBatchArchiveReceipt(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	p, err := st.CreateProject(Project{Name: "批量归档回执"})
	if err != nil {
		t.Fatal(err)
	}
	// 子项独立写入不要求修改父项目版本。用户确认时，旧的预览数量也必须参与检查。
	target := map[string]any{"id": p.ID, "updated_at": p.UpdatedAt, "expected_tasks": 0, "expected_milestones": 0}
	req := map[string]any{"action": "archive", "targets": []any{target}, "preview": true}
	if w := submitBatch(t, m, req); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if _, err = st.CreateTask(Task{ProjectID: p.ID, Title: "预览后创建"}); err != nil {
		t.Fatal(err)
	}
	req["preview"] = false
	if w := submitBatch(t, m, req); w.Code != 409 {
		t.Fatal("未拒绝旧影响数量", w.Body.String())
	}
	if got, err := st.GetProject(p.ID); err != nil || got.Archived {
		t.Fatal("预览过期仍写入", err)
	}
	target["expected_tasks"] = 1
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	// 临时回调接收模块、类型、标识和墓碑标记，固定返回账本错误。项目写入已经提交，不能只靠客户端重试恢复。
	wb.SetSyncHook(func(string, string, string, bool) error { return errors.New("内部账本故障") })
	w := submitBatch(t, m, req)
	wb.SetSyncHook(nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"outcome":"pending_sync"`) || strings.Contains(w.Body.String(), "内部账本故障") {
		t.Fatal(w.Code, w.Body.String())
	}
	if got, err := st.GetProject(p.ID); err != nil || !got.Archived {
		t.Fatal("本机归档未提交", err)
	}
	if err = st.requireRemovalReceipts(); err == nil {
		t.Fatal("未确认登记时不应导出")
	}
	for range 2 {
		if err = NewStore(wb).recoverRecycles(); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != 1 || rows[0].EntityID != p.ID || rows[0].Deleted {
		t.Fatalf("补登记范围错误 %+v %v", rows, err)
	}
}

// TestBatchPullUpstreamReplacement 接收 t（临时仓库与数据库上下文），无返回值。
// 同一分支上游被替换为另一条同样领先一个提交的历史时，旧预览必须失效，禁止只靠落后数量核对。
func TestBatchPullUpstreamReplacement(t *testing.T) {
	dir := newFixtureRepo(t)
	base := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "switch", "-c", "topic")
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "first")
	fixtureGit(t, dir, "switch", "main")
	fixtureGit(t, dir, "branch", "--set-upstream-to=topic", "main")
	g, err := gitStatus(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "Upstream", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err = st.SetProjectGit(p.ID, &g.GitSnapshot); err != nil {
		t.Fatal(err)
	}
	target := batchTarget{ID: p.ID, UpdatedAt: p.UpdatedAt, Branch: g.Branch, Head: g.HeadSHA, Upstream: g.Upstream, Behind: g.Behind}
	m := NewWithStore(st)
	preview, err := m.inspectPull(t.Context(), p, target)
	if err != nil {
		t.Fatal(err)
	}
	target.PullProof = preview.Proof
	fixtureGit(t, dir, "switch", "topic")
	fixtureGit(t, dir, "commit", "--amend", "--allow-empty", "-m", "second")
	fixtureGit(t, dir, "switch", "main")
	result := m.batchPullOne(t.Context(), target, p.Name)
	if result.Outcome != "skipped" || fixtureGit(t, dir, "rev-parse", "HEAD") != base {
		t.Fatal("合入了未经批准的上游", result)
	}
}
