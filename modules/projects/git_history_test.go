// 历史改写回归只在临时目录和临时索引中操作。远端跟踪引用由夹具写入，不访问网络。
package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/repository"
)

// TestMixedResetRecovery 接收 t（临时仓库和数据库），无返回值。原暂存区不可恢复、批准失效未阻止或工作区被覆盖时失败。
func TestMixedResetRecovery(t *testing.T) {
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "history", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	path := p.ID + "/git/history"
	base := fixtureGit(t, dir, "rev-parse", "HEAD")
	// put 接收 text（同一文件的独立版本），无返回值。写入失败立即停止，避免沿用旧夹具继续断言。
	put := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "file"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("committed")
	fixtureGit(t, dir, "add", "file")
	fixtureGit(t, dir, "commit", "-m", "second")
	old := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "update-ref", "refs/remotes/origin/main", old)
	put("index only")
	fixtureGit(t, dir, "add", "file")
	put("work only")
	// inspect 接收 in（待预览选择），返回服务端实际影响。读取出错或没有版本时终止。
	inspect := func(in repository.HistoryIntent) historyPlan {
		t.Helper()
		w := taskRequest(t, st, "POST", path+"/preview", in)
		var view historyPlan
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Token == "" {
			t.Fatal(w.Code, w.Body.String())
		}
		return view
	}
	in := repository.HistoryIntent{Action: "mixed", Target: base}
	view := inspect(in)
	if view.Removed != 1 || view.Published != 1 || !view.SaveIndex {
		t.Fatal("遗漏远端或原暂存内容", view)
	}
	fixtureGit(t, dir, "update-ref", "refs/remotes/origin/main", base)
	if w := taskRequest(t, st, "POST", path, historyCommand{HistoryIntent: in, Token: view.Token}); w.Code != 409 {
		t.Fatal("远端变化后接受旧批准", w.Code)
	}
	if fixtureGit(t, dir, "for-each-ref", historyPrefix) != "" {
		t.Fatal("过期预览产生写入")
	}
	w := taskRequest(t, st, "POST", path, historyCommand{HistoryIntent: in, Token: inspect(in).Token})
	var result struct{ Recovery []string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Recovery) != 2 {
		t.Fatal(w.Code, w.Body.String())
	}
	if fixtureGit(t, dir, "rev-parse", "HEAD") != base || fixtureGit(t, dir, "rev-parse", result.Recovery[0]) != old {
		t.Fatal("旧提交没有正确保留")
	}
	if fixtureGit(t, dir, "show", result.Recovery[1]+":file") != "index only" {
		t.Fatal("原索引丢失")
	}
	if data, err := os.ReadFile(filepath.Join(dir, "file")); err != nil || string(data) != "work only" {
		t.Fatal("工作区丢失", err)
	}
	w = taskRequest(t, st, "GET", path, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), result.Recovery[1]) || !strings.Contains(w.Body.String(), `"source":"reflog"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	recover := repository.HistoryIntent{Action: "recover", Target: old, Branch: "rescue"}
	w = taskRequest(t, st, "POST", path, historyCommand{HistoryIntent: recover, Token: inspect(recover).Token})
	if w.Code != 200 || fixtureGit(t, dir, "rev-parse", "rescue") != old || fixtureGit(t, dir, "branch", "--show-current") != "main" {
		t.Fatal("恢复分支改变当前工作树", w.Body.String())
	}
	if w = taskRequest(t, st, "POST", path+"/preview", recover); w.Code != 409 {
		t.Fatal("允许重复使用既有分支名")
	}
}

// TestAmendRequiresCurrentIndex 接收 t（独立夹具），无返回值。旧入口跳过确认、内容变化后直接写入或旧提交失去引用时失败。
func TestAmendRequiresCurrentIndex(t *testing.T) {
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "amend", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	old := fixtureGit(t, dir, "rev-parse", "HEAD")
	body := map[string]any{"amend": true, "message": "approved"}
	path := p.ID + "/git/commit"
	if w := taskRequest(t, st, "POST", path, body); w.Code != 409 {
		t.Fatal("未拦截无预览修补", w.Code)
	}
	in := repository.HistoryIntent{Action: "amend", Message: "approved"}
	view, err := inspectHistory(t.Context(), p, in)
	if err != nil {
		t.Fatal(err)
	}
	body["token"] = view.Token
	if err = os.WriteFile(filepath.Join(dir, "content"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "add", "content")
	if w := taskRequest(t, st, "POST", path, body); w.Code != 409 {
		t.Fatal("索引变化后仍被提交", w.Code)
	}
	view, err = inspectHistory(t.Context(), p, in)
	if err != nil {
		t.Fatal(err)
	}
	body["token"] = view.Token
	w := taskRequest(t, st, "POST", path, body)
	if w.Code != 200 || fixtureGit(t, dir, "for-each-ref", "--format=%(objectname)", historyPrefix) != old || fixtureGit(t, dir, "show", "HEAD:content") != "new" {
		t.Fatal(w.Code, w.Body.String())
	}
}

// TestWorkspaceResetIgnoredCollision 接收 t（临时仓库），无返回值。目标树包含本地被忽略的同名文件时，必须在预览阶段拒绝。
func TestWorkspaceResetIgnoredCollision(t *testing.T) {
	dir := newFixtureRepo(t)
	base := fixtureGit(t, dir, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(dir, "local.env"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "add", "local.env")
	fixtureGit(t, dir, "commit", "-m", "older")
	target := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "switch", "-c", "clean", base)
	if err := os.WriteFile(filepath.Join(dir, ".git", "info", "exclude"), []byte("local.env\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "local.env"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkHistoryPaths(t.Context(), dir, target); err == nil {
		t.Fatal("没有拦截忽略文件冲突")
	}
}
