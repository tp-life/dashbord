// 交接目录用例只创建临时仓库，模拟多层规则、未提交覆盖和人工导入回报，不会调用模型或执行代理指令。
package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/disclosure"
)

// TestHandoffDirectoryRules 接收 t（*testing.T），无返回值。错误接受歧义路径、越出祖先范围或重复加载共享规则时失败。
func TestHandoffDirectoryRules(t *testing.T) {
	dirs := disclosure.HandoffDirectories{"src/列表", "src/详情"}
	got, err := dirs.RulePaths()
	if err != nil || !slices.Equal(got, []string{"AGENTS.md", "src/AGENTS.md", "src/列表/AGENTS.md", "src/详情/AGENTS.md"}) {
		t.Fatal("规则路径顺序不符", err, got)
	}
	if dirs.Outside("src/列表/view.ts") || !dirs.Outside("src/列表页/view.ts") || !dirs.Outside("src/详情") || (disclosure.HandoffDirectories{}).Outside("readme.md") {
		t.Fatal("目录边界判定错误")
	}
	for _, bad := range []disclosure.HandoffDirectories{{""}, {"a", "a"}, {"/etc"}, {"../src"}, {"src/../other"}, {".git"}, {"src/*"}, {"src/keys"}, {"src//a"}, {"a/b/c/d/e/f/g/h/i"}, {"a", "b", "c", "d", "e", "f"}} {
		if _, err := bad.RulePaths(); err == nil {
			t.Fatal("接受了不安全范围", bad)
		}
	}
}

// TestHandoffScopedDraft 接收 t（*testing.T），无返回值。错误选择规则、确认后替换范围或漏报目录外文件均失败。
func TestHandoffScopedDraft(t *testing.T) {
	dir := newFixtureRepo(t)
	// write 接收仓库相对文件和测试文字（string），无返回值。建目录或写入失败直接中止，避免使用缺失的规则作断言。
	write := func(name, body string) {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("AGENTS.md", "根规则")
	write("src/AGENTS.md", "父级约定")
	write("src/ui/AGENTS.md", "组件约束\nTOKEN=fixture-private")
	write("src/lib/main.go", "本次未改动")
	write("src/ui2/AGENTS.md", "其他组件的约定")
	write("huge/AGENTS.md", strings.Repeat("a", 12000))
	write("broken/AGENTS.md", "开头\x00二进制")
	fixtureGit(t, dir, "add", "--", ".")
	fixtureGit(t, dir, "commit", "-m", "准备交接约束")
	write("src/AGENTS.md", "工作区内的临时覆盖")
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "子目录规则", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "核对组件"})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := readTaskWorkspace(t.Context(), p, task)
	if err != nil || len(ws.Trees) != 1 {
		t.Fatal("无法读取交接工作树", err)
	}
	m := NewWithStore(st)
	route := p.ID + "/tasks/" + task.ID + "/handoff/"
	in := handoffInput{Tree: ws.Trees[0], Template: "feature", Version: task.UpdatedAt, ProjectVersion: p.UpdatedAt, Directories: disclosure.HandoffDirectories{"src/ui", "src/lib"}}
	got := aiPost(t, m, route+"draft", in)
	if got.Code != 200 || strings.Contains(got.Body.String(), "父级约定") {
		t.Fatal("未勾选时暴露规则", got.Body)
	}
	in.Instructions = true
	got = aiPost(t, m, route+"draft", in)
	var draft struct{ Body, Targets string }
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &draft) != nil || draft.Targets != "src/ui\nsrc/lib" ||
		!strings.Contains(draft.Body, "根规则") || strings.Count(draft.Body, "父级约定") != 1 || !strings.Contains(draft.Body, "组件约束") ||
		!strings.Contains(draft.Body, "src/lib/AGENTS.md") || strings.Contains(draft.Body, "fixture-private") || strings.Contains(draft.Body, "其他组件") || strings.Contains(draft.Body, "临时覆盖") {
		t.Fatal("未按起点和选择读取规则", got.Body)
	}
	for _, bad := range []string{"src/missing", "src/lib/main.go", "huge", "broken"} {
		invalid := in
		invalid.Directories = disclosure.HandoffDirectories{bad}
		if got := aiPost(t, m, route+"draft", invalid); got.Code != 400 || strings.Contains(got.Body.String(), "根规则") {
			t.Fatal("不完整的规则仍然可见", bad, got.Body)
		}
	}
	in.Body = "人工调整的正文"
	got = aiPost(t, m, route+"preview", in)
	var preview struct{ Body, Confirmation string }
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &preview) != nil || preview.Confirmation == "" || !strings.Contains(preview.Body, "- src/ui\n- src/lib") {
		t.Fatal("预览缺少指定范围", got.Body)
	}
	in.Confirmation = preview.Confirmation
	in.Directories = disclosure.HandoffDirectories{"src/ui"}
	if got = aiPost(t, m, route+"export", in); got.Code != 409 {
		t.Fatal("替换目录后沿用旧确认")
	}
	// 终点已删除原目录，仍按起始提交判断归属。同名前缀的兄弟目录及仅自报的额外路径必须单独提示。
	fixtureGit(t, dir, "rm", "src/ui/AGENTS.md")
	write("src/ui2/view.ts", "实际额外修改")
	fixtureGit(t, dir, "add", "--", "src/ui2/view.ts")
	fixtureGit(t, dir, "commit", "-m", "删除目标并修改兄弟目录")
	head := fixtureGit(t, dir, "rev-parse", "HEAD")
	in.Result, err = json.Marshal(disclosure.HandoffResult{Version: 1, Task: task.ID, Base: in.Tree.Head, Summary: "核对删除", Files: []string{"src/ui/AGENTS.md", "other.md"}, Commits: []string{head}})
	if err != nil {
		t.Fatal(err)
	}
	got = aiPost(t, m, route+"report", in)
	var view handoffReview
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &view) != nil || view.Revision == "" || len(view.Changes) != 2 || !slices.Equal(view.OutsideClaims, []string{"other.md"}) {
		t.Fatal("交接范围复核失败", got.Body)
	}
	for _, row := range view.Changes {
		if row.Outside != (row.Path == "src/ui2/view.ts") {
			t.Fatal("目录外提示错误", row)
		}
	}
	in.Selected = []string{head}
	in.Revision = view.Revision
	in.Directories = disclosure.HandoffDirectories{"src"}
	if got = aiPost(t, m, route+"selection", in); got.Code != 409 {
		t.Fatal("范围扩大后仍允许采纳旧结果", got.Body)
	}
}
