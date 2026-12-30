// 项目助手的提交取材用临时 Git 仓库和模拟模型验证，测试不读取开发者仓库、不向外部服务发送数据。
package projects

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestAssistantCommitSelection 接收 t（*testing.T），无返回值。越权、旧缓存进入候选或模型正文与预览不同均使测试失败。
func TestAssistantCommitSelection(t *testing.T) {
	dir := newFixtureRepo(t)
	initial := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "核对交付目录", "-m", "不应发送的提交正文")
	sha := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "TOKEN=fixture-private")
	sensitive := fixtureGit(t, dir, "rev-parse", "HEAD")
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "提交取材", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "未勾选任务标题", DevelopmentEdit: []string{"commit:" + sha, "commit:" + sensitive}})
	if err != nil {
		t.Fatal(err)
	}
	// 模拟按编号命中的缓存。即使提交仍然可达，未人工确认的关联也不能为任务扩大选材范围。
	if _, err = st.LinkTaskCommit(task.ID, TaskCommit{SHA: initial, Subject: "旧缓存", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	client := &captureAI{model: "fixture"}
	m.AI = client
	root := p.ID + "/ai/"
	// candidates 接收 taskID（可空任务标识）和 query（关键词），返回本机候选。越界或缺少版本时终止用例。
	candidates := func(taskID, query string) assistantCommitPage {
		t.Helper()
		w := aiPost(t, m, root+"commits", map[string]string{"task_id": taskID, "query": query})
		var page assistantCommitPage
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Revision == "" {
			t.Fatalf("读取候选失败 %s", w.Body)
		}
		for _, hidden := range []string{"旧缓存", "fixture-private", "fixture@example.invalid", "不应发送的提交正文", dir, sensitive} {
			if strings.Contains(w.Body.String(), hidden) {
				t.Fatal("候选泄露未授权内容")
			}
		}
		return page
	}
	all := candidates("", "")
	scoped := candidates(task.ID, "")
	if len(all.Items) != 2 || len(scoped.Items) != 1 || scoped.Items[0].ID != sha || len(candidates(task.ID, "private").Items) != 0 {
		t.Fatal("未隔离任务或敏感标题")
	}
	picked := scoped.Items[0].assistantCommitChoice
	in := assistantInput{TaskID: task.ID, Question: "这次改动涉及什么？", Commits: []assistantCommitChoice{picked}}
	forged := picked
	forged.ID = initial
	changed := picked
	changed.At = changed.At.Add(time.Second)
	other := picked
	other.Revision = all.Revision
	for _, choices := range [][]assistantCommitChoice{{forged}, {changed}, {other}, {picked, picked}} {
		invalid := in
		invalid.Commits = choices
		if w := aiPost(t, m, root+"ask/preview", invalid); w.Code != 409 {
			t.Fatal("未拒绝无效提交选择", w.Code)
		}
	}
	preview := aiPost(t, m, root+"ask/preview", in)
	var receipt struct{ Confirmation, Content string }
	if preview.Code != 200 || json.Unmarshal(preview.Body.Bytes(), &receipt) != nil || receipt.Confirmation == "" || !strings.Contains(receipt.Content, "核对交付目录") || client.calls != 0 {
		t.Fatalf("预览越界或内容不符 %s", preview.Body)
	}
	for _, hidden := range []string{sha, dir, task.Title, "fixture@example.invalid", "不应发送的提交正文", "initial", "fixture-private"} {
		if strings.Contains(receipt.Content, hidden) {
			t.Fatal("多发送了未选择的资料")
		}
	}
	in.Confirmation = receipt.Confirmation
	got := aiPost(t, m, root+"ask", in)
	var answer struct{ Sources []assistantSource }
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &answer) != nil || len(answer.Sources) != 1 || answer.Sources[0].Kind != "commit" || answer.Sources[0].ID != sha ||
		client.calls != 1 || len(client.last.Messages) != 1 || client.last.Messages[0].Content != receipt.Content {
		t.Fatalf("外发内容或来源跳转标识不符 %s", got.Body)
	}
	// 保留原提交的可达性，只移动 HEAD。应按用户看过的授权版本拒绝，不能因为原提交仍存在而接受旧确认。
	in.Confirmation = ""
	preview = aiPost(t, m, root+"ask/preview", in)
	receipt.Confirmation = ""
	if preview.Code != 200 || json.Unmarshal(preview.Body.Bytes(), &receipt) != nil || receipt.Confirmation == "" {
		t.Fatal("二次预览失败")
	}
	in.Confirmation = receipt.Confirmation
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "更新本机历史")
	if w := aiPost(t, m, root+"ask", in); w.Code != 409 || client.calls != 1 {
		t.Fatal("历史变化后仍调用了模型")
	}
}

// TestAssistantCommitCursor 接收 t（*testing.T），无返回值。相同时间的记录重复、跳过或跨条件重用游标时失败。
func TestAssistantCommitCursor(t *testing.T) {
	var items []assistantCommitItem
	for i := range 21 {
		items = append(items, assistantCommitItem{assistantCommitChoice: assistantCommitChoice{ID: fmt.Sprintf("%040x", i), At: time.Unix(100, 0), Revision: "r1"}, Title: "Update"})
	}
	first, err := commitCandidates(items, "r1", "update", "")
	if err != nil || len(first.Items) != 20 || first.Next == "" {
		t.Fatal("第一页错误")
	}
	next, err := commitCandidates(items, "r1", "Update", first.Next)
	if err != nil || len(next.Items) != 1 || next.Items[0].ID != items[20].ID || next.Next != "" {
		t.Fatal("下一页丢失或重复")
	}
	if _, err = commitCandidates(items, "r2", "update", first.Next); err == nil {
		t.Fatal("旧仓库版本游标被复用")
	}
	if _, err = commitCandidates(items, "r1", "up", first.Next); err == nil {
		t.Fatal("旧检索条件游标被复用")
	}
}
