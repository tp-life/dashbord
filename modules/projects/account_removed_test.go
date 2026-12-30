// 账号解绑使用模块独占的临时数据库注入失败，不依赖宿主或其他业务模块。
package projects

import (
	"errors"
	"testing"
	"time"

	"github.com/tp-life/workbench/moduletest"
	"github.com/tp-life/workbench/syncer"
)

// TestAccountUnlinkMigrationAndReplay 以 t（测试上下文）验证旧项目升级、解绑中断和远端恢复。
// 无返回值，迁移改写业务数据、重复通知影响新关联或待办未按版本失效时失败。
func TestAccountUnlinkMigrationAndReplay(t *testing.T) {
	migrations := (&Module{}).Migrations()
	wb, st := openProjectsAt(t, migrations[:4])
	p, err := st.CreateProject(Project{Name: "升级", Kind: ProjectKindCode, GitAccountID: "old"})
	if err != nil {
		t.Fatal(err)
	}
	if err = wb.MigrateModule("projects", migrations); err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetProject(p.ID); err != nil || got.GitAccountID != "old" {
		t.Fatal("升级改写关联", err)
	}
	// 删除通知在队列中等待时改动标题，旧关联仍应解绑。显式恢复同一账号则代表新的绑定。
	removed := time.Now().UTC()
	title := "改名后仍关联"
	if _, err = st.UpdateProjectMeta(p.ID, ProjectMeta{Name: &title}); err != nil {
		t.Fatal(err)
	}
	restored, err := st.CreateProject(Project{Name: "后来关联", GitAccountID: "old"})
	if err != nil {
		t.Fatal(err)
	}
	// 本测试单线程注入内核失败，业务提交后模拟仅项目同步链路中断。
	failed := errors.New("出站不可用")
	wb.SetSyncHook(func(string, string, string, bool) error { return failed })
	if err = st.GitAccountRemovedV2("notice", "old", removed); !errors.Is(err, failed) {
		t.Fatal("未返回登记失败", err)
	}
	if got, err := st.GetProject(restored.ID); err != nil || got.GitAccountID != "old" {
		t.Fatal("迟到通知影响新绑定", err)
	}
	row, err := st.GetProjectForSync(p.ID)
	if err != nil || row.GitAccountID != "" {
		t.Fatal("解绑未持久化", err)
	}
	row.GitAccountID = "old"
	if _, err := st.SyncUpsertProject(*row, false); err != nil {
		t.Fatal(err)
	}
	// 远端恢复覆盖旧解绑意图。保留故障钩子以检测任何错误的再次登记。
	if err = st.GitAccountRemovedV2("notice", "old", removed); err != nil {
		t.Fatal(err)
	}
	if err = st.RecoverAccountUnlinks(); err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetProject(p.ID); err != nil || got.GitAccountID != "old" {
		t.Fatal("重放删除了新引用", err)
	}
}

