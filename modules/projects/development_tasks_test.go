// 评审与运行反查夹具只使用项目模块自己的临时数据库和虚构的对象，不向真实平台发起请求。
package projects

import (
	"errors"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/board"
)

// TestTaskCandidateAmbiguity 接收 t（测试上下文），无返回值。仓库首页、跨仓库页面或冲突编号混入候选时失败。
func TestTaskCandidateAmbiguity(t *testing.T) {
	const base = "https://git.example/o/r"
	runs := []WorkflowRun{
		{ID: 1, HTMLURL: base},
		{ID: 2, HTMLURL: base + "/"},
		{ID: 3, HTMLURL: base + "/runs/duplicate"},
		{ID: 4, HTMLURL: base + "/runs/duplicate"},
		{ID: 3, HTMLURL: base + "/runs/duplicate"},
		{ID: 5, HTMLURL: base + "2/runs/5"},
		{ID: 9007199254740993, HTMLURL: base + "/runs/6"},
		{ID: 7, HTMLURL: base + "/%2e%2e/other/runs/7"},
		{ID: 8, HTMLURL: base + "/runs/8?token=temporary"},
	}
	// 提取 run（模拟运行）的完整页面与原始整数，无错误，不经过浏览器数字转换。
	got, objects := taskCandidates(ResolvedRemote{WebURL: base}, runs, func(run WorkflowRun) (string, int64) {
		return run.HTMLURL, run.ID
	})
	if len(got) != 1 || got[0].ID != runs[6].ID || objects[got[0].HTMLURL] != runs[6].ID || objects[base+"/runs/duplicate"] > 0 {
		t.Fatal("候选身份不唯一或编号被舍入", got, objects)
	}
}

// TestLinkedDevelopmentTasks 接收 t（独立临时库），无返回值。跨项目泄漏、已解除引用重新出现或翻页丢项均失败。
// 任务变更通过正式写入事务提交。最后用单条原子更新模拟读取平台身份期间另一个设备改变绑定，不依赖调度时序。
func TestLinkedDevelopmentTasks(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "反查任务"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateProject(Project{Name: "另一项目"})
	if err != nil {
		t.Fatal(err)
	}
	const page = "https://git.example/o/r/runs/6"
	const platform = "ci:12490012-4500-8123-8011-0123456789ab"
	const old = platform + ":https://git.example/o/old/runs/6"
	manual := board.ManualDevelopmentID("ci", page)
	if manual == "" || board.ManualDevelopmentID("review", page) == manual || board.ManualDevelopmentID("ci", page+"?key=secret") != "" {
		t.Fatal("手工页面没有按类别和完整地址区分")
	}
	q := developmentQuery{Kind: "ci", Source: strings.Repeat("a", 64), Page: page, Object: "9007199254740993"}
	// add 接收项目标识 project 和选中的字符串列表 refs，返回已保存的同名任务。写入出错立即停止。
	add := func(project string, refs ...string) *Task {
		t.Helper()
		row, err := st.CreateTask(Task{ProjectID: project, Title: "同名任务", DevelopmentEdit: refs})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	add(other.ID, old, "ci:"+page)
	add(p.ID, "review:"+page, "ci:"+page+"0", "ci:12490012-4500-8123-8011-0123456789ac:"+page)
	removed := add(p.ID, old, "ci:"+page)
	removed.DevelopmentEdit = []string{}
	if _, err = st.UpdateTask(removed.ID, *removed); err != nil {
		t.Fatal(err)
	}
	both := add(p.ID, old, "ci:"+page)
	plain := add(p.ID, "ci:"+page)
	want := map[string]string{both.ID: platform, plain.ID: manual}
	for range activityPageSize - 1 {
		want[add(p.ID, old).ID] = platform
	}
	first, err := st.linkedDevelopmentTasks(t.Context(), p, q, platform, manual)
	if err != nil || len(first.Tasks) != activityPageSize || first.Next != first.Tasks[len(first.Tasks)-1].ID || first.Scope == "" {
		t.Fatal("首页范围异常", first, err)
	}
	q.After, q.Scope = first.Next, first.Scope
	last, err := st.linkedDevelopmentTasks(t.Context(), p, q, platform, manual)
	if err != nil || len(last.Tasks) != 1 || last.Next != "" || last.Tasks[0].ID <= first.Next {
		t.Fatal("末页边界异常", last, err)
	}
	for _, row := range append(first.Tasks, last.Tasks...) {
		if want[row.ID] != row.Key || row.Manual != (row.Key == manual) {
			t.Fatal("任务重复、定位错误或标记错误", row)
		}
		delete(want, row.ID)
	}
	if len(want) != 0 {
		t.Fatal("翻页遗漏", want)
	}
	if _, err = st.linkedDevelopmentTasks(t.Context(), p, q, "", manual); !errors.Is(err, errDevelopmentSource) {
		t.Fatal("平台失联仍然沿用旧页", err)
	}
	q.Scope, q.After = "", ""
	fallback, err := st.linkedDevelopmentTasks(t.Context(), p, q, "", manual)
	if err != nil || fallback.Platform || !fallback.Manual || len(fallback.Tasks) != 2 {
		t.Fatal("手工匹配混入平台身份", fallback, err)
	}
	if _, err = st.db.Exec("UPDATE projects_items SET repo_remote=? WHERE id=?", "https://git.example/o/new.git", p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = st.linkedDevelopmentTasks(t.Context(), p, q, platform, manual); !errors.Is(err, errDevelopmentSource) {
		t.Fatal("项目改绑后仍能读取旧结果", err)
	}
}
