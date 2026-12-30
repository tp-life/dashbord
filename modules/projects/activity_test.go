// 项目检索使用隔离数据库模拟两个项目，确保同名任务不扩大检索范围，未分组时拒绝扩大查询。
package projects

import "testing"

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
