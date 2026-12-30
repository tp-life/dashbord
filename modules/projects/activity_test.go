// 项目检索使用隔离数据库模拟两个项目，确保同名任务不扩大检索范围，未分组时拒绝扩大查询。
package projects

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestNoteActivityBoundary 接收 t（*testing.T），无返回值。模拟单页共享、同页重绑与切换身份，任何越界结果或导航游标均令测试失败。
func TestNoteActivityBoundary(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	wb.DB().SetMaxOpenConns(1)
	p, err := st.CreateProject(Project{Name: "资料范围"})
	if err != nil {
		t.Fatal(err)
	}
	// 单条写入仅构造本项目两个有序引用，测试库无并发写入，后续在总线回调中推进子项版本。
	if _, err = wb.DB().Exec(`UPDATE projects_items SET knowledge_json='{"a":1,"b":1}' WHERE id=?`, p.ID); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	m.Broker = broker.New(func(string) bool { return true }, func() bool { return false })
	owner, change := "first", ""
	// 身份回调接收请求并返回串行模拟的当前用户，无外部错误。
	m.DraftOwner = func(*http.Request) string { return owner }
	from := p.UpdatedAt.UTC()
	to := from.Add(time.Hour)
	req := activityRequest{Scope: "project", Source: "note", From: &from, To: &to, Merged: true}
	a := activityItem{ID: "a", Title: "已授权", At: &from}
	b := activityItem{ID: "b", Title: "待核对", At: &from}
	items := []activityItem{a, b}
	// query 接收 ctx（上下文）、caller（本机调用者）和 arg（原始协议），返回模拟投影或写入错误。
	// 协议中不能出现项目身份和移除历史。相同页面移除再添加后，活动集合未变但旧读取必须作废。
	query := func(ctx context.Context, caller broker.Caller, arg any) (any, error) {
		raw, ok := arg.(json.RawMessage)
		if !ok || caller.ID != "projects" || strings.Contains(string(raw), p.ID) || !strings.Contains(string(raw), `"pages":["a","b"]`) {
			t.Fatal("非授权范围进入笔记请求")
		}
		if change == "rebind" {
			if _, err := wb.DB().ExecContext(ctx, `UPDATE projects_items SET knowledge_json='{"a":3,"b":1}' WHERE id=?`, p.ID); err != nil {
				return nil, err
			}
		} else if change == "identity" {
			owner = "second"
		}
		return json.Marshal(items)
	}
	if err = m.Broker.ProvideWithLocal("notes", module.CapabilitySpec{ID: capKnowledgeQuery, Visibility: "compiled_only", Effect: "read"}, nil, query); err != nil {
		t.Fatal(err)
	}
	path := p.ID + "/activity/query"
	got := aiPost(t, m, path, req)
	var page activityPage
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &page) != nil || len(page.After) != 2 {
		t.Fatal(got.Body.String())
	}
	// reject 无参数及返回值。拒绝时整页不返回标题、行位置或下一页信息，防止失效响应被拼回时间线。
	reject := func() {
		t.Helper()
		resp := aiPost(t, m, path, req)
		if resp.Code != 409 || strings.Contains(resp.Body.String(), "已授权") || strings.Contains(resp.Body.String(), `"after"`) || strings.Contains(resp.Body.String(), `"next"`) {
			t.Fatal(resp.Code, resp.Body.String())
		}
	}
	req.Cursor = page.After[0]
	// 换身份后即使新用户可见同一页，也必须从头读取。还原身份后可继续读取原锚点以后的内容。
	items = []activityItem{b}
	owner = "second"
	reject()
	owner = "first"
	if response := aiPost(t, m, path, req); response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	items = []activityItem{a, b}
	reject()
	req.Cursor = ""
	for _, bad := range [][]activityItem{{b, a}, {a, a}, {a, {ID: "outside", At: &from}}, {{ID: "a", At: &to}}} {
		items = bad
		reject()
	}
	items = []activityItem{a, b}
	change = "rebind"
	reject()
	change = "identity"
	reject()
}

