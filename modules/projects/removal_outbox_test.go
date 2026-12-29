// 删除回归使用模块私有临时库。只注入本模块事务或内核回调故障，不访问其他模块存储。
package projects

import (
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"
)

// TestMilestoneRemovalRecovery 以 t（测试上下文）验证 v5 升级、旧页面、版本冲突和部分登记失败。
// 无返回值。误删任务、漏改版本、补办遗漏或重复写入账本时失败。
func TestMilestoneRemovalRecovery(t *testing.T) {
	migrations := (&Module{}).Migrations()
	wb, st := openProjectsAt(t, migrations[:5])
	p, err := st.CreateProject(Project{Name: "升级前"})
	if err != nil {
		t.Fatal(err)
	}
	// 使用原 v5 列填充历史库。旧库还没有回收视图，升级之前不调用当前版本的查询。
	at := time.Now().UTC().Truncate(time.Second)
	m := &Milestone{ID: "legacy-m", ProjectID: p.ID, UpdatedAt: at}
	task := &Task{ID: "legacy-t", ProjectID: p.ID, MilestoneID: m.ID, UpdatedAt: at}
	if _, err := st.db.Exec("INSERT INTO projects_milestones(id,project_id,title,created_at,updated_at) VALUES(?,?,'第一期',?,?)", m.ID, p.ID, at, at); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec("INSERT INTO projects_tasks(id,project_id,milestone_id,number,title,created_at,updated_at) VALUES(?,?,?,1,'保留任务',?,?)", task.ID, p.ID, m.ID, at, at); err != nil {
		t.Fatal(err)
	}
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := wb.MigrateModule("projects", migrations); err != nil {
			t.Fatal(err)
		}
	}
	path := "milestones/" + m.ID + "/v2"
	if w := taskRequest(t, st, http.MethodDelete, path, nil); w.Code != http.StatusPreconditionRequired {
		t.Fatal("未提供版本仍允许删除", w.Code)
	}
	q := url.Values{"project_id": {p.ID}, "expected_updated_at": {m.UpdatedAt.Add(-time.Second).Format(time.RFC3339Nano)}}
	if w := taskRequest(t, st, http.MethodDelete, path+"?"+q.Encode(), nil); w.Code != http.StatusConflict {
		t.Fatal("过期版本未被拒绝", w.Code)
	}
	// 同步钩子仅拒绝任务更新。里程碑墓碑可以登记，重试不能第二次登记它。
	wb.SetSyncHook(func(module, kind, id string, deleted bool) error {
		if kind == "task" {
			return errors.New("模拟任务登记失败")
		}
		return wb.SyncTables.RecordSyncChange(module, kind, id, deleted)
	})
	// 物理移除仅保留内部兼容方法。页面操作已改为回收，另有回归验证 202 及重启补登。
	if err = st.DeleteMilestone(m.ID); !errors.Is(err, errRemovalPending) {
		t.Fatal("未报告登记待恢复", err)
	}
	if _, err := st.GetMilestone(m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("移除未提交", err)
	}
	got, err := st.GetTask(task.ID)
	if err != nil || got.MilestoneID != "" || got.UpdatedAt.Equal(task.UpdatedAt) {
		t.Fatal("解绑后任务或版本异常", err)
	}
	if _, err = st.updateTask(task.ID, *task, &task.UpdatedAt); !errors.Is(err, errTaskConflict) {
		t.Fatal("旧编辑器覆盖任务", err)
	}
	wb.SetSyncHook(nil)
	recovered := NewStore(wb)
	for range 2 {
		if err = recovered.RecoverRemovals(); err != nil {
			t.Fatal(err)
		}
	}
	items, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(items) != 2 || items[0].EntityID != m.ID || !items[0].Deleted || items[1].EntityID != task.ID || items[1].Deleted {
		t.Fatal("墓碑或解绑补登记不符", err)
	}
}

