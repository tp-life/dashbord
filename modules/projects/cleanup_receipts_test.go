// 永久清理的逐项故障回归。只操作独立项目库与内核公开账本，模拟同一批次在不同位置中断。
// 本机待办不参与同步和备份，登记完成前不得对外发布部分清理结果。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"dashbord/modules/projects/domain/lifecycle"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// TestCleanupReceiptRecovery 接收 t（*testing.T，临时库及断言上下文），无返回值。
// 通过真实回收、清理和启动补登记路径核对两条任务解绑与一条里程碑墓碑。漏发、重复或提前放行均失败。
func TestCleanupReceiptRecovery(t *testing.T) {
	ctx := t.Context()
	wb, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "清理登记"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.CreateMilestone(Milestone{ProjectID: p.ID, Title: "阶段"})
	if err != nil {
		t.Fatal(err)
	}
	var tasks []string
	for _, title := range []string{"待补登", "回执丢失"} {
		task, err := s.CreateTask(Task{ProjectID: p.ID, MilestoneID: m.ID, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, task.ID)
	}
	if err := s.changeRecycle(ctx, "milestone", m.ID, removalVersion{p.ID, m.UpdatedAt}, ""); err != nil {
		t.Fatal(err)
	}
	row, err := s.milestoneRow(m.ID, true)
	if err != nil || row.life == nil {
		t.Fatal("缺少回收批次", err)
	}
	// 按本机真实导出生成设备声明。独占的临时库没有后台同步，完成所有单行登记后才允许预检。
	mod := NewWithStore(s)
	adapter := mod.SyncAdapter().(*registeredProjectsAdapter)
	records, err := adapter.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if err := wb.UpsertSyncState(wbstore.SyncState{Module: SyncModProjects, EntityType: r.EntityType,
			EntityID: r.EntityID, BaseHash: r.Hash, BaseHLC: "1800000000000-00001-a"}); err != nil {
			t.Fatal(err)
		}
	}
	body, err := adapter.receiptBody(ctx, records)
	if err != nil {
		t.Fatal(err)
	}
	// inspect 接收请求上下文，返回已确认的设备声明和取消错误。idle 在预览结束后标记进入提交窗口。
	committing := false
	adapter.BindDatasetPeersV2(nil, func(ctx context.Context) ([][]byte, int, int, error) {
		return [][]byte{body}, 0, 0, ctx.Err()
	}, func(ctx context.Context) bool {
		committing = true
		return ctx.Err() == nil
	})
	target := cleanupTarget{p.ID, "milestone", m.ID, row.life.Batch}
	report, err := mod.checkedCleanup((&http.Request{}).WithContext(ctx), target)
	if err != nil || report.Confirmation == "" || report.Detach != 2 {
		t.Fatal("清理范围无法确认", report.Blockers, err)
	}
	// 插入一次相同内容的快照恢复。旧清理报告即使账本未变，也不能进入设备空闲检查或写事务。
	s.restoreEpoch.Add(1)
	if err := mod.commitPlanCleanup(ctx, report); !errors.Is(err, lifecycle.ErrChanged) || committing {
		t.Fatal("恢复前的清理确认仍能提交", err)
	}
	report, err = mod.checkedCleanup((&http.Request{}).WithContext(ctx), target)
	if err != nil || report.Confirmation == "" {
		t.Fatal("恢复后无法重新核对清理范围", err)
	}
	// 只在提交时拒绝提供完整索引。回调接收查询上下文和摘要开关，预检返回空列表，提交返回明确错误。
	s.hooks.OpenConflictsV1 = func(context.Context, bool) ([]wbstore.SyncConflict, error) {
		if committing {
			return nil, errConflictIndexIncomplete
		}
		return nil, nil
	}
	path := p.ID + "/recycle/cleanup"
	input := map[string]string{"kind": target.kind, "id": target.id, "batch": target.batch, "confirmation": report.Confirmation}
	w := taskRequest(t, s, http.MethodPost, path, input)
	if !committing || w.Code != http.StatusConflict || !json.Valid(w.Body.Bytes()) {
		t.Fatal("拒绝提交后追加了清理成功响应", w.Code, w.Body.String())
	}
	s.hooks.OpenConflictsV1 = nil

	// AFTER 触发器在最后一个序号已返回后移除前面的任务待办。必须回滚整批，不能只检查最后一项。
	// 故障注入只修改本测试库的项目表，每次操作都在请求之间执行，无并发连接写入。
	if _, err := s.db.Exec(`CREATE TRIGGER lose_task_receipt AFTER INSERT ON projects_pending_removals
 WHEN NEW.entity_type='milestone' BEGIN
 DELETE FROM projects_pending_removals WHERE seq=(SELECT min(seq) FROM projects_pending_removals WHERE entity_type='task');
 END`); err != nil {
		t.Fatal(err)
	}
	if err := mod.commitPlanCleanup(ctx, report); err == nil || errors.Is(err, errRemovalPending) {
		t.Fatal("待办缺失时仍提交了清理", err)
	}
	for _, id := range tasks {
		task, err := s.readTaskRow(id, true)
		if err != nil || task.MilestoneID != m.ID {
			t.Fatal("事务回滚未保留任务关联", err)
		}
	}
	if proofs, err := adapter.DatasetBaselinesV1(ctx); err != nil || len(proofs) != 0 {
		t.Fatal("回滚遗留基线或待办", err)
	}
	if _, err := s.db.Exec("DROP TRIGGER lose_task_receipt"); err != nil {
		t.Fatal(err)
	}

	// 第一条任务在登记前失败，第二条已进账本但回执丢失，里程碑登记成功但本机待办清除被忽略。
	// 回调接收模块、类型、稳定标识和删除标记，返回注入错误或内核实际登记结果。
	if _, err := s.db.Exec(`CREATE TRIGGER keep_milestone_receipt BEFORE DELETE ON projects_pending_removals
 WHEN OLD.entity_type='milestone' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	wb.SetSyncHook(func(module, kind, id string, deleted bool) error {
		if kind == "task" && id == tasks[0] {
			return errors.New("登记前中断")
		}
		if err := wb.SyncTables.RecordSyncChange(module, kind, id, deleted); err != nil {
			return err
		}
		if kind == "task" && id == tasks[1] {
			return errors.New("登记后回执丢失")
		}
		return nil
	})
	w = taskRequest(t, s, http.MethodPost, path, input)
	var result struct {
		OK      bool   `json:"ok"`
		Warning string `json:"warning"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || !result.OK || result.Warning != errRemovalPending.Error() {
		t.Fatal("未区分已提交与登记未完成", w.Code, w.Body.String())
	}
	if rows, err := wb.ListSyncOutbox(SyncModProjects); err != nil || len(rows) != 2 {
		t.Fatal("部分失败阻塞了其余登记", err, rows)
	}
	if _, err := adapter.DatasetBaselinesV1(ctx); err == nil {
		t.Fatal("提前发布删除基线")
	}
	wb.SetSyncHook(wb.SyncTables.RecordSyncChange)
	restarted := NewStore(wb)
	if err := restarted.RecoverRemovals(); err == nil {
		t.Fatal("清除待办被忽略时仍报告补登记完成")
	}
	if _, err := adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, "full_backup"); err == nil {
		t.Fatal("登记未完成时放行整机备份")
	}
	if _, err := s.db.Exec("DROP TRIGGER keep_milestone_receipt"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := restarted.RecoverRemovals(); err != nil {
			t.Fatal(err)
		}
	}
	// 不依赖随机标识排序。逐项消费预期集合，确保补登没有创建重复回执或误发任务墓碑。
	want := map[[2]string]bool{{"task", tasks[0]}: false, {"task", tasks[1]}: false, {"milestone", m.ID}: true}
	rows, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != len(want) {
		t.Fatal("补登数量异常", err, rows)
	}
	for _, r := range rows {
		key := [2]string{r.EntityType, r.EntityID}
		if deleted, ok := want[key]; !ok || deleted != r.Deleted {
			t.Fatal("重复或错误的清理登记", r)
		}
		delete(want, key)
	}
	if proofs, err := adapter.DatasetBaselinesV1(ctx); err != nil || len(proofs) != 1 {
		t.Fatal("补登记后未恢复基线交换", err)
	}
}