// TestActivityScope 接收 t（测试上下文），无返回值。未授权跨项目、空范围降级或查询来源错误时立即失败。
func TestActivityScope(t *testing.T) {
	_, st := openTestProjectsStore(t)
	var id string
	for _, name := range []string{"一组", "二组"} {
		p, err := st.CreateProject(Project{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if id == "" {
			id = p.ID
		}
		if _, err = st.CreateTask(Task{ProjectID: p.ID, Title: "验收", Description: "关键_%", Status: "todo"}); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	for _, source := range []string{"task", "requirement", "issue", "review", "development", "commit", "release", "run"} {
		req := activityRequest{Source: source, Scope: "project", Query: "关键_%"}
		items, err := st.localActivity(ctx, id, req)
		if err != nil {
			t.Fatal(source, err)
		}
		if source == "task" && (len(items) != 1 || items[0].Project != id || items[0].Title != "验收") {
			t.Fatal("任务越界或泄露正文", items)
		}
	}
	if items, err := st.localActivity(ctx, id, activityRequest{Source: "task", Scope: "all"}); err != nil || len(items) != 2 {
		t.Fatal(items, err)
	}
	if _, err := st.localActivity(ctx, id, activityRequest{Source: "task", Scope: "group"}); err == nil {
		t.Fatal("未分组时扩大范围")
	}
}

// TestActivityCursor 接收 t（测试上下文），无返回值。相同更新时间、首屏并发插入、旧锚点移动或跨范围误用导致漏项和重复时失败。
func TestActivityCursor(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "同刻翻页"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	ids := map[string]bool{}
	for range activityPageSize + 4 {
		task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "同一时刻"})
		if err != nil {
			t.Fatal(err)
		}
		ids[task.ID] = true
	}
	// 单条更新为隔离测试库构造同刻记录。下一页从新读事务获取，模拟用户翻页间隙发生的独立提交。
	if _, err = st.db.Exec("UPDATE projects_tasks SET updated_at=? WHERE project_id=?", p.UpdatedAt, p.ID); err != nil {
		t.Fatal(err)
	}
	req := activityRequest{Source: "task", Scope: "project"}
	hits, err := st.localActivity(ctx, p.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	page, err := req.page(p.ID, hits)
	if err != nil || len(page.Items) != activityPageSize || page.Next == "" {
		t.Fatal("首屏缺少下页", err)
	}
	for _, hit := range page.Items {
		delete(ids, hit.ID)
	}
	if _, err = st.CreateTask(Task{ProjectID: p.ID, Title: "较新事件"}); err != nil {
		t.Fatal(err)
	}
	// 已展示锚点移动到更新的位置。游标仍以原时间和标识比较，不能依赖重新读取该行的最新时间。
	if _, err = st.db.Exec("UPDATE projects_tasks SET updated_at=? WHERE id=?", p.UpdatedAt.Add(1), page.Items[activityPageSize-1].ID); err != nil {
		t.Fatal(err)
	}
	req.Cursor = page.Next
	second, err := st.localActivity(ctx, p.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, hit := range second {
		if !ids[hit.ID] {
			t.Fatal("重复或越界条目", hit.ID)
		}
		delete(ids, hit.ID)
	}
	if len(ids) != 0 {
		t.Fatal("同一时间的条目丢失")
	}
	// 游标不能替代查询条件，更不能把错误位置当作第一页，导致浏览器反复读取同一批记录。
	for _, bad := range []activityRequest{
		{Source: "task", Scope: "all", Cursor: req.Cursor},
		{Source: "task", Scope: "project", Query: "其他词", Cursor: req.Cursor},
		{Source: "requirement", Scope: "project", Cursor: req.Cursor},
		{Source: "task", Scope: "project", From: &p.UpdatedAt, Cursor: req.Cursor},
		{Source: "task", Scope: "project", Cursor: "%%%"},
	} {
		if _, err = st.localActivity(ctx, p.ID, bad); err == nil {
			t.Fatal("复用了无效的检索位置")
		}
	}
}

// TestActivitySharedRoot 接收 t（*testing.T），无返回值。主树和共享引用只在当前检索范围内去重，解绑不得删除他项的单页授权。
func TestActivitySharedRoot(t *testing.T) {
	_, st := openTestProjectsStore(t)
	a, err := st.CreateProject(Project{Name: "主树所属"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateProject(Project{Name: "共享引用"})
	if err != nil {
		t.Fatal(err)
	}
	root := "shared"
	if _, err = st.UpdateProjectMeta(a.ID, ProjectMeta{NoteID: &root}); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.changeKnowledge(t.Context(), b.ID, knowledgeCommand{Expected: b.UpdatedAt, Add: root}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	// check 接收范围和预期的主树、单页标识（string），没有返回值。每轮独立读取，避免复用上一轮合并结果。
	check := func(scope, tree, page string) {
		t.Helper()
		got, err := st.noteScope(t.Context(), b.ID, activityRequest{Scope: scope, Source: "note"})
		if err != nil || strings.Join(got.Roots, ",") != tree || strings.Join(got.Pages, ",") != page {
			t.Fatal(scope, got, err)
		}
	}
	check("all", root, "")
	check("project", "", root)
	empty := ""
	if _, err = st.UpdateProjectMeta(a.ID, ProjectMeta{NoteID: &empty}); err != nil {
		t.Fatal(err)
	}
	check("all", "", root)
}
