package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/crypto"

	modprojects "dashbord/modules/projects"
)

// openGitAccountsTestStore 接收 t（测试上下文），返回独立临时主库，初始化失败时终止测试，退出时关闭。
func openGitAccountsTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	// 临时主库只带冻结版本。按旗舰注册顺序执行迁移，确保测试使用项目所有者的正式表结构。
	t.Cleanup(func() { _ = st.Close() })
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule("projects", (&modprojects.Module{}).Migrations()); err != nil {
		t.Fatal(err)
	}
	return st
}

// TestGitAccountsCRUDAndEncryption 使用 t（测试上下文）检查账号增删改、凭据隔离和项目解绑，无返回值，任一不符即失败。
func TestGitAccountsCRUDAndEncryption(t *testing.T) {
	st := openGitAccountsTestStore(t)

	// Invalid provider
	if _, err := st.CreateGitAccount(GitAccountInput{Name: "Bad", Provider: "bitbucket", BaseURL: "https://bitbucket.org"}); err == nil {
		t.Fatal("expected error for unsupported provider")
	}
	// Missing base_url for gitlab
	if _, err := st.CreateGitAccount(GitAccountInput{Name: "Corp", Provider: GitProviderGitLab}); err == nil {
		t.Fatal("expected error for missing gitlab base_url")
	}

	// Default base_url for github
	gh, err := st.CreateGitAccount(GitAccountInput{
		Name:            "Work GitHub",
		Provider:        GitProviderGitHub,
		Username:        "octocat",
		Token:           "ghp_secret_token_123",
		DefaultProtocol: "ssh",
		ViaProxy:        true,
	})
	if err != nil {
		t.Fatalf("CreateGitAccount github: %v", err)
	}
	if gh.BaseURL != "https://github.com" {
		t.Fatalf("BaseURL = %q, want https://github.com", gh.BaseURL)
	}
	if !gh.HasToken || gh.Token != "ghp_secret_token_123" || !gh.ViaProxy || gh.DefaultProtocol != "ssh" {
		t.Fatalf("unexpected github account: %+v", gh)
	}

	// Verify token_enc is actually encrypted in SQLite (never plaintext)
	var rawEnc string
	if err := st.db.QueryRow(`SELECT token_enc FROM git_accounts WHERE id=?`, gh.ID).Scan(&rawEnc); err != nil {
		t.Fatalf("select token_enc: %v", err)
	}
	if rawEnc == "" || rawEnc == "ghp_secret_token_123" {
		t.Fatalf("token_enc should be encrypted, got %q", rawEnc)
	}

	// Update keeping existing token
	upd, err := st.UpdateGitAccount(gh.ID, GitAccountInput{
		Name:            "Work GitHub Updated",
		Provider:        GitProviderGitHub,
		BaseURL:         "https://github.com/",
		DefaultProtocol: "https",
		ViaProxy:        false,
	})
	if err != nil {
		t.Fatalf("UpdateGitAccount: %v", err)
	}
	if upd.Token != "ghp_secret_token_123" || !upd.HasToken || upd.Username != "octocat" {
		t.Fatalf("expected token & username preserved, got %+v", upd)
	}
	if upd.BaseURL != "https://github.com" || upd.DefaultProtocol != "https" || upd.ViaProxy {
		t.Fatalf("unexpected updated fields: %+v", upd)
	}

	// 本机删除账号后，由项目所有者清除原有引用。
	ps := st.ProjectsStore()
	proj, err := ps.CreateProject(modprojects.Project{Name: "demo", Kind: modprojects.ProjectKindCode, GitAccountID: gh.ID})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if proj.GitAccountID != gh.ID {
		t.Fatalf("project.GitAccountID = %q, want %q", proj.GitAccountID, gh.ID)
	}

	// 绑定目录不改变账号关联，后续删除仍应命中。
	bound, err := ps.BindProjectLocal(proj.ID, "/tmp/demo", "binary", "go build ./...")
	if err != nil {
		t.Fatalf("BindProjectLocal: %v", err)
	}
	if bound.LocalDir != "/tmp/demo" || bound.BuildCommand != "go build ./..." {
		t.Fatalf("unexpected bound project: %+v", bound)
	}

	if err := st.DeleteGitAccount(gh.ID); err != nil {
		t.Fatalf("DeleteGitAccount: %v", err)
	}
	after, err := ps.GetProject(proj.ID)
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	if after.GitAccountID != "" {
		t.Fatalf("expected project git_account_id cleared on account delete, got %q", after.GitAccountID)
	}
}

