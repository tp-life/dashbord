// 操作恢复用例只访问临时仓库。每次请求重新挂载模块，确保刷新不依赖任何进程内的操作缓存。
package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/repository"
)

// sequenceFixture 接收 t（独立用例），返回临时工作树、本机存储与项目。构造同一行有改动的两条分支，创建失败终止。
func sequenceFixture(t *testing.T) (string, *Store, *Project) {
	t.Helper()
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "sequence", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	// commit 接收 text（作为内容和说明的单行文本），无返回值，写入错误立即终止。
	commit := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte(text+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		fixtureGit(t, dir, "add", "file.txt")
		fixtureGit(t, dir, "commit", "-m", text)
	}
	commit("common")
	fixtureGit(t, dir, "switch", "-c", "topic")
	commit("other")
	fixtureGit(t, dir, "switch", "main")
	commit("local")
	return dir, st, p
}

// TestSequenceMergeRestart 接收 t（临时项目），无返回值。预览误写、重复执行、状态丢失、冲突标记未处理或无法继续时失败。
func TestSequenceMergeRestart(t *testing.T) {
	dir, st, p := sequenceFixture(t)
	path := p.ID + "/git/sequence"
	head := fixtureGit(t, dir, "rev-parse", "HEAD")
	target := fixtureGit(t, dir, "rev-parse", "topic")
	in := repository.SequenceIntent{Kind: "merge", Action: "start", Target: target, Ref: "refs/heads/topic"}
	// preview 接收 in（操作选择），返回已核对的版本与影响。请求未成功或缺少摘要时停止。
	preview := func(in repository.SequenceIntent) sequencePlan {
		t.Helper()
		w := taskRequest(t, st, "POST", path+"/preview", in)
		var plan sequencePlan
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil || plan.Token == "" {
			t.Fatal(w.Code, w.Body.String())
		}
		return plan
	}
	plan := preview(in)
	if !slices.Equal(plan.Overlap, []string{"file.txt"}) || fixtureGit(t, dir, "for-each-ref", historyPrefix) != "" {
		t.Fatal("预览未正确交集或生成引用")
	}
	cmd := sequenceCommand{SequenceIntent: in, Token: plan.Token}
	fixtureGit(t, dir, "update-ref", "refs/heads/topic", head)
	if w := taskRequest(t, st, "POST", path, cmd); w.Code != 409 {
		t.Fatal("目标已移动仍然执行")
	}
	fixtureGit(t, dir, "update-ref", "refs/heads/topic", target)
	cmd.Token = preview(in).Token
	w := taskRequest(t, st, "POST", path, cmd)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = taskRequest(t, st, "GET", path, nil)
	var state sequenceSnapshot
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &state) != nil || state.Kind != "merge" || !slices.Equal(state.Conflicts, []string{"file.txt"}) {
		t.Fatal(w.Code, w.Body.String())
	}
	if diff, err := gitWorkDiff(t.Context(), dir, "file.txt", false); err != nil || diff.Status != "U" || !strings.Contains(diff.Patch, "<<<<<<<") {
		t.Fatal("冲突组合差异丢失", diff, err)
	}
	if w = taskRequest(t, st, "POST", path, cmd); w.Code != 409 {
		t.Fatal("刷新后重新开始旧命令")
	}
	next := repository.SequenceIntent{Kind: "merge", Action: "continue"}
	fixtureGit(t, dir, "add", "file.txt")
	if w = taskRequest(t, st, "POST", path+"/preview", next); w.Code != 409 {
		t.Fatal("未消除冲突标记就继续")
	}
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("both\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "add", "file.txt")
	w = taskRequest(t, st, "POST", path, sequenceCommand{SequenceIntent: next, Token: preview(next).Token})
	if w.Code != 200 || fixtureGit(t, dir, "show", "HEAD:file.txt") != "both" || fixtureGit(t, dir, "rev-parse", "HEAD^2") != target {
		t.Fatal(w.Code, w.Body.String())
	}
}

