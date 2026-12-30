// 单文件问答在临时仓库与模拟模型之间运行。用例核对实际发送内容，不需要外网、真实模型和跨模块测试工具。
package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/disclosure"
)

// TestAssistantCodeScope 接收 t（*testing.T），无返回值。任何越权读取、读取未提交内容、证据漂移或预览不一致均失败。
func TestAssistantCodeScope(t *testing.T) {
	dir := newFixtureRepo(t)
	const file = "library[1].go"
	// write 接收 name（临时仓库文件名）与 text（用例正文），无返回值。只在本次用例独占目录写入，失败即终止。
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(file, "package sample\nfunc localOnlyHeader() {\n    oldValue()\n}\n")
	fixtureGit(t, dir, "add", "--", ".")
	fixtureGit(t, dir, "commit", "-m", "初始化示例")
	write(file, "package sample\nfunc localOnlyHeader() {\n    newValue()\n}\n")
	write("library1.go", "package forbiddenSibling\n")
	write("settings.go", "package privateSettings\n")
	write(".env", "fixture-hidden\n")
	write("extra.py", "print('visible')\nTOKEN=fixture-private\n")
	fixtureGit(t, dir, "add", "-f", "--", ".")
	fixtureGit(t, dir, "commit", "-m", "调整调用")
	head := fixtureGit(t, dir, "rev-parse", "HEAD")
	write(file, "uncommittedContent()\n")
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "源码选择", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "核对代码", DevelopmentEdit: []string{"commit:" + head}})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	client := &captureAI{model: "fixture"}
	m.AI = client
	root := p.ID + "/ai/"
	var commits assistantCommitPage
	if w := aiPost(t, m, root+"commits", map[string]string{"task_id": task.ID}); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &commits) != nil || len(commits.Items) != 1 {
		t.Fatal("提交范围不符", w.Body)
	}
	picked := commits.Items[0].assistantCommitChoice
	if w := aiPost(t, m, root+"commit-files", map[string]any{"commit": picked}); w.Code != 409 {
		t.Fatal("任务选择被用于项目会话")
	}
	w := aiPost(t, m, root+"commit-files", map[string]any{"task_id": task.ID, "commit": picked})
	var list struct{ Items []assistantFile }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 3 {
		t.Fatal("文件范围不符", w.Body)
	}
	for _, private := range []string{"settings.go", ".env", "fixture-private", "newValue", "uncommittedContent", dir} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatal("清单泄露了路径或正文")
		}
	}
	keys := map[string]string{}
	for _, row := range list.Items {
		keys[row.Path] = row.Key
	}
	choice := disclosure.CodeSelection{Commit: head, File: keys[file], Mode: "code", From: 3, To: 3}
	in := assistantInput{TaskID: task.ID, Commits: []assistantCommitChoice{picked}, Code: &choice, Question: "改动影响是什么？"}
	// preview 接收 want（本轮必须出现的选段），返回确认与实际外发文字。额外上下文、相邻文件或仓库路径进入正文均失败。
	preview := func(want string) (string, string) {
		t.Helper()
		got := aiPost(t, m, root+"ask/preview", in)
		var receipt struct {
			Confirmation, Content string
			Versions              []string
		}
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &receipt) != nil || receipt.Confirmation == "" || len(receipt.Versions) != 2 ||
			!strings.Contains(receipt.Versions[1], file) || !strings.Contains(receipt.Content, want) {
			t.Fatal("预览不符合选择", got.Body)
		}
		for _, hidden := range []string{file, dir, head, "localOnlyHeader", "uncommittedContent", "forbiddenSibling", "fixture-private", "package sample"} {
			if strings.Contains(receipt.Content, hidden) {
				t.Fatal("发送了未选择的信息")
			}
		}
		return receipt.Confirmation, receipt.Content
	}
	codeToken, content := preview("newValue()")
	if strings.Contains(content, "oldValue") {
		t.Fatal("源码选段混入删除行")
	}
	choice.Mode, choice.From, choice.To = "diff", 0, 0
	in.Confirmation = codeToken
	if got := aiPost(t, m, root+"ask", in); got.Code != 409 || client.calls != 0 {
		t.Fatal("借源码确认发送差异")
	}
	in.Confirmation = ""
	token, patch := preview("-    oldValue()")
	if !strings.Contains(patch, "+    newValue()") {
		t.Fatal("缺少差异新增行")
	}
	in.Confirmation = token
	answer := aiPost(t, m, root+"ask", in)
	var reply struct{ Sources []assistantSource }
	if answer.Code != 200 || json.Unmarshal(answer.Body.Bytes(), &reply) != nil || len(reply.Sources) != 2 || reply.Sources[1].File != file ||
		reply.Sources[1].ID != head || client.calls != 1 || len(client.last.Messages) != 1 || client.last.Messages[0].Content != patch {
		t.Fatal("差异引用或最终请求与预览不一致", answer.Body)
	}
	in.Confirmation = ""
	choice.File = keys["extra.py"]
	if got := aiPost(t, m, root+"ask/preview", in); got.Code != 409 || strings.Contains(got.Body.String(), "fixture-private") {
		t.Fatal("敏感新增文件通过差异预览")
	}
	choice.File = file
	if got := aiPost(t, m, root+"ask/preview", in); got.Code != 409 {
		t.Fatal("允许直接指定路径")
	}
	choice.File = keys[file]
	st.aiRuns.cancel(p.ID)
	if got := aiPost(t, m, root+"ask/preview", in); got.Code != 409 {
		t.Fatal("撤销后沿用旧文件选择")
	}
}
