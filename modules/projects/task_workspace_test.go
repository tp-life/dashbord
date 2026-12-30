// 工作树用例只在临时目录内创建本机仓库，禁止读取全局 Git 配置，不启动编辑器。
package projects

import (
	"os"
	"path/filepath"
	"testing"
)

// TestTaskWorkspaceBranches 接收 t（独立文件系统和上下文），无返回值。目录复用、起点失效、切换原工作树或清单错误时失败。
func TestTaskWorkspaceBranches(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	dir := filepath.Join(t.TempDir(), "source")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	// 不固定 GIT_DIR 与 GIT_WORK_TREE，各工作树需自行定位公共仓库。
	fixtureGit(t, dir, "init", "-b", "main")
	fixtureGit(t, dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-m", "initial")
	p, task := &Project{ID: "p", LocalDir: dir}, &Task{ProjectID: "p"}
	ws, err := readTaskWorkspace(t.Context(), p, task)
	if err != nil || ws.Base.Branch != "main" || ws.Branches["main"] != ws.Base.Head {
		t.Fatal("读取本机仓库", err, ws)
	}
	action := workspaceAction{Action: "worktree", Name: "task/1", Directory: "task one", Start: "main", StartHead: ws.Base.Head}
	if err = createTaskBranch(t.Context(), ws, action); err != nil {
		t.Fatal(err)
	}
	after, err := readTaskWorkspace(t.Context(), p, task)
	if err != nil || !after.Base.same(ws.Base) || len(after.Trees) != 2 || after.Branches[action.Name] != ws.Base.Head {
		t.Fatal("新工作树不应切换当前目录的分支", err, after)
	}
	action.Name = "task/2"
	if err = createTaskBranch(t.Context(), after, action); err == nil {
		t.Fatal("复用了已有目录")
	}
	action.Action = "branch"
	action.StartHead = "outdated"
	if err = createTaskBranch(t.Context(), after, action); err == nil {
		t.Fatal("忽略起点变化")
	}
	action.StartHead = ws.Base.Head
	if err = createTaskBranch(t.Context(), after, action); err != nil {
		t.Fatal(err)
	}
	if fixtureGit(t, dir, "branch", "--show-current") != "main" {
		t.Fatal("创建分支不应切换原工作树")
	}
}
