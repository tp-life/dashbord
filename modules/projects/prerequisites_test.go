// 任务前置查询通过项目模块公开路由和独立迁移库验证。只使用合成任务，不读取宿主或其他模块的存储。
package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/board"
)

// readPrerequisitePage 接收 t（测试上下文）、st（隔离仓储）、project（编辑所属项目）与 req（查询体）。
// 返回不含任务正文的摘要页。读取失败、缓存策略错误或泄露编辑字段时立即终止。
func readPrerequisitePage(t *testing.T, st *Store, project string, req prerequisiteRequest) prerequisitePage {
	t.Helper()
	w := taskRequest(t, st, http.MethodPost, project+"/plan/prerequisites", req)
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("前置任务查询失败或允许缓存", w.Code)
	}
	var page prerequisitePage
	decoder := json.NewDecoder(w.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&page); err != nil || page.Items == nil {
		t.Fatal("响应包含未声明字段或未返回候选列表", err)
	}
	return page
}

// TestPrerequisitePages 接收 t（测试上下文），无返回值。验证稳定翻页、精确编号、字面检索和跨页复核，任一重复或越界均失败。
func TestPrerequisitePages(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "交付"})
	if err != nil {
		t.Fatal(err)
	}
	q, err := st.CreateProject(Project{Name: "外部审批"})
	if err != nil {
		t.Fatal(err)
	}
	self, err := st.CreateTask(Task{ProjectID: p.ID, Title: "本次编辑"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{}
	for i := 1; i <= prerequisitePageSize+2; i++ {
		row, err := st.CreateTask(Task{ProjectID: q.ID, Title: fmt.Sprintf("文档_%d%%", i), Description: "不得返回或参与搜索"})
		if err != nil {
			t.Fatal(err)
		}
		want[row.ID] = row.Number
	}
	req := prerequisiteRequest{Mode: "search", Self: self.ID}
	first := readPrerequisitePage(t, st, p.ID, req)
	if len(first.Items) != prerequisitePageSize || first.Next != first.Items[len(first.Items)-1].ID {
		t.Fatal("首页或下一页位置错误")
	}
	req.After = first.Next
	last := readPrerequisitePage(t, st, p.ID, req)
	if len(last.Items) != 2 || last.Next != "" {
		t.Fatal("末页边界错误")
	}
	for _, item := range append(first.Items, last.Items...) {
		if number, ok := want[item.ID]; !ok || number != item.Number || item.ProjectName != q.Name || item.Unavailable {
			t.Fatal("分页出现重复、自身或其他范围的任务", item)
		}
		delete(want, item.ID)
	}
	if len(want) != 0 {
		t.Fatal("翻页遗漏任务")
	}
	for term, count := range map[string]int{"#1": 1, "#01": 0, "#+1": 0, "外部审批": prerequisitePageSize, "_1%": 1, "不得返回": 0} {
		page := readPrerequisitePage(t, st, p.ID, prerequisiteRequest{Mode: "search", Self: self.ID, Query: term})
		if len(page.Items) != count {
			t.Fatalf("检索 %q 返回 %d 项", term, len(page.Items))
		}
	}
	ids := []string{last.Items[0].ID, "不可见", first.Items[0].ID}
	selected := readPrerequisitePage(t, st, p.ID, prerequisiteRequest{Mode: "selected", Self: self.ID, IDs: ids})
	if len(selected.Items) != 2 || selected.Items[0].ID != ids[2] || selected.Items[1].ID != ids[0] || selected.Next != "" {
		t.Fatal("按标识复核混入候选或泄露隐藏目标")
	}
	for _, bad := range []prerequisiteRequest{
		{}, {Mode: "selected"}, {Mode: "selected", IDs: ids, Query: "审批"},
		{Mode: "selected", IDs: []string{"a", "a"}}, {Mode: "selected", IDs: make([]string, prerequisitePageSize+1)},
		{Mode: "search", IDs: ids}, {Mode: "search", Query: strings.Repeat("字", 201)},
	} {
		if w := taskRequest(t, st, http.MethodPost, p.ID+"/plan/prerequisites", bad); w.Code != http.StatusBadRequest {
			t.Fatal("无效请求扩大了读取范围", w.Code)
		}
	}
	if w := taskRequest(t, st, http.MethodPost, q.ID+"/plan/prerequisites", req); w.Code != http.StatusNotFound {
		t.Fatal("编辑来源与项目不匹配仍可读取", w.Code)
	}
}

// TestPrerequisiteSearchUpgrade 接收 t（*testing.T），无返回值。验证旧库升级后的同号检索、
// 字面标题、重命名和回收可见性。升级失败、遗漏有效任务或旧词仍能查到时终止。
func TestPrerequisiteSearchUpgrade(t *testing.T) {
	migrations := (&Module{}).Migrations()
	wb, st := openProjectsAt(t, migrations[:39])
	// 只使用独占的临时旧库。先提交两个项目各自的一号任务，验证迁移也为存量记录建立索引。
	first, err := st.CreateProject(Project{Name: "发布"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.CreateProject(Project{Name: "确认"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := st.CreateTask(Task{ProjectID: first.ID, Title: "Release #01"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateTask(Task{ProjectID: second.ID, Title: "核对"})
	if err != nil {
		t.Fatal(err)
	}
	if err = wb.MigrateModule(SyncModProjects, migrations); err != nil {
		t.Fatal(err)
	}
	// 接收 term（string，查询词）和 ids（...string，期望任务标识），无返回值。顺序取决于随机标识，只核对成员。
	check := func(term string, ids ...string) {
		t.Helper()
		page := readPrerequisitePage(t, st, first.ID, prerequisiteRequest{Mode: "search", Query: term})
		if len(page.Items) != len(ids) {
			t.Fatalf("检索 %q 返回 %d 项，期望 %d 项", term, len(page.Items), len(ids))
		}
		found := make(map[string]bool, len(page.Items))
		for _, item := range page.Items {
			found[item.ID] = true
		}
		for _, id := range ids {
			if !found[id] {
				t.Fatalf("检索 %q 遗漏预期候选", term)
			}
		}
	}
	check("#1", a.ID, b.ID)
	check("#01", a.ID)
	check("reLEASE", a.ID)
	check("1", a.ID, b.ID)
	// 使用同步入口改名，确认原事务维护索引，不依赖页面收到刷新事件或额外的本地写入。
	b.Title = "验收"
	if _, err = st.SyncUpsertTask(*b); err != nil {
		t.Fatal(err)
	}
	check("核对")
	check("验收", b.ID)
	// 合入会推进本机版本，回收确认必须取自改名后的同一条记录，不能复用创建时的时间戳。
	b, err = st.GetTask(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.changeRecycle(t.Context(), "task", b.ID, removalVersion{second.ID, b.UpdatedAt}, ""); err != nil {
		t.Fatal(err)
	}
	check("确认")
	check("#1", a.ID)
}

// TestPrerequisiteRecheck 接收 t（测试上下文），无返回值。回收、恢复、离线合环与解除后都要重算，不能沿用旧页授权。
func TestPrerequisiteRecheck(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "研发"})
	if err != nil {
		t.Fatal(err)
	}
	q, err := st.CreateProject(Project{Name: "验证"})
	if err != nil {
		t.Fatal(err)
	}
	// 接收 project、title（项目标识、任务标题）和 ids（可选前置标识），返回已提交任务或中止测试。
	create := func(project, title string, ids ...string) *Task {
		t.Helper()
		task := Task{ProjectID: project, Title: title}
		if len(ids) > 0 {
			task.DependencyEdit = &board.DependencyEdit{IDs: ids}
		}
		row, err := st.CreateTask(task)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	root := create(p.ID, "审批")
	middle := create(q.ID, "核对", root.ID)
	leaf := create(p.ID, "交付", middle.ID)
	free := create(q.ID, "独立事项")
	// 接收 self（编辑目标标识，可空），返回按标识索引的候选可用性。缺失节点不能等同于正常候选。
	lookup := func(self string) map[string]bool {
		page := readPrerequisitePage(t, st, p.ID, prerequisiteRequest{Mode: "search", Self: self})
		rows := map[string]bool{}
		for _, row := range page.Items {
			rows[row.ID] = row.Unavailable
		}
		return rows
	}
	if rows := lookup(root.ID); len(rows) != 3 || !rows[middle.ID] || !rows[leaf.ID] || rows[free.ID] {
		t.Fatal("没有预判跨项目直接或间接闭环", rows)
	}
	req := prerequisiteRequest{Mode: "selected", Self: leaf.ID, IDs: []string{middle.ID, root.ID}}
	if err := st.changeRecycle(t.Context(), "task", root.ID, removalVersion{p.ID, root.UpdatedAt}, ""); err != nil {
		t.Fatal(err)
	}
	page := readPrerequisitePage(t, st, p.ID, req)
	if len(page.Items) != 1 || page.Items[0].ID != middle.ID || !page.Items[0].Unavailable {
		t.Fatal("回收后泄露原目标或仍允许经失效祖先推进", page)
	}
	bin, err := st.recycledPlan(t.Context(), p.ID, recycleCursor{})
	if err != nil || len(bin) != 1 {
		t.Fatal("回收记录不完整", err)
	}
	if err = st.changeRecycle(t.Context(), "task", root.ID, removalVersion{p.ID, bin[0].UpdatedAt}, bin[0].State.Batch); err != nil {
		t.Fatal(err)
	}
	page = readPrerequisitePage(t, st, p.ID, req)
	if len(page.Items) != 2 || page.Items[0].Unavailable || page.Items[1].Unavailable {
		t.Fatal("恢复后仍沿用失效投影", page)
	}
	// 模拟另一端不知晓后继，离线增加反向边。合入不丢用户选择，旧页显示可用也不能授权新一次推进。
	root, err = st.GetTask(root.ID)
	if err != nil {
		t.Fatal(err)
	}
	work := root.details()
	work.Requires = map[string]uint32{leaf.ID: 1}
	root.Work = &work
	if _, err = st.SyncUpsertTask(*root); err != nil {
		t.Fatal(err)
	}
	if rows := lookup(""); len(rows) != 4 || !rows[root.ID] || !rows[middle.ID] || !rows[leaf.ID] || rows[free.ID] {
		t.Fatal("离线成环后错误扩大或缩小未决范围", rows)
	}
	if err = st.MoveTasks(p.ID, TaskDoing, []string{leaf.ID}); !errors.Is(err, board.ErrUnresolved) {
		t.Fatal("旧页结果绕过了保存时复核", err)
	}
	root.DependencyEdit = &board.DependencyEdit{IDs: []string{}}
	if _, err = st.UpdateTask(root.ID, *root); err != nil {
		t.Fatal(err)
	}
	if rows := lookup(""); len(rows) != 4 || rows[root.ID] || rows[middle.ID] || rows[leaf.ID] {
		t.Fatal("解除离线环后没有恢复可选性", rows)
	}
}
