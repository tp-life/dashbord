// 本机工作树回归只使用临时仓库和独立项目库，不启动真实项目命令或编辑器。
package projects

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// treeFixture 接收 t（测试上下文），返回独立仓库的项目、存储和工作区。初始化或读取失败立即终止。
func treeFixture(t *testing.T) (*Project, *Store, taskWorkspace) {
	t.Helper()
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR"} {
		// 空的 GIT_DIR 仍可能让 Git 改变仓库查找方式。先登记清理回调，再彻底移除当前进程的覆盖。
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := filepath.Join(t.TempDir(), "repo")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("local.tmp\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "add", ".gitignore")
	fixtureGit(t, dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "base")
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "worktrees", LocalDir: dir, DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := readProjectWorkspace(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	return p, st, ws
}

// treeApproval 输入 t（测试上下文）、st（独立库）、id（项目）和 in（待确认请求），返回服务端计划。预览失败或缺少批准摘要时终止。
func treeApproval(t *testing.T, st *Store, id string, in treeRequest) treePlan {
	t.Helper()
	res := taskRequest(t, st, "POST", id+"/git/worktrees/preview", in)
	var plan treePlan
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &plan) != nil || plan.Token == "" {
		t.Fatal(res.Code, res.Body.String())
	}
	return plan
}

// TestTreeCreateAndRemove 接收 t（临时仓库上下文），无返回值。旧确认覆盖新文件、忽略文件丢失、主工作树或分支被删时失败。
func TestTreeCreateAndRemove(t *testing.T) {
	p, st, ws := treeFixture(t)
	endpoint := p.ID + "/git/worktrees"
	in := treeRequest{workspaceAction: workspaceAction{Action: "worktree", Base: ws.Base, Name: "topic", StartHead: ws.Base.Head, Directory: "topic files"}}
	plan := treeApproval(t, st, p.ID, in)
	if _, err := os.Stat(plan.Tree.Path); !os.IsNotExist(err) {
		t.Fatal("预览写入了目录")
	}
	in.Token = plan.Token
	if res := taskRequest(t, st, "POST", endpoint, in); res.Code != 200 {
		t.Fatal(res.Body.String())
	}
	if res := taskRequest(t, st, "POST", endpoint, in); res.Code != 409 {
		t.Fatal("不得重复创建")
	}
	in = treeRequest{workspaceAction: workspaceAction{Action: "remove", Base: ws.Base, Tree: ws.Trees[0]}}
	if res := taskRequest(t, st, "POST", endpoint+"/preview", in); res.Code != 409 {
		t.Fatal("不能移除主目录")
	}
	in.Tree = plan.Tree
	// 没有进程探测权限的宿主必须拒绝移除，不能为了运行测试而放宽生产规则。
	if _, known := treeProcesses(t.Context()); !known {
		if res := taskRequest(t, st, "POST", endpoint+"/preview", in); res.Code != 409 {
			t.Fatal("进程状态未知仍允许移除")
		}
		return
	}
	in.Token = treeApproval(t, st, p.ID, in).Token
	for _, name := range []string{"new.txt", "local.tmp", ".gitignore"} {
		path := filepath.Join(plan.Tree.Path, name)
		if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		if res := taskRequest(t, st, "POST", endpoint, in); res.Code != 409 {
			t.Fatal("旧确认误删", name, res.Body.String())
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "keep" {
			t.Fatal("未保留磁盘原件", name)
		}
		if name == ".gitignore" {
			fixtureGit(t, plan.Tree.Path, "restore", "--", name)
		} else if err = os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	fixtureGit(t, ws.Base.Root, "worktree", "lock", plan.Tree.Path)
	if res := taskRequest(t, st, "POST", endpoint, in); res.Code != 409 {
		t.Fatal("移除了锁定目录")
	}
	fixtureGit(t, ws.Base.Root, "worktree", "unlock", plan.Tree.Path)
	in.Token = treeApproval(t, st, p.ID, in).Token
	if res := taskRequest(t, st, "POST", endpoint, in); res.Code != 200 {
		t.Fatal(res.Body.String())
	}
	if _, err := os.Stat(plan.Tree.Path); !os.IsNotExist(err) {
		t.Fatal("工作树未移除")
	}
	if fixtureGit(t, ws.Base.Root, "rev-parse", "refs/heads/topic") != ws.Base.Head {
		t.Fatal("分支必须保留")
	}
}

// TestTreePortParallelReaders 接收 t（测试上下文），无返回值。模拟多个清单同时检查同一空闲端口，探针互相占用即失败。
func TestTreePortParallelReaders(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if !treePortFree(port) {
		t.Skip("临时端口在并行检查前已不可用")
	}
	// 统一放行以覆盖窗口同时刷新的情况。等待所有探针退出后再结束，避免干扰后续测试。
	const readers = 8
	start := make(chan struct{})
	results := make(chan bool, readers)
	for range readers {
		// 无参数及返回值。只观察一次本机端口，失败结果由测试线程汇总。
		go func() {
			<-start
			results <- treePortFree(port)
		}()
	}
	close(start)
	for range readers {
		if !<-results {
			t.Error("空闲端口被并发试绑误判为占用")
		}
	}
}

// TestTreeCheckoutAndPort 接收 t（测试上下文），无返回值。已有分支重复检出、监听端口冲突、跨目录覆盖或命令清单漂移未阻断时失败。
func TestTreeCheckoutAndPort(t *testing.T) {
	p, st, ws := treeFixture(t)
	fixtureGit(t, ws.Base.Root, "branch", "topic")
	in := treeRequest{workspaceAction: workspaceAction{Base: ws.Base, Action: "checkout", Start: "topic", Name: "topic", Directory: "existing", StartHead: ws.Base.Head}}
	plan := treeApproval(t, st, p.ID, in)
	in.Token = plan.Token
	if res := taskRequest(t, st, "POST", p.ID+"/git/worktrees", in); res.Code != 200 {
		t.Fatal(res.Body.String())
	}
	in.Directory = "duplicate"
	if res := taskRequest(t, st, "POST", p.ID+"/git/worktrees/preview", in); res.Code != 409 {
		t.Fatal("复用了已占用分支")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	c := treeCatalog{Rows: []treeRow{{taskTree: plan.Tree, Port: port}}}
	if c.checkPort(plan.Tree.Path, port) == nil {
		t.Fatal("忽略了外部监听")
	}
	if err = c.checkPort(ws.Base.Root, port); err == nil || !strings.Contains(err.Error(), "其他工作树") {
		t.Fatal("重复分配工作树端口")
	}
	meta, err := treeMeta(t.Context(), ws, plan.Tree)
	if err != nil {
		t.Fatal(err)
	}
	if err = saveTreePort(meta, port); err != nil {
		t.Fatal(err)
	}
	if value, err := readTreePort(meta); err != nil || value != port {
		t.Fatal("附属目录端口丢失", err)
	}
	if value, err := readTreePort(ws.Base.Common); err != nil || value != 0 {
		t.Fatal("主目录端口被改写", err)
	}
	if err = saveTreePort(meta, 0); err != nil {
		t.Fatal(err)
	}
	makefile := filepath.Join(plan.Tree.Path, "Makefile")
	if err = os.WriteFile(makefile, []byte("test:\n\ttrue\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run := treeRequest{workspaceAction: workspaceAction{Action: "run", Tree: plan.Tree, Base: ws.Base}, ScriptID: "make:test"}
	run.Token = treeApproval(t, st, p.ID, run).Token
	if err = os.WriteFile(makefile, []byte("test:\n\tfalse\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if res := taskRequest(t, st, "POST", p.ID+"/scripts/run", map[string]any{"worktree": run}); res.Code != 409 {
		t.Fatal("旧确认执行了变更后的命令", res.Body.String())
	}
}

// TestTreeRemovalMultipleRisks 接收 t（隔离仓库），无返回值。任务关联、未合并提交和本机恢复目录需要同时可见，不能只报告首项。
func TestTreeRemovalMultipleRisks(t *testing.T) {
	p, st, ws := treeFixture(t)
	target := filepath.Join(filepath.Dir(ws.Base.Root), "feature")
	fixtureGit(t, ws.Base.Root, "worktree", "add", "-b", "feature", target)
	fixtureGit(t, target, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-m", "unmerged")
	meta, err := workspacePath(t.Context(), target, "--absolute-git-dir")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.MkdirTemp(meta, recoveryPrefix); err != nil {
		t.Fatal(err)
	}
	if _, err = st.CreateTask(Task{ProjectID: p.ID, Title: "工作树关联", DevelopmentEdit: []string{"branch:feature"}}); err != nil {
		t.Fatal(err)
	}
	res := taskRequest(t, st, "GET", p.ID+"/git/worktrees", nil)
	var catalog treeCatalog
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &catalog) != nil || len(catalog.Rows) != 2 {
		t.Fatal(res.Body.String())
	}
	row := catalog.Rows[1]
	if len(row.Tasks) != 1 || !strings.Contains(row.Tasks[0], "工作树关联") {
		t.Fatal("没有投影任务关联", row)
	}
	for _, risk := range []string{"合入", "任务", "恢复副本"} {
		if !strings.Contains(strings.Join(row.Blockers, " "), risk) {
			t.Fatal("缺少风险", risk, row.Blockers)
		}
	}
}

// replaceFixtureDirectory 接收 t（测试上下文）及 path（临时目录绝对路径），无返回值。
// 保留旧目录以禁止文件号复用。子项原样移回新目录，确保只有父目录身份变化，任何移动失败都中止用例。
func replaceFixtureDirectory(t *testing.T, path string) {
	t.Helper()
	old := filepath.Join(t.TempDir(), "old")
	if err := os.Rename(path, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	items, err := os.ReadDir(old)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if err := os.Rename(filepath.Join(old, item.Name()), filepath.Join(path, item.Name())); err != nil {
			t.Fatal(err)
		}
	}
}

// TestTreeReplacedAtSamePath 接收 t（独立仓库），无返回值。路径、分支和提交未变时仍须重新批准端口操作。
// 使用清除端口避免依赖实际监听进程，旧批准被接受或新目录无法重新批准时失败。
func TestTreeReplacedAtSamePath(t *testing.T) {
	p, st, ws := treeFixture(t)
	dir := filepath.Join(filepath.Dir(ws.Base.Root), "secondary")
	fixtureGit(t, ws.Base.Root, "worktree", "add", "-b", "secondary", dir, ws.Base.Head)
	in := treeRequest{workspaceAction: workspaceAction{Action: "port", Base: ws.Base, Tree: taskTree{Path: dir, Branch: "secondary", Head: ws.Base.Head}}}
	in.Token = treeApproval(t, st, p.ID, in).Token
	replaceFixtureDirectory(t, dir)
	endpoint := p.ID + "/git/worktrees"
	if w := taskRequest(t, st, "POST", endpoint, in); w.Code != 409 {
		t.Fatal("目录替换后旧批准仍有效", w.Code, w.Body.String())
	}
	in.Token = ""
	in.Token = treeApproval(t, st, p.ID, in).Token
	if w := taskRequest(t, st, "POST", endpoint, in); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
