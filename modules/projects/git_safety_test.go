// 本文件在临时仓库验证项目刷新与提交扫描，不使用设备上的 Git 身份、账号或网络。
package projects

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/tp-life/workbench/syncer"
)

// fixtureGit 在 dir（string 临时目录）运行 args（...string Git 参数）。
// t（*testing.T）管理取消和失败，返回去除换行的标准输出，命令失败时终止测试。
func fixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := runGit(t.Context(), dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// newFixtureRepo 用 t（*testing.T）隔离 Git 配置，返回临时仓库路径（string）。
// 缺少 Git 或初始化失败时终止测试，避免向真实仓库写入。
func newFixtureRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	// Git 按临时目录自行定位仓库。宿主可能从提交钩子继承外部索引，空字符串仍会被 Git 解释为覆盖。
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	fixtureGit(t, dir, "init", "-b", "main")
	fixtureGit(t, dir, "config", "user.name", "fixture")
	fixtureGit(t, dir, "config", "user.email", "fixture@example.invalid")
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "initial")
	return dir
}

// TestRemoteIdentityRefresh 检查 Git 地址替换、本机文件及重复刷新。
// 参数 t（*testing.T）管理独立数据库，无返回值，发现敏感内容或重复出站时失败。
func TestRemoteIdentityRefresh(t *testing.T) {
	dir := newFixtureRepo(t)
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "demo", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "config", "url.https://fake:fixture-secret@github.com/.insteadOf", "alias:")
	fixtureGit(t, dir, "remote", "add", "origin", "alias:org/demo.git?auth=fixture-secret#fragment")
	m := NewWithStore(st)
	for _, tc := range []struct{ raw, remote, repo string }{
		{"alias:org/demo.git?auth=fixture-secret#fragment", "https://github.com/org/demo.git", "org/demo"},
		{"file:///private/fixture-secret/demo.git", "", "org/demo"},
		{"/private/fixture-secret/demo.git", "", "org/demo"},
	} {
		fixtureGit(t, dir, "remote", "set-url", "origin", tc.raw)
		if snap := m.Refresh(t.Context(), p); !snap.IsRepo || snap.Error != "" {
			t.Fatal("临时仓库刷新失败")
		}
		// 单条只读查询检查真实落盘值，避免读取侧的过滤掩盖写入泄露。临时库无并发写入。
		var remote, repo, cache string
		if err := st.db.QueryRow("SELECT repo_remote, github_repo, git_cache_json FROM projects_items WHERE id=?", p.ID).Scan(&remote, &repo, &cache); err != nil {
			t.Fatal(err)
		}
		if remote != tc.remote || repo != tc.repo || strings.Contains(cache, "fixture-secret") {
			t.Error("项目或缓存未保留安全的仓库身份")
		}
		if err := wb.ClearOutbox(SyncModProjects); err != nil {
			t.Fatal(err)
		}
		m.Refresh(t.Context(), p)
		if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
			t.Fatalf("重复刷新产生出站变更，数量 %d，错误 %v", n, err)
		}
	}
}

// TestLegacyRemoteIsolation 验证旧主库和旧快照的地址不会经详情、同步或备份再次传出。
// 参数 t（*testing.T）控制临时库，无返回值，数据库异常或任一凭据模式漏出原值时失败。
func TestLegacyRemoteIsolation(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	const raw = "https://fixture-secret@github.com/org/demo.git?token=fixture-secret"
	const safe = "https://github.com/org/demo.git"
	// 单连接夹具直接模拟旧版落盘，单次更新无需锁或额外事务。
	if _, err := st.db.Exec("UPDATE projects_items SET repo_remote=?, github_repo=? WHERE id=?", raw, "org/demo.git?token=fixture-secret", p.ID); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetProject(p.ID)
	if err != nil || got.RepoRemote != safe || got.GithubRepo != "org/demo" {
		t.Error("旧记录详情未脱敏")
	}
	a := NewProjectsAdapter(st)
	for _, creds := range []bool{false, true} {
		rec, err := a.ExportEntity(t.Context(), "project", p.ID, syncer.ExportOpts{IncludeCredentials: creds})
		if err != nil || rec == nil || bytes.Contains(rec.Payload, []byte("fixture-secret")) || !bytes.Contains(rec.Payload, []byte(safe)) {
			t.Error("旧记录导出未脱敏")
		}
	}
	if _, err := st.SyncUpsertProject(ProjectSyncRow{ID: p.ID, Name: "demo", RepoRemote: raw}, true); err != nil {
		t.Fatal(err)
	}
	var remote string
	if err := st.db.QueryRow("SELECT repo_remote FROM projects_items WHERE id=?", p.ID).Scan(&remote); err != nil || remote != safe {
		t.Error("旧版远端载荷写入了认证信息")
	}
}

// TestCommitScanDoesNotCompleteTask 验证切换分支、重扫和显式引用仅产生本机缓存。
// 参数 t（*testing.T）控制夹具，无返回值，任务被误关、误关联或产生出站时失败。
func TestCommitScanDoesNotCompleteTask(t *testing.T) {
	dir := newFixtureRepo(t)
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "demo", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "测试", Status: TaskDoing})
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	base := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "checkout", "-b", "topic")
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "fixes #1，关闭 #1")
	legacy := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "closes task:1，fixes task:1")
	head := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "checkout", "main")
	fixtureGit(t, dir, "checkout", "topic")
	m.linkCommits(t.Context(), p, base, legacy, dir)
	m.linkCommits(t.Context(), p, base, head, dir)
	m.linkCommits(t.Context(), p, base, head, dir)
	got, err := st.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != TaskDoing || got.DoneAt != nil || got.ClosedByCommit != "" || !got.UpdatedAt.Equal(task.UpdatedAt) {
		t.Error("历史提交改变了任务状态或更新时间")
	}
	if len(got.Commits) != 1 || got.Commits[0].SHA != head || got.Commits[0].Closes {
		t.Error("应只缓存显式引用一次")
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatalf("扫描不应产生出站变更，数量 %d，错误 %v", n, err)
	}
}

// TestGitDiagnosticPrivacy 用 t（*testing.T）模拟地址跨块、进度回车和无换行的末尾错误。
// 无返回值，泄漏凭据、本机文件地址或吞掉普通诊断时失败。
func TestGitDiagnosticPrivacy(t *testing.T) {
	if got := gitDiagnostic("fatal: 'https://user:abc'fixture-secret@host/repo'"); got != "fatal: 'https://host/repo'" {
		t.Fatal("认证信息中的单引号导致脱敏中断")
	}
	task := &CloneTask{secrets: []string{"fixture-token"}}
	w := &cloneDiagnostics{task: task}
	for _, part := range []string{"fatal: htt", "ps://fixture-secret", "@host/team/repo.git?auth=fixture-secret\r", "file:///private/fixture-secret\n", "fixture-", "token failed"} {
		if _, err := w.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}
	w.flush()
	out, _, _ := task.output(0)
	if strings.Contains(out, "fixture-") || !strings.Contains(out, "https://host/team/repo.git") || !strings.Contains(out, "failed") {
		t.Fatal("跨块诊断未正确脱敏或丢失末尾错误")
	}
}
