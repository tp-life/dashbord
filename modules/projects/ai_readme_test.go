// README 用例只使用临时项目和本机临时仓库，不访问远端、不调用真实模型。
package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/disclosure"
)

// TestAssistantReadmeRange 接收 t（*testing.T），无返回值。误读未提交文件、越界、敏感行获准或旧确认可复用时失败。
func TestAssistantReadmeRange(t *testing.T) {
	dir := newFixtureRepo(t)
	path := filepath.Join(dir, "README.md")
	if err := os.WriteFile(path, []byte("不应发送的首行\n核对工程说明\nTOKEN=fixture-private\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "add", "README.md")
	fixtureGit(t, dir, "commit", "-m", "文档基线")
	head := fixtureGit(t, dir, "rev-parse", "HEAD")
	if err := os.WriteFile(path, []byte("工作树临时内容\n工作树临时内容\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "摘录", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	client := &captureAI{model: "fixture"}
	m.AI = client
	route := p.ID + "/ai/ask"
	in := assistantInput{Question: "需要核对什么？", Readme: &disclosure.ReadmeRange{From: 2, To: 2}}
	preview := aiPost(t, m, route+"/preview", in)
	var reply struct {
		Confirmation, Content string
		Versions              []string
	}
	if preview.Code != 200 || json.Unmarshal(preview.Body.Bytes(), &reply) != nil || reply.Confirmation == "" || len(reply.Versions) != 1 ||
		!strings.Contains(reply.Versions[0], head[:10]) || !strings.Contains(reply.Content, "核对工程说明") {
		t.Fatalf("选段或核对版本错误 %s", preview.Body)
	}
	for _, hidden := range []string{head[:10], "首行", "fixture-private", "工作树临时内容"} {
		if strings.Contains(reply.Content, hidden) {
			t.Fatal("模型正文超出选段")
		}
	}
	invalid := in
	invalid.Readme = &disclosure.ReadmeRange{From: 2, To: 3}
	if got := aiPost(t, m, route+"/preview", invalid); got.Code != 409 || strings.Contains(got.Body.String(), "fixture-private") {
		t.Fatal("敏感行通过预览")
	}
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "移动基线")
	in.Confirmation = reply.Confirmation
	if got := aiPost(t, m, route, in); got.Code != 409 || client.calls != 0 {
		t.Fatal("仓库版本变化后继续使用了旧确认")
	}
}
