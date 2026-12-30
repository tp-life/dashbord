// 资料同步回归只依赖项目本地标识和两个隔离工作台。笔记未到达时同样应当保留关联。
package projects

import (
	"testing"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// TestKnowledgeOfflineMerge 接收 t（*testing.T），无返回值。任一重选失去原子性、解除回退、重复上传或恢复错误均终止用例。
func TestKnowledgeOfflineMerge(t *testing.T) {
	ctx := t.Context()
	_, left := openTestProjectsStore(t)
	wb, right := openTestProjectsStore(t)
	project, err := left.CreateProject(Project{Name: "离线资料"})
	if err != nil {
		t.Fatal(err)
	}
	a, b := NewProjectsAdapter(left), NewProjectsAdapter(right)
	// export 接收适配器，返回同一项目的规范记录。登记失败或导出缺失时终止，防止把空载荷当作收敛。
	export := func(adapter *ProjectsAdapter) syncer.ChangeRecord {
		t.Helper()
		rec, err := adapter.ExportEntity(ctx, "project", project.ID, syncer.ExportOpts{})
		if err != nil || rec == nil {
			t.Fatal(err)
		}
		return *rec
	}
	// change 接收仓储及新旧标识字符串，返回空。读写之间没有额外锁，刻意使用界面一样的乐观版本。
	change := func(st *Store, add, remove string) {
		t.Helper()
		p, err := st.GetProject(project.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := st.changeKnowledge(ctx, p.ID, knowledgeCommand{Expected: p.UpdatedAt, Add: add, Remove: remove}); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	change(left, "原笔记", "")
	initial := export(a)
	initial.HLC = "1800000000000-00001-left"
	if _, err = b.ApplyRemote(ctx, initial, nil, syncer.ApplyOpts{LocalDeviceID: "right"}); err != nil {
		t.Fatal(err)
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("接收引用产生回环", n, err)
	}
	change(left, "替换后", "原笔记")
	change(right, "并行新增", "")
	if ok, err := left.changeKnowledge(ctx, project.ID, knowledgeCommand{Expected: project.UpdatedAt, Add: "陈旧请求"}); ok || err == nil {
		t.Fatal("旧版本覆盖重选")
	}
	remote := export(b)
	remote.BaseHLC, remote.HLC = initial.HLC, "1800000001000-00001-right"
	base := &wbstore.SyncState{BaseHash: initial.Hash, BaseHLC: initial.HLC, FieldHLCs: initial.FieldHLCs, LocalDirty: true}
	if _, err = a.ApplyRemote(ctx, remote, base, syncer.ApplyOpts{LocalDeviceID: "left"}); err != nil {
		t.Fatal(err)
	}
	merged := export(a)
	merged.BaseHLC, merged.HLC = initial.HLC, "1800000002000-00001-left"
	if _, err = b.ApplyRemote(ctx, merged, base, syncer.ApplyOpts{LocalDeviceID: "right"}); err != nil {
		t.Fatal(err)
	}
	row, err := right.GetProjectForSync(project.ID)
	if err != nil || row.Knowledge["原笔记"] != 2 || row.Knowledge["替换后"] != 1 || row.Knowledge["并行新增"] != 1 || export(b).Hash != merged.Hash {
		t.Fatal("两端独立引用未收敛", err)
	}
	stable := &wbstore.SyncState{BaseHash: merged.Hash, BaseHLC: merged.HLC, FieldHLCs: merged.FieldHLCs}
	if result, err := b.ApplyRemote(ctx, merged, stable, syncer.ApplyOpts{LocalDeviceID: "right"}); err != nil || result.NeedsPush {
		t.Fatal(result, err)
	}
	if _, err = b.RestoreSnapshot(ctx, []syncer.ChangeRecord{initial}, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	row, err = right.GetProjectForSync(project.ID)
	if err != nil || row.Knowledge["原笔记"] != 3 || row.Knowledge["并行新增"] != 2 || row.Knowledge["替换后"] != 2 {
		t.Fatal("还原没有生成新的子项历史", err)
	}
}
