// 手工交接测试只使用临时 Git 工作树和项目自己的任务数据，不启动代理、模型或回报中的命令。
package projects

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/disclosure"
	"github.com/go-chi/chi/v5"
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
	// 从真实工作区路由取得当前窗口版本，避免用实现自身计算的版本替代协议。
	router := chi.NewRouter()
	m.Mount(router)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, httptest.NewRequest("GET", "/projects-hub/"+p.ID+"/tasks/"+task.ID+"/workspace?handoff=1", nil))
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &ws) != nil || ws.HandoffSession == nil {
		t.Fatal("未取得有效的交接窗口", res.Code)
	}
	in.Session = ws.HandoffSession
	in.TreeVersion = ws.TreeVersions[in.Tree.Path]
	if in.TreeVersion == "" {
		t.Fatal("任务清单没有提供目录版本")
	}
	stale := in
	stale.TreeVersion = "old"
	if got := aiPost(t, m, route+"draft", stale); got.Code != 409 {
		t.Fatal("目录版本变化后仍能取材", got.Code)
	}
	// 原样构造请求，避免测试辅助函数编码时合并重复键或拒绝尾随对象。
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		string(body[:len(body)-1]) + `,"Template":"review"}`,
		string(body[:len(body)-1]) + `,"result":"private-value"}`,
		string(body) + `{"body":"private-value"}`,
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/projects-hub/"+route+"draft", strings.NewReader(raw)))
		if w.Code != 400 || strings.Contains(w.Body.String(), "private-value") {
			t.Fatal("接受或回显了有歧义的请求", w.Code)
		}
	}
	got := aiPost(t, m, route+"draft", in)
	if got.Code != 200 || strings.Contains(got.Body.String(), "遵循项目约定") || strings.Contains(got.Body.String(), "/Users/private") {
		t.Fatal("默认资料越界", got.Body)
	}
	var doc struct {
		Session     assistantSession `json:"session"`
		Template    string           `json:"template"`
		TreeVersion string           `json:"tree_version"`
	}
	if json.Unmarshal(got.Body.Bytes(), &doc) != nil || doc.Session != *in.Session || doc.TreeVersion != in.TreeVersion || doc.Template != in.Template {
		t.Fatal("草稿回执没有绑定任务、工作树与模板")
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
	// 即使窗口未收到停止通知，也不能借同一任务的新请求复用旧会话。
	st.aiRuns.cancel(p.ID)
	in.Tree.Head = head
	if got := aiPost(t, m, route+"draft", in); got.Code != 409 {
		t.Fatal("停止后旧窗口仍可取材", got.Code)
	}
	if current, err := st.GetTask(task.ID); err != nil || !current.UpdatedAt.Equal(task.UpdatedAt) || current.Status != TaskTodo {
		t.Fatal("核对回报修改了任务", err)
	}
}

// TestHandoffTreeIdentity 接收 t（*testing.T），无返回值。清单过期仍能交接或同路径新克隆沿用旧目录版本时失败。
func TestHandoffTreeIdentity(t *testing.T) {
	dir := newFixtureRepo(t)
	p := &Project{LocalDir: dir}
	// 无参数，返回当前临时仓库清单。每次读取后先验证正常分支或游离提交，防止全部拒绝造成假阳性。
	load := func() taskWorkspace {
		t.Helper()
		ws, err := readProjectTrees(t.Context(), p)
		if err != nil || len(ws.Trees) != 1 {
			t.Fatal("读取临时工作树失败", err)
		}
		if _, err = handoffTree(t.Context(), ws, ws.Trees[0], false); err != nil {
			t.Fatal(err)
		}
		return ws
	}
	initial := load()
	old := initial.treeVersion(initial.Trees[0])
	fixtureGit(t, dir, "checkout", "-b", "another")
	if _, err := handoffTree(t.Context(), initial, initial.Trees[0], true); err == nil {
		t.Fatal("切换到同一提交的另一分支后仍可沿用旧清单")
	}
	branch := load()
	fixtureGit(t, dir, "checkout", "--detach", "HEAD")
	if _, err := handoffTree(t.Context(), branch, branch.Trees[0], false); err == nil {
		t.Fatal("游离后仍可使用原分支")
	}
	load()
	// 原目录保留在测试隔离区，避免文件系统重用目录编号。新克隆的路径、分支、提交都与初始清单相同。
	fixtureGit(t, dir, "checkout", "main")
	moved := filepath.Join(t.TempDir(), "origin")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, moved, "clone", "--local", "--branch", "main", moved, dir)
	next := load()
	if next.Trees[0] != initial.Trees[0] || old == "" || next.treeVersion(next.Trees[0]) == old {
		t.Fatal("无法区分原地替换的同提交克隆")
	}
}

// TestHandoffAuditRevocation 接收 t（*testing.T），无返回值。模拟交付前已停止但回执还在队列中的场景，旧代次登记成功时失败。
func TestHandoffAuditRevocation(t *testing.T) {
	var runs aiRunBook
	entry := aiDispatch{Project: "project", Task: "task", Owner: "local", Action: "handoff-report", Level: "L2"}
	old := runs.generation(entry.Project)
	runs.cancel(entry.Project)
	if runs.recordCurrent(t.Context(), entry, true, &old) || len(runs.history(entry.Project, entry.Owner, entry.Task)) != 0 {
		t.Fatal("停止后仍登记成功回执")
	}
	current := runs.generation(entry.Project)
	if !runs.recordCurrent(t.Context(), entry, true, &current) {
		t.Fatal("重新打开的交接无法登记")
	}
	history := runs.history(entry.Project, entry.Owner, entry.Task)
	if len(history) != 1 || history[0].Level != entry.Level || !history[0].Success || len(runs.history(entry.Project, "another", entry.Task)) != 0 {
		t.Fatal("交接回执等级或身份不符")
	}
}
