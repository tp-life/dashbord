// 中断测试仅使用项目独立仓储和本地能力替身。模拟项目事务提交后部署失败、重建适配器以及用户重新核对副本。
package projects

import (
	"context"
	"errors"
	"testing"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// unavailableOwner 模拟能导出空分区、但提交时已不可用的所有者，不读取其他模块的数据或类型。
type unavailableOwner struct {
	DeploymentSyncV1
	afterCommit func()
}

// ExportAll 接收上下文和导出策略，无实例时返回空集合与 nil，不访问外部服务。
func (unavailableOwner) ExportAll(context.Context, syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	return nil, nil
}

// RestoreCheckedV1 接收上下文、记录、授权和已保护的版本，返回零条提交及模拟的所有者故障。
func (o unavailableOwner) RestoreCheckedV1(context.Context, []syncer.ChangeRecord, syncer.ApplyOpts, map[string]string) (int, error) {
	if o.afterCommit != nil {
		o.afterCommit()
	}
	return 0, errors.New("模拟部署事务失败")
}

// TestRestoreCheckpointRecovery 用 t（*testing.T）管理隔离库，无返回值。升级、中断暂停、恢复原件和出站补登记任一失败即终止。
func TestRestoreCheckpointRecovery(t *testing.T) {
	migrations := (&Module{}).Migrations()
	wb, st := openProjectsAt(t, migrations[:8])
	p, err := st.CreateProject(Project{Name: "旧库原件"})
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule(SyncModProjects, migrations); err != nil {
		t.Fatal(err)
	}
	st.SetHooks(StoreHooks{DeploymentSync: unavailableOwner{}})
	a := NewProjectsAdapter(st)
	ctx := t.Context()
	opts := syncer.ExportOpts{IncludeCredentials: true}
	original, err := a.ExportAll(ctx, opts)
	if err != nil || len(original) != 1 {
		t.Fatal("保护记录不完整", err)
	}
	row, err := st.GetProjectForSync(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.Name = "未完成的恢复"
	changed, err := encodeProjectRecord("project", p.ID, toProjectPayload(*row, false))
	if err != nil {
		t.Fatal(err)
	}
	// prepare 用 a（适配器）和 id（新副本编号）、remote（是否将重设账本）绑定本机内容，返回授权上下文。任何读取或绑定失败终止。
	prepare := func(a *ProjectsAdapter, id string, remote bool) context.Context {
		t.Helper()
		op := a.WithRestorePolicyV1(ctx, false)
		current, err := a.ExportAll(op, opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.BindRestoreGuardV1(op, current); err != nil {
			t.Fatal(err)
		}
		// read 接收补偿上下文，返回本次模拟保存的原件与空错误，独立于后续数据库内容。
		read := func(context.Context) ([]syncer.ChangeRecord, error) { return current, nil }
		var beforeReset func(context.Context) error
		if remote {
			// 接收请求上下文，模拟内核清理前的队列读取成功，仅返回取消错误。
			beforeReset = func(ctx context.Context) error { return ctx.Err() }
		}
		if err := a.ArmRestoreV1(op, id, true, read, beforeReset); err != nil {
			t.Fatal(err)
		}
		return op
	}
	op := prepare(a, "original", true)
	broken := []syncer.ChangeRecord{changed, {EntityType: "deployment", EntityID: "d", Payload: []byte("{}")}}
	if res, err := a.RestoreSnapshot(op, broken, syncer.ApplyOpts{}); err == nil || res.Restored != 0 {
		t.Fatal("未报告部署故障或未补偿项目", res, err)
	}
	if got, err := st.GetProject(p.ID); err != nil || got.Name != p.Name {
		t.Fatal("项目更新未从原件补偿", err)
	}
	if err := a.FinishRestoreV1(op, false); err == nil {
		t.Fatal("未完成的恢复被解除暂停")
	}
	// 更换适配器与仓储，证明暂停来自持久记录。只在重新确认的恢复上下文中允许导出保护副本。
	reopened := NewStore(wb)
	reopened.SetHooks(StoreHooks{DeploymentSync: unavailableOwner{}})
	b := NewProjectsAdapter(reopened)
	if id, current, err := b.PendingRestoreV1(ctx); err != nil || id != "original" || current != id {
		t.Fatal("中断现场丢失", err)
	}
	if _, err := b.ExportAll(ctx, opts); err == nil {
		t.Fatal("未完成恢复仍然导出")
	}
	if res, err := b.ApplyRemote(ctx, changed, nil, syncer.ApplyOpts{}); err != nil || !res.Deferred {
		t.Fatal("未暂停合入", err)
	}
	// 回调无参数和返回值。先确认协作式写入被拦截，再模拟不认识文件锁的旧客户端。
	// 上一个事务已经提交，直接在本模块表上执行独立单句更新，验证条件补偿仍能识别外部更改。
	reopened.SetHooks(StoreHooks{DeploymentSync: unavailableOwner{afterCommit: func() {
		if _, err := reopened.UpdateProject(p.ID, Project{Name: "不得覆盖"}); !errors.Is(err, errProjectRestoring) {
			t.Fatal("旧恢复入口未阻止并行编辑", err)
		}
		if _, err := reopened.db.Exec("UPDATE projects_items SET name=? WHERE id=?", "部署等待期间的新编辑", p.ID); err != nil {
			t.Fatal(err)
		}
	}}})
	conflict := prepare(b, "conflict", true)
	if res, err := b.RestoreSnapshot(conflict, broken, syncer.ApplyOpts{}); err == nil || res.Restored != 1 {
		t.Fatal("版本变化后仍然自动补偿", err)
	}
	if got, err := reopened.GetProject(p.ID); err != nil || got.Name != "部署等待期间的新编辑" {
		t.Fatal("后续编辑被覆盖", err)
	}
	if _, err := b.ExportEntity(ctx, "project", p.ID, opts); err == nil {
		t.Fatal("中断期间仍然能导出单条项目")
	}
	retry := prepare(b, "second", false)
	if _, err := b.RestoreSnapshot(retry, original, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if id, current, err := b.PendingRestoreV1(ctx); err != nil || id != "original" || current != "second" {
		t.Fatal("重试替换了原始现场", err)
	}
	if err := b.FinishRestoreV1(retry, true); err != nil {
		t.Fatal(err)
	}
	if id, current, err := b.PendingRestoreV1(ctx); err != nil || id != "" || current != "" {
		t.Fatal("恢复成功后仍被暂停", err)
	}
	if got, err := reopened.GetProject(p.ID); err != nil || got.Name != p.Name {
		t.Fatal("未还原项目", err)
	}
	if rows, err := b.ExportAll(ctx, opts); err != nil || len(rows) != 1 {
		t.Fatal("未恢复导出", err)
	}
	// 宿主明确回滚时仍须保持业务暂停。原账本未变，用户选择本机副本后可完成核对。
	aborted := prepare(b, "aborted", true)
	if _, err := b.RestoreSnapshot(aborted, original, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if err := b.RestoreLedgerRolledBackV1(aborted); err != nil {
		t.Fatal(err)
	}
	if err := b.FinishRestoreV1(aborted, false); err == nil {
		t.Fatal("已回滚的请求仍可报告成功")
	}
	if id, _, err := b.PendingRestoreV1(ctx); err != nil || id != "aborted" {
		t.Fatal("回滚回执过早清除了业务暂停", err)
	}
	back := prepare(b, "back", false)
	if _, err := b.RestoreSnapshot(back, original, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if err := b.FinishRestoreV1(back, true); err != nil {
		t.Fatal("明确回滚后应能恢复本机现场", err)
	}
	// 模拟宿主提交账本、未取得回执时中断。本机正文仍能恢复，但不得据此确认远端游标。
	remote := prepare(b, "remote", true)
	if _, err := b.RestoreSnapshot(remote, original, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	// 第二次事务的回滚只能证明本次无写入，不能撤掉第一次的未知状态。
	again := prepare(b, "again", true)
	if _, err := b.RestoreSnapshot(again, original, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if err := b.RestoreLedgerRolledBackV1(again); err == nil {
		t.Fatal("本次回滚错误地确认了旧账本")
	}
	offline := prepare(b, "offline", false)
	if _, err := b.RestoreSnapshot(offline, original, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if err := b.FinishRestoreV1(offline, true); err == nil {
		t.Fatal("本机副本意外确认了未知的远端账本")
	}
	if err := b.FinishRestoreV1(remote, false); err == nil {
		t.Fatal("旧回执解除了后续尝试的暂停")
	}
	final := prepare(b, "verified", true)
	if _, err := b.RestoreSnapshot(final, original, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if err := b.FinishRestoreV1(final, false); err != nil {
		t.Fatal(err)
	}
}

// TestProjectRestoreWrites 用 t（*testing.T）管理两个独立数据库，无返回值。以显式调用顺序模拟事务间隙，
// 任一仓储越过恢复写入、编辑未完成仍可恢复、误伤其他库或重复释放解除下一次保护均使测试失败。
func TestProjectRestoreWrites(t *testing.T) {
	migrations := (&Module{}).Migrations()
	wb, st := openProjectsAt(t, migrations)
	_, independent := openProjectsAt(t, migrations)
	other := NewStore(wb)
	// 打开同一临时主库的另一连接池。迁移已经提交，查询库名无需事务，也不会占用后续写入需要的连接。
	var path string
	if err := wb.DB().QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	second, err := wbstore.Open(path, wb.Cipher())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	peer := NewStore(second)
	a := NewProjectsAdapter(st)
	b := NewProjectsAdapter(other)
	ctx := t.Context()
	op := a.WithRestorePolicyV1(ctx, false)
	if err := a.BindRestoreGuardV1(op, nil); err != nil {
		t.Fatal(err)
	}
	// read 接收恢复上下文，返回已核对的空库与取消错误。本例不触发跨所有者补偿。
	read := func(ctx context.Context) ([]syncer.ChangeRecord, error) { return nil, ctx.Err() }
	if err := a.ArmRestoreV1(op, "write-check", true, read, nil); err != nil {
		t.Fatal(err)
	}
	if err := other.beginProjectWrite(); err != nil {
		t.Fatal(err)
	}
	if release, err := a.BeginRestoreWriteV1(op); err == nil {
		release()
		t.Fatal("普通编辑尚未返回就进入恢复")
	}
	// 普通写入可跨连接池共存。退出同池写入后，另一池的未完成登记仍须阻止恢复、清理和冲突决议。
	if err := peer.beginProjectWrite(); err != nil {
		t.Fatal(err)
	}
	other.endProjectWrite()
	if release, err := a.BeginRestoreWriteV1(op); err == nil {
		release()
		t.Fatal("另一连接池的编辑尚未结束就进入恢复")
	}
	if err := st.beginCleanupWrite(); !errors.Is(err, errProjectCleaning) {
		t.Fatal("永久清理越过另一池写入", err)
	}
	peer.endProjectWrite()
	release, err := a.BeginRestoreWriteV1(op)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := independent.CreateProject(Project{Name: "独立库"}); err != nil {
		t.Fatal("独立库被占用", err)
	}
	if _, err := other.CreateProject(Project{Name: "并发覆盖"}); !errors.Is(err, errProjectRestoring) {
		t.Fatal("同库项目编辑越过保护", err)
	}
	if _, err := other.CreateTask(Task{}); !errors.Is(err, errProjectRestoring) {
		t.Fatal("同库任务编辑越过保护", err)
	}
	if _, err := b.RestoreSnapshot(ctx, nil, syncer.ApplyOpts{}); !errors.Is(err, errProjectRestoring) {
		t.Fatal("另一个适配器越过保护", err)
	}
	if res, err := b.ApplyRemote(ctx, syncer.ChangeRecord{}, nil, syncer.ApplyOpts{}); err != nil || !res.Deferred {
		t.Fatal("并发合入未保留远端进度", err)
	}
	if _, err := a.RestoreSnapshot(op, nil, syncer.ApplyOpts{}); err != nil {
		t.Fatal("当前恢复不能提交", err)
	}
	// 业务提交已经返回，账本还没确认。独占保护必须继续生效，普通仓储方法不能写入。
	if err := peer.beginProjectWrite(); !errors.Is(err, errProjectRestoring) {
		t.Fatal("跨池写入越过账本确认", err)
	}
	if _, err := other.CreateMilestone(Milestone{}); !errors.Is(err, errProjectRestoring) {
		t.Fatal("账本确认前保护失效", err)
	}
	if err := a.FinishRestoreV1(op, true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RestoreSnapshot(op, nil, syncer.ApplyOpts{}); !errors.Is(err, errRestorePending) {
		t.Fatal("同一份授权重复交付了正文", err)
	}
	release()
	// 另起一次确认，在写入还未归还份额时提前关闭，模拟请求取消。关闭后的旧身份不能重入，也不能提前放行另一池。
	next := a.WithRestorePolicyV1(ctx, false)
	if err := a.BindRestoreGuardV1(next, nil); err != nil {
		t.Fatal(err)
	}
	if err := a.ArmRestoreV1(next, "close-check", true, read, nil); err != nil {
		t.Fatal(err)
	}
	closeNext, err := a.BeginRestoreWriteV1(next)
	if err != nil {
		t.Fatal(err)
	}
	defer closeNext()
	session := next.Value(projectRestorePolicy{a}).(*restoreSession)
	if err := st.enterProjectWrite(next, session, true); err != nil {
		t.Fatal(err)
	}
	closeNext()
	if err := st.enterProjectWrite(next, session, true); !errors.Is(err, errRestorePending) {
		t.Fatal("已关闭的恢复仍可重入", err)
	}
	if err := peer.beginProjectWrite(); !errors.Is(err, errProjectRestoring) {
		t.Fatal("提前关闭放行了另一连接池", err)
	}
	st.endProjectWrite()
	if err := peer.beginCleanupWrite(); err != nil {
		t.Fatal("最后一次退出未释放跨池占用", err)
	}
	peer.endProjectWrite()
	if err := other.beginProjectWrite(); err != nil {
		t.Fatal(err)
	}
	defer other.endProjectWrite()
	release()
	if unlock, err := a.BeginRestoreWriteV1(op); err == nil {
		unlock()
		t.Fatal("旧释放函数清除了后续编辑")
	}
}
