// 手工交接回报使用临时仓库核对。所有变更由用例创建，交接接口只读取本机历史，不运行回报中的命令。
package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/disclosure"
)

// TestHandoffReportInput 接收 t（*testing.T），无返回值。旧端对象与新端粘贴原文须一致拒绝歧义字段、额外对象和伪造结构。
func TestHandoffReportInput(t *testing.T) {
	for _, raw := range []string{
		`{"task_id":"other","task_id":"task"}`,
		`{"summary":"first","su\u006dmary":"second"}`,
		`{"base_sha":"first","BASE_SHA":"second"}`,
		`{"version":1,"tools":[]}`,
		`{"tests":[{"command":"ignored"}]}`,
		`{"summary":"first"} {"summary":"second"}`,
	} {
		quoted, err := json.Marshal(raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, input := range []json.RawMessage{quoted, json.RawMessage(raw)} {
			if _, err := decodeHandoffResult(input); err == nil {
				t.Fatal("接收了不唯一或不支持的回报字段")
			}
		}
	}
}

// TestHandoffEvidence 接收 t（*testing.T），无返回值。出现路径扩展、混淆自报与本机差异、旧范围继续生效或直接改任务时失败。
func TestHandoffEvidence(t *testing.T) {
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "交接审阅", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "核对回报"})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := readTaskWorkspace(t.Context(), p, task)
	if err != nil || len(ws.Trees) != 1 {
		t.Fatal("未读取临时工作树", err)
	}
	in := handoffInput{Tree: ws.Trees[0], Template: "feature", Version: task.UpdatedAt, ProjectVersion: p.UpdatedAt}
	// 文件名中的方括号必须按字面值处理。另一文件恰好匹配通配表达式，隐藏路径既不能展示也不能指定读取。
	for name, content := range map[string]string{"file[1].txt": "核对这一项\nTOKEN=fixture-private\n", "file1.txt": "另一项修改\n", ".env": "仅用于过滤\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	fixtureGit(t, dir, "add", "-f", "--", ".")
	fixtureGit(t, dir, "commit", "-m", "本机改动")
	first := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "其他提交")
	second := fixtureGit(t, dir, "rev-parse", "HEAD")
	result := disclosure.HandoffResult{Version: 1, Task: task.ID, Base: in.Tree.Head, Summary: "待核对", Files: []string{"file[1].txt", "missing.txt"}, Commits: []string{first}}
	in.Result, err = json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	route := p.ID + "/tasks/" + task.ID + "/handoff/"
	// reload 无参数，返回本次核对版本。每次重新读取时检查文件归属，不允许补丁直接进入清单。
	reload := func() string {
		t.Helper()
		got := aiPost(t, m, route+"report", in)
		var view handoffReview
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &view) != nil || view.Revision == "" || view.Head != second ||
			len(view.Changes) != 2 || !view.Hidden || len(view.Unmatched) != 1 || view.Unmatched[0] != "missing.txt" ||
			strings.Contains(got.Body.String(), ".env") || strings.Contains(got.Body.String(), "核对这一项") {
			t.Fatalf("清单越界或文件对照不符 %s", got.Body)
		}
		for _, row := range view.Changes {
			if row.Reported != (row.Path == "file[1].txt") || !row.Readable || row.Kind != "A" {
				t.Fatal("未区分代理声明和实际变更")
			}
		}
		return view.Revision
	}
	in.Revision = reload()
	// 同一份回报由新版粘贴区再次送达，协议外层发生变化不应改变已核对的内容。
	in.Result, err = json.Marshal(string(in.Result))
	if err != nil || reload() != in.Revision {
		t.Fatal("新旧回报格式核对结果不一致", err)
	}
	in.File = "file[1].txt"
	patch := aiPost(t, m, route+"patch", in)
	if patch.Code != 200 || !strings.Contains(patch.Body.String(), "核对这一项") || strings.Contains(patch.Body.String(), "fixture-private") || strings.Contains(patch.Body.String(), "另一项修改") {
		t.Fatalf("单项补丁内容不符 %s", patch.Body)
	}
	for _, name := range []string{".env", "missing.txt", "*.txt"} {
		in.File = name
		if got := aiPost(t, m, route+"patch", in); got.Code != 400 {
			t.Fatal("放行了清单外路径")
		}
	}
	in.File = ""
	in.Selected = []string{second}
	if got := aiPost(t, m, route+"selection", in); got.Code != 400 {
		t.Fatal("通过了代理未声明的提交")
	}
	in.Selected = []string{first}
	if got := aiPost(t, m, route+"selection", in); got.Code != 200 {
		t.Fatal("无法加入编辑候选", got.Body)
	}
	in.Template = "review"
	in.Revision = reload()
	if got := aiPost(t, m, route+"selection", in); got.Code != 400 {
		t.Fatal("只读审阅生成编辑候选")
	}
	in.Template = "feature"
	in.Revision = reload()
	st.aiRuns.cancel(p.ID)
	if got := aiPost(t, m, route+"selection", in); got.Code != 409 {
		t.Fatal("停止后接受旧核对版本")
	}
	in.Revision = reload()
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "核对期间移动终点")
	if got := aiPost(t, m, route+"selection", in); got.Code != 409 {
		t.Fatal("终点移动后仍允许导入")
	}
	if row, err := st.GetTask(task.ID); err != nil || !row.UpdatedAt.Equal(task.UpdatedAt) || len(row.details().Development) != 0 {
		t.Fatal("核对阶段修改了任务")
	}
}