// TestRemovalRollbackAndRestore 以 t（测试上下文）验证删除时的最后一条待办失败及快照恢复。
// 无返回值。任一事务残留部分结果或按原标识恢复后再次发送旧墓碑时失败。
func TestRemovalRollbackAndRestore(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "回滚"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "原任务"})
	if err != nil {
		t.Fatal(err)
	}
	a := NewProjectsAdapter(st)
	records, err := a.ExportAll(t.Context(), syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	// 先写子项，最后拒绝项目待办。主库及级联删除必须一起回滚，测试不依赖并发调度。
	if _, err := st.db.Exec(`CREATE TRIGGER reject_parent BEFORE INSERT ON projects_pending_removals
 WHEN NEW.entity_type='project' BEGIN SELECT RAISE(ABORT,'reject parent'); END`); err != nil {
		t.Fatal(err)
	}
	if err = st.DeleteProject(p.ID); err == nil || errors.Is(err, errRemovalPending) {
		t.Fatal("删除事务未中止", err)
	}
	if _, err = st.GetTask(task.ID); err != nil {
		t.Fatal("子项未回滚", err)
	}
	if err = st.requireRemovalReceipts(); err != nil {
		t.Fatal("留下部分待办", err)
	}
	if _, err = st.db.Exec("DROP TRIGGER reject_parent"); err != nil {
		t.Fatal(err)
	}
	// 冲突中心没有项目影响预览，现存项目不能通过旧决议删除。保留旧仓储路径的登记故障和快照恢复覆盖。
	if err = a.ApplyConflictPayload(t.Context(), "project", p.ID, nil, true, syncer.ApplyOpts{}); !errors.Is(err, errRemovalConflict) {
		t.Fatal("冲突决议越过预检", err)
	}
	wb.SetSyncHook(func(string, string, string, bool) error { return errors.New("账本不可用") })
	if err = st.DeleteProject(p.ID); !errors.Is(err, errRemovalPending) {
		t.Fatal("旧删除遗漏登记错误", err)
	}
	var count int
	if err = st.db.QueryRow("SELECT COUNT(*) FROM projects_pending_removals WHERE deleted=1").Scan(&count); err != nil || count != 2 {
		t.Fatal("未完整登记父子项", count, err)
	}
	if _, err = a.RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if err = st.RecoverRemovals(); err != nil {
		t.Fatal("快照恢复后仍有迟到墓碑", err)
	}
	if _, err = st.GetTask(task.ID); err != nil {
		t.Fatal("恢复后任务缺失", err)
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("恢复回环", n, err)
	}
}

// TestRemoteDeletionRetryAndArchive 用 t（*testing.T）模拟远端删除被旧触发器忽略。
// 无返回值。若抢先删除子项、内核未收到延迟信号、重试回环或备份读取了预检后的变化则失败。
func TestRemoteDeletionRetryAndArchive(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "远端删除"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateTask(Task{ProjectID: p.ID, Title: "保留直至成功"})
	if err != nil {
		t.Fatal(err)
	}
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	a := NewWithStore(st).SyncAdapter().(*registeredProjectsAdapter)
	ctx := t.Context()
	opts := syncer.ExportOpts{DeviceID: "local"}
	frozen, err := a.PrepareDeviceArchive(ctx, opts, "full_backup")
	if err != nil {
		t.Fatal(err)
	}
	// 触发器忽略父项删除但不抛错，事务必须主动核对结果。测试不需要关闭整个连接的外键。
	if _, err = st.db.Exec("CREATE TRIGGER keep_project BEFORE DELETE ON projects_items BEGIN SELECT RAISE(IGNORE); END"); err != nil {
		t.Fatal(err)
	}
	rec := syncer.ChangeRecord{EntityType: "project", EntityID: p.ID, HLC: "1800000000000-00001-peer", Deleted: true}
	result, err := a.ApplyRemote(ctx, rec, nil, syncer.ApplyOpts{})
	if err != nil || !result.Deferred || result.Applied {
		t.Fatal("父墓碑没有等待子项处理", err)
	}
	if _, err = st.GetTask(child.ID); err != nil {
		t.Fatal("子项提前删除", err)
	}
	// 子项存在属于正常乱序，仍能处理后续子项。清空子项后才会遇到前面注入的父项删除故障。
	if _, err = a.ExportAll(ctx, opts); err != nil {
		t.Fatal("父墓碑阻断后续子项", err)
	}
	childRec := syncer.ChangeRecord{EntityType: "task", EntityID: child.ID, HLC: "1800000000000-00002-peer", Deleted: true}
	if result, err = a.ApplyRemote(ctx, childRec, nil, syncer.ApplyOpts{}); err != nil || !result.Applied {
		t.Fatal("子项未独立处理", err)
	}
	if result, err = a.ApplyRemote(ctx, rec, nil, syncer.ApplyOpts{}); err != nil || !result.Deferred || result.Applied {
		t.Fatal("触发器忽略删除后未延迟", err)
	}
	if _, err = a.PrepareDeviceArchive(ctx, opts, "full_backup"); !errors.Is(err, errProjectSyncInterrupted) {
		t.Fatal("合入故障未阻止新备份", err)
	}
	if _, err = st.db.Exec("DROP TRIGGER keep_project"); err != nil {
		t.Fatal(err)
	}
	result, err = a.ApplyRemote(ctx, rec, nil, syncer.ApplyOpts{})
	if err != nil || result.Deferred || !result.Applied {
		t.Fatal("故障修复后未能重放", err)
	}
	if current, err := a.ExportAll(ctx, opts); err != nil || len(current) != 0 {
		t.Fatal("删除后仍有项目或任务", err)
	}
	if prior, err := a.ExportAll(frozen, opts); err != nil || len(prior) != 2 {
		t.Fatal("整机备份没有保留预检内容", err)
	}
	if _, err = a.ExportAll(frozen, syncer.ExportOpts{DeviceID: "different"}); err == nil {
		t.Fatal("其他设备复用了预检记录")
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("远端重放引起新的本地出站", n, err)
	}
}