// TestStandaloneAccountUnlinkRollback 接收 t（测试上下文），无返回值。
// 独立版账号、关联和待办共用事务。待办写失败必须完整回滚，重试成功后只补登一次项目变更。
func TestStandaloneAccountUnlinkRollback(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	a, err := st.CreateGitAccount(GitAccountInput{Name: "本机", Provider: GitProviderGitHub})
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProject(Project{Name: "独立版", Kind: ProjectKindCode, GitAccountID: a.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.db.Exec(`CREATE TRIGGER reject_unlink BEFORE INSERT ON projects_pending_unlinks
 BEGIN SELECT RAISE(ABORT,'reject unlink'); END`); err != nil {
		t.Fatal(err)
	}
	if err = st.DeleteGitAccount(a.ID); err == nil {
		t.Fatal("未报告待办失败")
	}
	if _, err = st.GetGitAccount(a.ID); err != nil {
		t.Fatal("账号没有回滚", err)
	}
	if got, err := st.GetProject(p.ID); err != nil || got.GitAccountID != a.ID {
		t.Fatal("关联没有回滚", err)
	}
	if _, err = st.db.Exec("DROP TRIGGER reject_unlink"); err != nil {
		t.Fatal(err)
	}
	// 故障只影响内核调用，不影响本模块事务。重新构造仓储，排除内存状态带来的假成功。
	failed := errors.New("账本不可用")
	wb.SetSyncHook(func(string, string, string, bool) error { return failed })
	if err = st.DeleteGitAccount(a.ID); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	wb.SetSyncHook(nil)
	recovered := NewStore(wb)
	for range 2 {
		if err = recovered.RecoverAccountUnlinks(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = recovered.GetGitAccount(a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("独立账号仍存在", err)
	}
	if got, err := recovered.GetProject(p.ID); err != nil || got.GitAccountID != "" {
		t.Fatal("独立账号未解绑", err)
	}
	rows, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != 2 || rows[1].EntityID != p.ID || rows[1].Deleted {
		t.Fatal("未按原标识补登一次", err)
	}
}

// TestUnlinkFailurePausesOnlySync 接收 t（测试上下文），无返回值。无法登记时仍须能注册和读取本机项目。
// 若错误被解释成空快照，或恢复后自动跳过尚未处理的变更，测试失败。
func TestUnlinkFailurePausesOnlySync(t *testing.T) {
	app, h := moduletest.NewHost(t, "projects")
	wb := h.Store()
	m := New(wb)
	if err := wb.MigrateModule(m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	st := m.Store()
	p, err := st.CreateProject(Project{Name: "离线", GitAccountID: "example"})
	if err != nil {
		t.Fatal(err)
	}
	// 单线程替换本测试库的写入钩子，所有实体均返回临时故障，不改业务事务。
	failed := errors.New("账本不可用")
	wb.SetSyncHook(func(string, string, string, bool) error { return failed })
	if err = st.GitAccountRemovedV2("failed", "example", time.Now().UTC()); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if err = app.Register(m); err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetProject(p.ID); err != nil || got.GitAccountID != "" {
		t.Fatal("本机项目不可用", err)
	}
	a := m.SyncAdapter()
	if _, err := a.ExportAll(t.Context(), syncer.ExportOpts{}); err == nil {
		t.Fatal("错误导出空快照")
	}
	if _, err := a.RestoreSnapshot(t.Context(), nil, syncer.ApplyOpts{}); err == nil {
		t.Fatal("异常期间仍允许恢复")
	}
	wb.SetSyncHook(nil)
	if err := st.RecoverAccountUnlinks(); err != nil {
		t.Fatal(err)
	}
	rows, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != 2 {
		t.Fatal("启动失败后丢失待办", err)
	}
}

// TestAccountUnlinkReceipts 接收 t（*testing.T，独占项目库的测试上下文），无返回值。
// 依次模拟删除事件未落库、同批早先的待办被清除、部分登记后确认丢失。误报成功、部分提交或重复出站均失败。
func TestAccountUnlinkReceipts(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	var ids []string
	for _, name := range []string{"甲", "乙"} {
		project, err := st.CreateProject(Project{Name: name, GitAccountID: "shared"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, project.ID)
	}
	removed := time.Now().UTC()
	// 两种故障的 SQL 都返回成功。调用方必须回滚整批，重投同一事件才能重新领取全部项目。
	for _, trigger := range []string{
		`CREATE TRIGGER missing_receipt BEFORE INSERT ON projects_account_events
 BEGIN SELECT RAISE(IGNORE); END`,
		`CREATE TRIGGER missing_receipt AFTER INSERT ON projects_pending_unlinks
 BEGIN DELETE FROM projects_pending_unlinks WHERE project_id<>NEW.project_id; END`,
	} {
		if _, err := st.db.Exec(trigger); err != nil {
			t.Fatal(err)
		}
		if err := st.GitAccountRemovedV2("delivery", "shared", removed); err == nil {
			t.Fatal("缺少事务回执仍然确认删除")
		}
		for _, id := range ids {
			if p, err := st.GetProject(id); err != nil || p.GitAccountID != "shared" {
				t.Fatal("同批项目未完整回滚", err)
			}
		}
		if _, err := st.db.Exec("DROP TRIGGER missing_receipt"); err != nil {
			t.Fatal(err)
		}
	}
	// 仅拦截一个项目的确认。其出站已经存在，重投应复用原逻辑时钟，另一个项目不受影响。
	if _, err := st.db.Exec(`CREATE TRIGGER missing_ack BEFORE DELETE ON projects_pending_unlinks
 WHEN OLD.project_id=(SELECT MAX(id) FROM projects_items) BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if err := st.GitAccountRemovedV2("delivery", "shared", removed); err == nil {
		t.Fatal("遗漏解绑确认失败")
	}
	var count int
	if err := st.db.QueryRow("SELECT COUNT(*) FROM projects_pending_unlinks").Scan(&count); err != nil || count != 1 {
		t.Fatal("未保留唯一失败项", count, err)
	}
	if _, err := st.db.Exec("DROP TRIGGER missing_ack"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := st.GitAccountRemovedV2("delivery", "shared", removed); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.db.QueryRow("SELECT COUNT(*) FROM projects_pending_unlinks").Scan(&count); err != nil || count != 0 {
		t.Fatal("重投后仍有未确认项", count, err)
	}
	rows, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != 4 {
		t.Fatal("两次创建和两次解绑应各登记一次", len(rows), err)
	}
	updates := make(map[string]int)
	for _, row := range rows[2:] {
		if row.EntityType != "project" || row.Deleted {
			t.Fatal("解绑应登记为项目更新")
		}
		updates[row.EntityID]++
	}
	for _, id := range ids {
		if p, err := st.GetProject(id); err != nil || p.GitAccountID != "" {
			t.Fatal("重试后仍有关联", err)
		}
		if updates[id] != 1 {
			t.Fatal("解绑出站缺失或重复", id)
		}
	}
}
