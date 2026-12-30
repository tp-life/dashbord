// 组清理回归使用两套隔离项目库，设备回执只传递真实导出的便携摘要，不访问对象存储或其他业务模块。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// TestGroupCleanupReceiptAndReplay 接收 t（*testing.T），无返回值，检查旧端阻塞、故障补登、远端解绑和旧备份保护。
// 任一条件不符立即终止，防止后续清理掩盖首个错误。模拟设备顺序运行，互相独立。
func TestGroupCleanupReceiptAndReplay(t *testing.T) {
	ctx := t.Context()
	wb, s := openTestProjectsStore(t)
	otherWB, other := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "保留的成员"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.changeGroup(ctx, groupCommand{Action: "create", Name: "临时项目组"})
	if err != nil {
		t.Fatal(err)
	}
	cat, err := s.groupCatalog(ctx)
	if err != nil || len(cat.Members) != 1 || len(cat.Groups) != 1 {
		t.Fatal("初始目录不完整", err)
	}
	g := cat.Groups[0]
	if _, err = s.changeGroup(ctx, groupCommand{Action: "assign", ID: id, ProjectID: p.ID, Expected: cat.Members[0].UpdatedAt, TargetVersion: g.UpdatedAt}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.changeGroup(ctx, groupCommand{Action: "dissolve", ID: id, Expected: g.UpdatedAt}); err != nil {
		t.Fatal(err)
	}
	cat, err = s.groupCatalog(ctx)
	if err != nil || len(cat.Groups) != 1 || cat.Groups[0].Life == nil {
		t.Fatal("缺少解散批次", err)
	}
	batch := cat.Groups[0].Life.Batch
	a := NewWithStore(s).SyncAdapter().(*registeredProjectsAdapter)
	b := NewWithStore(other).SyncAdapter().(*registeredProjectsAdapter)
	before, err := NewProjectsAdapter(s).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = NewProjectsAdapter(other).RestoreSnapshot(ctx, before, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	// 两端已收到同一批，手动建立甲的已确认账本。乙端只读导出，用于核对组协议和成员范围。
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	for _, r := range before {
		if err = wb.UpsertSyncState(wbstore.SyncState{Module: SyncModProjects, EntityType: r.EntityType, EntityID: r.EntityID, BaseHash: r.Hash, BaseHLC: "1800000000000-00001-a"}); err != nil {
			t.Fatal(err)
		}
	}
	records, err := NewProjectsAdapter(other).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"version":1,"lifecycle":4,"groups":{}}`)
	// inspect 接收 ctx（请求上下文），返回乙的当前回执或取消错误。idle 接收相同上下文，模拟同步空闲。
	a.BindDatasetPeersV2(nil, func(ctx context.Context) ([][]byte, int, int, error) { return [][]byte{body}, 0, 0, ctx.Err() }, func(ctx context.Context) bool { return ctx.Err() == nil })
	path := "groups/" + id + "/cleanup"
	// preview 无参数，返回服务端清理报告。路由、读取或格式错误时终止测试。
	preview := func() cleanupSummary {
		t.Helper()
		w := taskRequest(t, s, "GET", path+"?kind=group&id="+id+"&batch="+batch, nil)
		var result cleanupSummary
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return result
	}
	if r := preview(); r.Confirmation != "" || r.Peers.Incompatible != 1 {
		t.Fatal("旧端批准了清理", r)
	}
	body, err = b.receiptBody(ctx, records)
	if err != nil {
		t.Fatal(err)
	}
	r := preview()
	if r.Confirmation == "" || r.Detach != 1 || r.Affected != 2 {
		t.Fatal("未正确核对项目范围", r)
	}
	// 独立项目库中，模拟写入组墓碑时意外丢失成员的解绑标记。组和成员必须一同回滚，
	// 且同一份预检仍能重试。故障触发器的装卸在请求之间执行，不与业务事务竞争。
	input := map[string]string{"id": id, "kind": "group", "batch": batch, "confirmation": r.Confirmation}
	if _, err = s.db.Exec(`CREATE TRIGGER lose_group_member_receipt AFTER UPDATE OF pending_at ON projects_group_deletions
 WHEN NEW.pending_at IS NOT NULL BEGIN UPDATE projects_items SET recycle_pending_at=NULL WHERE recycle_pending_at=NEW.pending_at; END`); err != nil {
		t.Fatal(err)
	}
	if w := taskRequest(t, s, "POST", path, input); w.Code != 409 {
		t.Fatal("成员待办丢失后仍完成清理", w.Code)
	}
	if _, err = s.db.Exec("DROP TRIGGER lose_group_member_receipt"); err != nil {
		t.Fatal(err)
	}
	if retry := preview(); retry.Confirmation != r.Confirmation || retry.Detach != 1 {
		t.Fatal("组回滚后成员或清理范围改变", retry)
	}
	// 模拟组墓碑登记中断。参数为模块、类型、稳定标识和删除标记，项目变更照常交给内核，组墓碑只返回错误。
	wb.SetSyncHook(func(module, kind, key string, deleted bool) error {
		if kind == "group" && deleted {
			return errors.New("模拟登记中断")
		}
		return wb.SyncTables.RecordSyncChange(module, kind, key, deleted)
	})
	w := taskRequest(t, s, "POST", path, input)
	if w.Code != 200 || !json.Valid(w.Body.Bytes()) {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err = a.DatasetBaselinesV1(ctx); err == nil {
		t.Fatal("未登记墓碑时发布基线")
	}
	wb.SetSyncHook(wb.SyncTables.RecordSyncChange)
	if err = s.recoverRecycles(); err != nil {
		t.Fatal(err)
	}
	proofs, err := a.DatasetBaselinesV1(ctx)
	if err != nil || len(proofs) != 1 {
		t.Fatal("补登后缺少凭证", err)
	}
	for _, want := range []bool{true, false} {
		if changed, err := b.MergeDatasetBaselinesV1(ctx, proofs); err != nil || changed != want {
			t.Fatal("重复合入应保持幂等", changed, err)
		}
	}
	for _, store := range []*Store{s, other} {
		row, err := store.GetProjectForSync(p.ID)
		if err != nil || row.GroupID != "" || row.Name != p.Name {
			t.Fatal("成员被删除或关联残留", err)
		}
		if _, err = NewProjectsAdapter(store).RestoreSnapshot(ctx, before, syncer.ApplyOpts{}); err == nil {
			t.Fatal("旧备份重建了已清理组")
		}
	}
	if n, err := otherWB.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("远端合入产生回传", n, err)
	}
}