// TestGitAccountDeleteOutboxFailure 接收 t（测试上下文），无返回值。出站失败被隐藏或跳过解绑时失败。
// 只在独立临时库注入故障。账号删除和项目解绑各自原子提交，两个出站登记均需报告失败。
func TestGitAccountDeleteOutboxFailure(t *testing.T) {
	st := openGitAccountsTestStore(t)
	account, err := st.CreateGitAccount(GitAccountInput{Name: "示例", Provider: GitProviderGitHub})
	if err != nil {
		t.Fatal(err)
	}
	projects := st.ProjectsStore()
	project, err := projects.CreateProject(modprojects.Project{Name: "示例", Kind: modprojects.ProjectKindCode, GitAccountID: account.ID})
	if err != nil {
		t.Fatal(err)
	}
	// 只阻断指定实体写出，业务表保持可写。测试库无并发同步任务，触发器随临时数据库销毁。
	_, err = st.db.Exec(`CREATE TRIGGER fail_account_outbox BEFORE INSERT ON sync_outbox
 WHEN NEW.entity_type IN ('git_account','project')
 BEGIN SELECT RAISE(ABORT,'injected outbox failure'); END`)
	if err != nil {
		t.Fatal(err)
	}
	err = st.DeleteGitAccount(account.ID)
	if err == nil || !strings.Contains(err.Error(), "账号删除同步登记失败") || !strings.Contains(err.Error(), "关联清理或同步登记失败") {
		t.Fatalf("缺少失败范围: %v", err)
	}
	if _, err := st.GetGitAccount(account.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("账号删除结果不符: %v", err)
	}
	after, err := projects.GetProject(project.ID)
	if err != nil || after.GitAccountID != "" {
		t.Fatalf("项目解绑未完成: %v", err)
	}
	// 模拟进程关闭后恢复。重新打开同一数据库和设备密钥，不能依赖原有回调或内存队列。
	if _, err := st.db.Exec("DROP TRIGGER fail_account_outbox"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(st.dbPath, st.cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	ps := reopened.ProjectsStore()
	for range 2 {
		if err := ps.RecoverAccountUnlinks(); err != nil {
			t.Fatal(err)
		}
		if err := reopened.RecoverGitAccountChanges(); err != nil {
			t.Fatal(err)
		}
	}
	// 初次创建各有一条出站。恢复只补一条墓碑和一次解绑，旧的创建记录不能用作成功回执。
	assertGitOutbox(t, reopened, SyncModPreferences, "git_account", account.ID, 2, true)
	assertGitOutbox(t, reopened, SyncModProjects, "project", project.ID, 2, false)
}

// assertGitOutbox 接收 t（测试上下文）、st（临时主库）、模块名、类型、标识、预期条数及末项删除标记。
// 无返回值，笔数、末项或对应脏状态不一致时失败。只读测试独占的内核账本。
func assertGitOutbox(t *testing.T, st *Store, module, kind, id string, want int, deleted bool) {
	t.Helper()
	rows, err := st.SyncTables.ListSyncOutbox(module)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	var last string
	var tombstone bool
	for _, r := range rows {
		if r.EntityType == kind && r.EntityID == id {
			count++
			last = r.HLC
			tombstone = r.Deleted
		}
	}
	state, err := st.SyncTables.GetSyncState(module, kind, id)
	if count != want || tombstone != deleted || err != nil || state == nil || !state.LocalDirty || state.LocalHLC != last || state.Deleted != deleted {
		t.Fatalf("%s 出站条数=%d 删除=%v，状态不匹配，err=%v", kind, count, tombstone, err)
	}
}

// TestGitAccountRecoveryAcknowledgement 使用 t（测试上下文）模拟出站成功后清理待办失败，无返回值。
// 恢复时必须复用已确认的账号变更，不能因清理错误增加新的逻辑时钟。
func TestGitAccountRecoveryAcknowledgement(t *testing.T) {
	st := openGitAccountsTestStore(t)
	if _, err := st.db.Exec(`CREATE TRIGGER fail_ack BEFORE DELETE ON app_settings
 WHEN OLD.key GLOB 'local.git_account_change.v1.*' BEGIN SELECT RAISE(ABORT,'ack failed'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateGitAccount(GitAccountInput{Name: "未确认", Provider: GitProviderGitHub}); err == nil {
		t.Fatal("遗漏确认失败")
	}
	accounts, err := st.ListGitAccounts()
	if err != nil || len(accounts) != 1 {
		t.Fatal("本机账号未提交", err)
	}
	if _, err := st.db.Exec("DROP TRIGGER fail_ack"); err != nil {
		t.Fatal(err)
	}
	if err := st.RecoverGitAccountChanges(); err != nil {
		t.Fatal(err)
	}
	assertGitOutbox(t, st, SyncModPreferences, "git_account", accounts[0].ID, 1, false)
}

// TestGitAccountRemoteRestoreCancelsNotice 以 t（测试上下文）验证订阅者缺席后远端恢复同一账号。
// 无返回值，迟到通知清理恢复引用、额外写出或丢失账号时失败。
func TestGitAccountRemoteRestoreCancelsNotice(t *testing.T) {
	st := openGitAccountsTestStore(t)
	a, err := st.CreateGitAccount(GitAccountInput{Name: "恢复", Provider: GitProviderGitHub})
	if err != nil {
		t.Fatal(err)
	}
	ps := st.ProjectsStore()
	p, err := ps.CreateProject(modprojects.Project{Name: "保留", Kind: modprojects.ProjectKindCode, GitAccountID: a.ID})
	if err != nil {
		t.Fatal(err)
	}
	// 测试库没有其他订阅操作，模拟本次启动未装配项目模块。
	st.pubMu.Lock()
	st.gitAccountRemovedV2 = nil
	st.pubMu.Unlock()
	if err = st.DeleteGitAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	if err = st.RecoverGitAccountChanges(); err != nil {
		t.Fatal(err)
	}
	if err = st.SyncUpsertGitAccount(*a, false); err != nil {
		t.Fatal(err)
	}
	ps = st.ProjectsStore()
	if err = st.RecoverGitAccountChanges(); err != nil {
		t.Fatal(err)
	}
	if got, err := ps.GetProject(p.ID); err != nil || got.GitAccountID != a.ID {
		t.Fatal("迟到的删除通知清除了恢复引用", err)
	}
	if _, err := st.GetGitAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	assertGitOutbox(t, st, SyncModPreferences, "git_account", a.ID, 2, true)
	assertGitOutbox(t, st, SyncModProjects, "project", p.ID, 1, false)
}