// TestSequenceAbortPreservesEdits 接收 t（独立仓库），无返回值。解决过程中继续保存导致版本漂移、原件或索引副本丢失时失败。
func TestSequenceAbortPreservesEdits(t *testing.T) {
	dir, st, p := sequenceFixture(t)
	path := p.ID + "/git/sequence"
	original := fixtureGit(t, dir, "rev-parse", "HEAD")
	if _, err := runGit(t.Context(), dir, "merge", "--no-edit", "topic"); err == nil {
		t.Fatal("夹具没有产生冲突")
	}
	// put 接收 text（本机人工处理版本），无返回值，文件系统失败则终止。
	put := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("resolved index")
	fixtureGit(t, dir, "add", "file.txt")
	put("first edit")
	intent := repository.SequenceIntent{Kind: "merge", Action: "abort"}
	view, err := inspectSequence(t.Context(), p, intent)
	if err != nil || view.Backups != 2 {
		t.Fatal(view.Backups, err)
	}
	put("second edit")
	w := taskRequest(t, st, "POST", path, sequenceCommand{SequenceIntent: intent, Token: view.Token})
	if w.Code != 409 {
		t.Fatal("接受了旧的冲突解决版本")
	}
	view, err = inspectSequence(t.Context(), p, intent)
	if err != nil {
		t.Fatal(err)
	}
	w = taskRequest(t, st, "POST", path, sequenceCommand{SequenceIntent: intent, Token: view.Token})
	var outcome struct {
		Finished bool
		Note     string
		State    sequenceSnapshot
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &outcome) != nil || fixtureGit(t, dir, "rev-parse", "HEAD") != original {
		t.Fatal(w.Code, w.Body.String())
	}
	// Git 可能拒绝覆盖暂存后又编辑的文件。此时必须返回仍在合并的真实状态，不能强制回退或误报成功。
	if !outcome.Finished {
		if outcome.Note == "" || outcome.State.Kind != "merge" || fixtureGit(t, dir, "show", ":file.txt") != "resolved index" {
			t.Fatal(w.Body.String())
		}
		if data, err := os.ReadFile(filepath.Join(dir, "file.txt")); err != nil || string(data) != "second edit" {
			t.Fatal("Git 拒绝后仍改动了文件")
		}
	} else if outcome.State.Kind != "" || fixtureGit(t, dir, "status", "--porcelain") != "" {
		t.Fatal("中止状态与实际工作树不符")
	}
	w = taskRequest(t, st, "GET", p.ID+"/git/recoveries", nil)
	var result struct{ Files []recoveryFile }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Files) != 2 {
		t.Fatal(w.Code, w.Body.String())
	}
	found := map[string]string{}
	for _, file := range result.Files {
		data, e := os.ReadFile(file.Original)
		if e != nil {
			t.Fatal(e)
		}
		found[file.Source] = string(data)
	}
	if found["index"] != "resolved index" || found["worktree"] != "second edit" {
		t.Fatal("两份人工处理版本未被保留")
	}
}

// TestSequenceRebaseTodo 接收 t（标记夹具），无返回值。变基被错认成摘取或自动接管包含命令的外部待办时失败。
func TestSequenceRebaseTodo(t *testing.T) {
	oid := strings.Repeat("a", 40)
	view := sequenceSnapshot{SequenceState: repository.SequenceState{Head: oid}}
	markers := map[string]string{"rebase-merge": ".", "rebase-merge/head-name": "refs/heads/main", "rebase-merge/orig-head": oid,
		"rebase-merge/onto": oid, "rebase-merge/git-rebase-todo": "pick " + oid + " title\n", "CHERRY_PICK_HEAD": oid}
	classifySequence(&view, markers)
	if view.Kind != "rebase" || view.Blocked != "" {
		t.Fatal(view)
	}
	markers["rebase-merge/git-rebase-todo"] = "exec external-task\n"
	classifySequence(&view, markers)
	if view.Blocked == "" {
		t.Fatal("接管了交互待办")
	}
}

// TestHistoryAndSequenceDirectoryReplacement 接收 t（独立仓库），无返回值。
// 原地替换 Git 管理目录后，旧合并和重置请求都须在建立恢复点之前停止。任何写入或未阻断都使测试失败。
func TestHistoryAndSequenceDirectoryReplacement(t *testing.T) {
	dir, st, p := sequenceFixture(t)
	head := fixtureGit(t, dir, "rev-parse", "HEAD")
	merge := repository.SequenceIntent{Kind: "merge", Action: "start", Ref: "refs/heads/topic", Target: fixtureGit(t, dir, "rev-parse", "topic")}
	seq, err := inspectSequence(t.Context(), p, merge)
	if err != nil {
		t.Fatal(err)
	}
	reset := repository.HistoryIntent{Action: "soft", Target: fixtureGit(t, dir, "rev-parse", "HEAD^")}
	history, err := inspectHistory(t.Context(), p, reset)
	if err != nil {
		t.Fatal(err)
	}
	replaceFixtureDirectory(t, filepath.Join(dir, ".git"))
	if w := taskRequest(t, st, "POST", p.ID+"/git/sequence", sequenceCommand{SequenceIntent: merge, Token: seq.Token}); w.Code != 409 {
		t.Fatal("仓库被替换后仍能合并", w.Code, w.Body.String())
	}
	if w := taskRequest(t, st, "POST", p.ID+"/git/history", historyCommand{HistoryIntent: reset, Token: history.Token}); w.Code != 409 {
		t.Fatal("仓库被替换后仍能重置", w.Code, w.Body.String())
	}
	if fixtureGit(t, dir, "rev-parse", "HEAD") != head || fixtureGit(t, dir, "for-each-ref", historyPrefix) != "" || fixtureGit(t, dir, "status", "--porcelain") != "" {
		t.Fatal("旧请求改变了当前提交、工作树或恢复点")
	}
}
