// 手工交接测试只使用临时 Git 工作树和项目自己的任务数据，不启动代理、模型或回报中的命令。
package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/disclosure"
)

// TestManualHandoff 接收 t（*testing.T），无返回值。错误接收其他任务、未授权规则、陈旧工作树或自动写入任务时失败。
func TestManualHandoff(t *testing.T) {
	dir := newFixtureRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("遵循项目约定\nTOKEN=fixture-private\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "add", "AGENTS.md")
	fixtureGit(t, dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "rules")
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "交接", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "调整文案", Description: "核对状态\n/Users/private/work", Status: TaskTodo})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	ws, err := readTaskWorkspace(t.Context(), p, task)
	if err != nil || len(ws.Trees) != 1 {
		t.Fatal("缺少临时工作树", err)
	}
	route := p.ID + "/tasks/" + task.ID + "/handoff/"
	in := handoffInput{Tree: ws.Trees[0], Template: "fix", Version: task.UpdatedAt, ProjectVersion: p.UpdatedAt}
	got := aiPost(t, m, route+"draft", in)
	if got.Code != 200 || strings.Contains(got.Body.String(), "遵循项目约定") || strings.Contains(got.Body.String(), "/Users/private") {
		t.Fatal("默认资料越界", got.Body)
	}
	in.Instructions = true
	got = aiPost(t, m, route+"draft", in)
	if got.Code != 200 || !strings.Contains(got.Body.String(), "遵循项目约定") || strings.Contains(got.Body.String(), "fixture-private") {
		t.Fatal("规则未脱敏", got.Body)
	}
	in.Body = "目标为人工复核\nPASSWORD=not-visible"
	got = aiPost(t, m, route+"preview", in)
	if got.Code != 200 || !strings.Contains(got.Body.String(), task.ID) || !strings.Contains(got.Body.String(), in.Tree.Head) || strings.Contains(got.Body.String(), "not-visible") {
		t.Fatal("导出缺少固定基线或脱敏失效", got.Body)
	}
	fixtureGit(t, dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-m", "new")
	if got = aiPost(t, m, route+"preview", in); got.Code != 409 {
		t.Fatal("旧起点仍可导出")
	}
	head := fixtureGit(t, dir, "rev-parse", "HEAD")
	report := disclosure.HandoffResult{Version: 1, Task: task.ID, Base: in.Tree.Head, Summary: "已处理", Tests: []string{"人工检查通过"}, Commits: []string{head}}
	in.Result, _ = json.Marshal(report)
	if got = aiPost(t, m, route+"report", in); got.Code != 200 || !strings.Contains(got.Body.String(), head) {
		t.Fatal("本机提交未核对", got.Body)
	}
	report.Task = "foreign"
	in.Result, _ = json.Marshal(report)
	if got = aiPost(t, m, route+"report", in); got.Code != 400 {
		t.Fatal("接收了其他任务回报")
	}
	report.Task = task.ID
	report.Commits = []string{strings.Repeat("a", len(head))}
	in.Result, _ = json.Marshal(report)
	if got = aiPost(t, m, route+"report", in); got.Code != 400 {
		t.Fatal("接收了无法验证的提交")
	}
	if current, err := st.GetTask(task.ID); err != nil || !current.UpdatedAt.Equal(task.UpdatedAt) || current.Status != TaskTodo {
		t.Fatal("核对回报修改了任务", err)
	}
}
