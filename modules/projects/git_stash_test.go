// 储藏用例仅操作独立 Git 夹具，外部插入通过同一临时仓库的第二次命令模拟，不访问开发者的工作树。
package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStashIdentityAndRecovery 接收 t（隔离测试环境），无返回值。旧序号删除新对象、批准串用或原始暂存状态未恢复时失败。
func TestStashIdentityAndRecovery(t *testing.T) {
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "stash", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	path := p.ID + "/git/stash"
	// save 接收 name（本次新增文件名），返回最新储藏。文件、临时 Git 或列表解析失败时终止。
	save := func(name string) StashEntry {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		fixtureGit(t, dir, "add", name)
		fixtureGit(t, dir, "stash", "push", "-m", "相同标题")
		rows, err := gitListStashes(t.Context(), dir)
		if err != nil || len(rows) == 0 {
			t.Fatal(rows, err)
		}
		return rows[0]
	}
	// preview 接收 cmd（动作和来源），返回经服务端确认的目标版本。意外错误、缺失统计或对象串用时终止。
	preview := func(cmd stashCommand) stashCommand {
		t.Helper()
		w := taskRequest(t, st, "POST", path+"/preview", cmd)
		var view stashPreview
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Token == "" || view.Entry.OID != cmd.OID || view.Summary == "" {
			t.Fatal(w.Code, w.Body.String())
		}
		cmd.Token = view.Token
		return cmd
	}
	first := save("before")
	old := preview(stashCommand{Action: "drop", Ref: first.Ref, OID: first.OID})
	second := save("after")
	if w := taskRequest(t, st, "POST", path, old); w.Code != 409 {
		t.Fatal("接受重排前的删除指令", w.Code)
	}
	if fixtureGit(t, dir, "rev-parse", "refs/stash") != second.OID {
		t.Fatal("错误删除新对象")
	}
	cmd := preview(stashCommand{Action: "branch", Branch: "restore/before", Ref: "stash@{1}", OID: first.OID, RestoreIndex: true})
	other := cmd
	other.Branch = "restore/unapproved"
	if w := taskRequest(t, st, "POST", path, other); w.Code != 409 {
		t.Fatal("批准跨分支复用", w.Code)
	}
	if w := taskRequest(t, st, "POST", path, cmd); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if fixtureGit(t, dir, "branch", "--show-current") != cmd.Branch || fixtureGit(t, dir, "show", ":before") != "before" {
		t.Fatal("未恢复指定分支和索引")
	}
	if fixtureGit(t, dir, "rev-parse", "stash@{1}") != first.OID {
		t.Fatal("恢复后原件不在")
	}
}

// TestAutoStashBeforeSwitch 接收 t（临时仓库），无返回值。错误分支产生副作用、漏存未跟踪文件或缺少唯一回执时失败。
func TestAutoStashBeforeSwitch(t *testing.T) {
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "switch", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "draft"), []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"action": "switch", "name": "next", "auto_stash": true}
	path := p.ID + "/git/branch"
	if w := taskRequest(t, st, "POST", path, body); w.Code != 409 || fixtureGit(t, dir, "stash", "list") != "" {
		t.Fatal("目标失效仍执行了储藏", w.Code)
	}
	fixtureGit(t, dir, "branch", "next")
	w := taskRequest(t, st, "POST", path, body)
	var reply struct{ Saved *StashEntry }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Saved == nil {
		t.Fatal(w.Code, w.Body.String())
	}
	saved := reply.Saved
	if !strings.Contains(saved.Message, "dashbord-") || fixtureGit(t, dir, "show", saved.OID+"^3:draft") != "local" {
		t.Fatal("自动储藏缺少来源或文件")
	}
	if fixtureGit(t, dir, "branch", "--show-current") != "next" || fixtureGit(t, dir, "status", "--porcelain") != "" {
		t.Fatal("切换后的工作树不符合预期")
	}
}
