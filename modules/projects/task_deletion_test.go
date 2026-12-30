// 任务清理回归只使用独立项目库。事务故障、离线版本和归档均通过模块自己的接口模拟。
package projects

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"dashbord/modules/projects/domain/lifecycle"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// TestDeletionConflictClassification 接收 t（*testing.T，独立测试上下文），无返回值。
// 未装配部署能力仍必须拒绝整批清理。只有领域明确报告的冲突才允许宿主提示已保留本机内容，误判即失败。
func TestDeletionConflictClassification(t *testing.T) {
	adapter := &registeredProjectsAdapter{}
	unavailable := (&Module{}).checkProjectPurge(t.Context(), "offline")
	if unavailable == nil || adapter.IsDatasetBaselineConflictV1(unavailable) {
		t.Fatal("部署状态无法核实时允许清理或误报离线冲突")
	}
	// 文案相同的普通错误不能冒充领域判定，包装后的领域错误仍应识别。
	conflict := lifecycle.ErrDeletionConflict
	if adapter.IsDatasetBaselineConflictV1(errors.New(conflict.Error())) ||
		!adapter.IsDatasetBaselineConflictV1(fmt.Errorf("合入失败：%w", conflict)) {
		t.Fatal("清理冲突分类未按领域错误身份判断")
	}
}

// TestTaskDeletionAtomicity 接收 t（独立测试环境），无返回值。验证基线、正文与补登记在同一提交边界。
// 故意使基线写入静默失败，然后使出站失败。前者必须保留正文，后者必须允许启动补登。
func TestTaskDeletionAtomicity(t *testing.T) {
	ctx := t.Context()
	wb, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "清理回滚"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(Task{ProjectID: p.ID, Title: "不能误删"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.changeRecycle(ctx, "task", task.ID, removalVersion{p.ID, task.UpdatedAt}, ""); err != nil {
		t.Fatal(err)
	}
	v, err := s.readTaskRow(task.ID, true)
	if err != nil || v.life == nil {
		t.Fatal("回收版本丢失", err)
	}
	a := NewProjectsAdapter(s)
	before, err := a.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := a.ExportEntity(ctx, "task", task.ID, syncer.ExportOpts{})
	if err != nil || rec == nil {
		t.Fatal("缺少回收记录", err)
	}
	target := cleanupTarget{p.ID, "task", task.ID, v.life.Batch}
	scope, _, _, err := s.cleanupScope(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := syncer.CanonicalHash(scope)
	if err != nil {
		t.Fatal(err)
	}
	d := lifecycle.PlanDeletion{TaskNumbers: []int{task.Number}, Version: 1, Project: p.ID, Kind: "task", ID: task.ID, Revision: v.life.Revision, Batch: v.life.Batch, Hash: rec.Hash}
	report := cleanupSummary{scopeHash: hash, deletion: d}
	m := NewWithStore(s)
	ad := m.SyncAdapter().(*registeredProjectsAdapter)
	// 只替换提交阶段的空闲判断。接收请求上下文，始终返回空闲，无网络请求。
	ad.BindDatasetPeersV2(nil, nil, func(context.Context) bool { return true })
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	// 单独清空出站队列不代表远端确认。先验证缺失回执时清理被拒，再按真实导出版本建立确认状态。
	// 独立测试库没有并发同步，每行由内核单独提交。全部成功后才读取确认摘要并注入事务故障。
	if err = m.commitPlanCleanup(ctx, report); !errors.Is(err, lifecycle.ErrChanged) {
		t.Fatal("缺少确认仍接受清理", err)
	}
	for _, row := range before {
		if err = wb.UpsertSyncState(wbstore.SyncState{Module: SyncModProjects, EntityType: row.EntityType, EntityID: row.EntityID, BaseHash: row.Hash, BaseHLC: "1800000000000-00001-a"}); err != nil {
			t.Fatal(err)
		}
	}
	ledger, err := s.syncImpact(ctx, scope)
	if err != nil || ledger.Unconfirmed != 0 || ledger.Pending != 0 {
		t.Fatal("同步确认不完整", err, ledger)
	}
	report.owned, report.ledgerHash = scope, ledger.Digest
	if _, err = s.db.Exec("CREATE TRIGGER omit_proof BEFORE INSERT ON projects_plan_deletions BEGIN SELECT RAISE(IGNORE); END;"); err != nil {
		t.Fatal(err)
	}
	if err = m.commitPlanCleanup(ctx, report); err == nil {
		t.Fatal("未核对写入结果")
	}
	if _, err = s.readTaskRow(task.ID, true); err != nil {
		t.Fatal("基线失败仍删正文", err)
	}
	if _, err = s.db.Exec("DROP TRIGGER omit_proof"); err != nil {
		t.Fatal(err)
	}
	// 模拟内核拒绝登记。参数为模块、实体类型、原标识及墓碑标记，只返回故障，不写账本。
	wb.SetSyncHook(func(string, string, string, bool) error { return errors.New("登记中断") })
	if err = m.commitPlanCleanup(ctx, report); !errors.Is(err, errRemovalPending) {
		t.Fatal("未报告已提交", err)
	}
	// 清理事务已经提交，即使出站登记失败也应同时移除任务历史。临时库无并发写入，单条快照查询即可。
	var count int
	if err = s.db.QueryRow("SELECT COUNT(*) FROM projects_plan_activity WHERE task_id=?", task.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("永久清理遗留历史", err)
	}
	if _, err = ad.DatasetBaselinesV1(ctx); err == nil {
		t.Fatal("待办未登记即发布了基线")
	}
	wb.SetSyncHook(wb.SyncTables.RecordSyncChange)
	for range 2 {
		if err = s.RecoverRemovals(); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(pending) != 1 || pending[0].EntityType != "task" || pending[0].EntityID != task.ID || !pending[0].Deleted {
		t.Fatal("补登身份或数量错误", err)
	}
	if _, err = a.RestoreSnapshot(ctx, before, syncer.ApplyOpts{}); err == nil {
		t.Fatal("旧备份复活任务")
	}
	// 普通日志不携带额外实体。两类备份在新设备均恢复同一保护，重放旧正文不能绕过它。
	if rows, err := ad.ExportAll(ctx, syncer.ExportOpts{}); err != nil || len(rows) != 1 || rows[0].EntityType != "project" {
		t.Fatal("同步混入清理元数据", err)
	}
	for _, purpose := range []string{"full_backup", "module_snapshot"} {
		prepared, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := ad.ExportAll(prepared, syncer.ExportOpts{})
		if err != nil || len(rows) != 2 {
			t.Fatal("归档缺项", purpose, err)
		}
		_, other := openTestProjectsStore(t)
		copyAdapter := NewProjectsAdapter(other)
		if _, err = copyAdapter.RestoreSnapshot(ctx, rows, syncer.ApplyOpts{}); err != nil {
			t.Fatal(purpose, err)
		}
		if _, err = copyAdapter.ApplyRemote(ctx, *rec, nil, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		if old, err := copyAdapter.ExportEntity(ctx, "task", task.ID, syncer.ExportOpts{}); err != nil || old != nil {
			t.Fatal("旧正文复活", err)
		}
		if proof, err := copyAdapter.ExportEntity(ctx, taskDeletionKind, task.ID, syncer.ExportOpts{}); err != nil || proof == nil {
			t.Fatal("缺少保护", err)
		}
		next, err := other.CreateTask(Task{ProjectID: p.ID, Title: "清理后新任务"})
		if err != nil || next.Number <= task.Number {
			t.Fatal("恢复后复用了已经清理的任务号", purpose, next, err)
		}
	}
}
