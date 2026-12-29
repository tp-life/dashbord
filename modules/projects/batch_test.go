// 本文件验证列表多选与批量归档的服务端边界，防止空集合扩大为全库。
package projects

import (
	"encoding/json"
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
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/batch/v2", strings.NewReader(string(b))))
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
// 预览提前执行、切换分支后继续执行、或回到已确认分支无法快进时失败。全程不访问网络。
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
	p, err := st.CreateProject(Project{Name: "Local", Slug: "local", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetProjectGit(p.ID, &g.GitSnapshot); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	target := batchTarget{ID: p.ID, UpdatedAt: p.UpdatedAt, Branch: g.Branch, Head: g.HeadSHA, Upstream: g.Upstream, Behind: g.Behind}
	body := map[string]any{"action": "pull_behind", "targets": []batchTarget{target}, "preview": true}
	if w := submitBatch(t, m, body); w.Code != 200 || fixtureGit(t, dir, "rev-parse", "HEAD") != target.Head {
		t.Fatal("预览失败或执行了拉取", w.Body.String())
	}
	fixtureGit(t, dir, "switch", "-c", "elsewhere")
	body["preview"] = false
	if w := submitBatch(t, m, body); w.Code != 200 || !strings.Contains(w.Body.String(), errBatchChanged.Error()) || fixtureGit(t, dir, "rev-parse", "HEAD") != target.Head {
		t.Fatal("未拦截实际分支漂移", w.Body.String())
	}
	fixtureGit(t, dir, "switch", "main")
	if w := submitBatch(t, m, body); w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) || fixtureGit(t, dir, "rev-parse", "HEAD") != next {
		t.Fatal("本地快进失败", w.Body.String())
	}
	if w := submitBatch(t, m, body); w.Code != http.StatusConflict {
		t.Fatal("未拒绝重复提交", w.Body.String())
	}
}
