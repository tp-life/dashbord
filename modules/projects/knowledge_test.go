// 资料同步回归只依赖项目本地标识和两个隔离工作台。笔记未到达时同样应当保留关联。
package projects

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	// 同一设备恢复前登记一次授权、一次未完成请求和一条本机回执。它们均不应进入单项或整机导出。
	reader := NewWithStore(right)
	req := httptest.NewRequest("GET", "/", nil)
	before := reader.windowReader(req)
	generation := right.aiRuns.generation(project.ID)
	active, release := right.aiRuns.register(ctx, project.ID)
	defer release()
	right.aiRuns.record(aiDispatch{Project: project.ID, Owner: "fixture-local-owner", Action: "fixture-local-audit", Level: "L2"}, true)
	var approvals aiReviews
	token := approvals.issue(&right.aiRuns, project.ID, generation, [32]byte{1}, [32]byte{2}, time.Now())
	if token == "" {
		t.Fatal("未生成临时确认")
	}
	all, err := b.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	single := export(b)
	found := false
	for _, rec := range all {
		if rec.EntityType == "project" && rec.EntityID == project.ID {
			found = rec.Hash == single.Hash
		}
		for _, private := range []string{token, "fixture-local-owner", "fixture-local-audit"} {
			if strings.Contains(string(rec.Payload), private) || strings.Contains(string(single.Payload), private) {
				t.Fatal("导出携带本机授权或活动")
			}
		}
	}
	if !found {
		t.Fatal("整机导出缺少一致的项目记录")
	}
	if _, err = b.RestoreSnapshot(ctx, []syncer.ChangeRecord{initial}, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	// 恢复已提交时即使项目标识没有变化，旧代次也失效。再次预览必须使用恢复后的资料重新签发。
	if after := reader.windowReader(req); before == "" || after == "" || after == before {
		t.Fatal("恢复后仍接受旧资料和报告窗口")
	}
	if active.Err() == nil || right.aiRuns.generation(project.ID) == generation ||
		approvals.issue(&right.aiRuns, project.ID, generation, [32]byte{1}, [32]byte{2}, time.Now()) != "" {
		t.Fatal("恢复后仍可沿用本机授权")
	}
	row, err = right.GetProjectForSync(project.ID)
	if err != nil || row.Knowledge["原笔记"] != 3 || row.Knowledge["并行新增"] != 2 || row.Knowledge["替换后"] != 2 {
		t.Fatal("还原没有生成新的子项历史", err)
	}
}
