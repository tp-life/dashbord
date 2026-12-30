// 父子任务读取通过项目模块的公开路由验证，所有任务都在隔离迁移库内创建。
package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/board"
)

// readFamilyResult 接收 t（测试上下文）、st（测试仓储）、path（项目内路径）、query（可空检索条件）和 out（响应目标指针）。
// 无返回值。拒绝缓存、正文、无关明细和意外响应字段，避免轻量查询悄悄退化为全任务读取。
func readFamilyResult(t *testing.T, st *Store, path string, query, out any) {
	t.Helper()
	method := http.MethodGet
	if query != nil {
		method = http.MethodPost
	}
	w := taskRequest(t, st, method, path, query)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("任务关系读取或缓存策略错误", w.Code)
	}
	dec := json.NewDecoder(w.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		t.Fatal(err)
	}
}

// TestParentSearchScope 接收 t（*testing.T），无返回值。候选页要排除自身、已有父级的任务以及其他项目。
// 跨页选择可以单独解析，非法来源不能通过篡改检索条件读取标题。
func TestParentSearchScope(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "验收"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateProject(Project{Name: "其他范围"})
	if err != nil {
		t.Fatal(err)
	}
	// 接收 project、title、parent（项目、标题、可选父级字符串），返回已落库的任务，创建失败中止。
	create := func(project, title, parent string) *Task {
		t.Helper()
		row, err := st.CreateTask(Task{ProjectID: project, Title: title, Description: "不得按正文查找", Work: &board.Work{ParentID: parent}})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	self := create(p.ID, "编辑目标", "")
	foreign := create(other.ID, "外部", "")
	var expected []*Task
	for i := 1; i <= 51; i++ {
		expected = append(expected, create(p.ID, fmt.Sprintf("交付_%d%%", i), ""))
	}
	last := expected[50]
	nested := create(p.ID, "已挂靠", last.ID)
	path := p.ID + "/plan/parents"
	// 接收 term（字面检索词）和 after（上页末号），返回当前页，读取异常终止本用例。
	page := func(term string, after int) parentPage {
		t.Helper()
		var result parentPage
		readFamilyResult(t, st, path, parentSearch{Self: self.ID, Query: term, After: after}, &result)
		return result
	}
	first := page("", 0)
	second := page("", first.Next)
	if len(first.Items) != 50 || first.Next != expected[49].Number || len(second.Items) != 1 || second.Next != 0 {
		t.Fatal("父级分页边界错误")
	}
	for i, item := range append(first.Items, second.Items...) {
		if item.ID != expected[i].ID {
			t.Fatal("候选范围或顺序错误", i)
		}
	}
	for _, term := range []string{"_51%", fmt.Sprintf("#%d", last.Number)} {
		if got := page(term, 0); len(got.Items) != 1 || got.Items[0].ID != last.ID {
			t.Fatal("字面检索或编号定位失败", term)
		}
	}
	if got := page("不得按正文", 0); len(got.Items) != 0 {
		t.Fatal("不应搜索任务正文")
	}
	for _, parent := range []*Task{last, self, nested, foreign} {
		var result taskFamily
		readFamilyResult(t, st, p.ID+"/plan/family?task="+self.ID+"&parent="+parent.ID, nil, &result)
		if !result.CanAttach || (parent == last && (result.Parent == nil || result.Parent.ID != last.ID)) ||
			(parent != last && result.Parent != nil) {
			t.Fatal("跨页父级丢失或返回越界目标")
		}
	}
	for _, req := range []parentSearch{{After: -1}, {Query: strings.Repeat("字", 201)}} {
		if w := taskRequest(t, st, http.MethodPost, path, req); w.Code != http.StatusBadRequest {
			t.Fatal("非法查询未拒绝", w.Code)
		}
	}
	if w := taskRequest(t, st, http.MethodPost, path, parentSearch{Self: foreign.ID}); w.Code != http.StatusNotFound {
		t.Fatal("跨项目任务可读取候选", w.Code)
	}
}

// TestTaskFamilyRecycle 接收 t（*testing.T），无返回值。最后一个未完子项回收时仍占用层级，
// 原清单不能授权提交。恢复后使用与界面一致的新版本确认，子任务仍保持未完成。
func TestTaskFamilyRecycle(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "回收复核"})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := st.CreateTask(Task{ProjectID: p.ID, Title: "交付"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateTask(Task{ProjectID: p.ID, Title: "复核", Work: &board.Work{ParentID: parent.ID}})
	if err != nil {
		t.Fatal(err)
	}
	// 留一个正常一级候选。否则候选页为空也可能只是因为项目内没有其他任务。
	if _, err = st.CreateTask(Task{ProjectID: p.ID, Title: "另一个可挂接任务"}); err != nil {
		t.Fatal(err)
	}
	// 无参数，返回当前父级关系。含回收子项时不能再指定上级，错误时终止用例。
	read := func() taskFamily {
		t.Helper()
		var family taskFamily
		readFamilyResult(t, st, p.ID+"/plan/family?task="+parent.ID, nil, &family)
		if family.CanAttach || family.Children == nil {
			t.Fatal("已有直接子项仍允许挂接或返回空值")
		}
		return family
	}
	// 无参数，返回从页面摘要构造的例外清单。不能用仓储内部时间替代客户端可见的版本。
	confirmation := func() []board.Pending {
		t.Helper()
		rows := read().Children
		if len(rows) != 1 || rows[0].ID != child.ID || rows[0].Title != child.Title || rows[0].Status == TaskDone {
			t.Fatal("直接子项摘要不完整")
		}
		return []board.Pending{{Kind: "task", ID: rows[0].ID, Text: rows[0].Title, Version: rows[0].UpdatedAt.Format(time.RFC3339Nano)}}
	}
	parent.Status = TaskDone
	parent.ConfirmUnfinished = confirmation()
	if err = st.changeRecycle(t.Context(), "task", child.ID, removalVersion{p.ID, child.UpdatedAt}, ""); err != nil {
		t.Fatal(err)
	}
	if len(read().Children) != 0 {
		t.Fatal("泄露回收中的子任务")
	}
	if w := taskRequest(t, st, http.MethodGet, p.ID+"/plan/family?task="+child.ID, nil); w.Code != http.StatusNotFound {
		t.Fatal("回收任务仍可读取关系", w.Code)
	}
	var page parentPage
	readFamilyResult(t, st, p.ID+"/plan/parents", parentSearch{Self: parent.ID}, &page)
	if len(page.Items) != 0 {
		t.Fatal("回收子项仍允许父任务选择上级")
	}
	if _, err = st.UpdateTask(parent.ID, *parent); !errors.Is(err, board.ErrUnfinished) {
		t.Fatal("清单已清空仍接受旧确认", err)
	}
	bin, err := st.recycledPlan(t.Context(), p.ID, recycleCursor{})
	if err != nil || len(bin) != 1 {
		t.Fatal("回收记录不完整", err)
	}
	if err = st.changeRecycle(t.Context(), "task", child.ID, removalVersion{p.ID, bin[0].UpdatedAt}, bin[0].State.Batch); err != nil {
		t.Fatal(err)
	}
	parent.ConfirmUnfinished = confirmation()
	if _, err = st.UpdateTask(parent.ID, *parent); err != nil {
		t.Fatal("无法凭最新摘要确认", err)
	}
	if row, err := st.GetTask(child.ID); err != nil || row.Status == TaskDone || row.details().ParentID != parent.ID {
		t.Fatal("确认父任务改变了子项", err)
	}
}
