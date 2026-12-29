// 项目增量同步必须只读取目标实体，不能因无关实体或部署分区故障而失效。
package projects

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/tp-life/workbench/syncer"
)

// unavailableExport 用于探测意外的全量导出，不依赖任何其他业务模块。
type unavailableExport struct{ DeploymentSyncV1 }

// ExportAll 对 context.Context 和 syncer.ExportOpts 不作处理，固定返回空记录及错误。
// 一旦增量路径绕道全量导出，测试就会得到明确失败。
func (unavailableExport) ExportAll(context.Context, syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	return nil, errors.New("单条操作不应读取部署分区")
}

// TestProjectSyncLookup 用 t（*testing.T）对比同一数据库的增量和全量载荷、哈希及缺失语义。
// 无返回值。任一路径读取无关分区、产生不同载荷或错误识别墓碑时失败。
func TestProjectSyncLookup(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "demo", DefaultEnvVars: []EnvVar{{Key: "test", Value: "fixture"}}})
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.CreateMilestone(Milestone{ProjectID: p.ID, Title: "发布"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTask(Task{ProjectID: p.ID, MilestoneID: m.ID, Title: "测试"}); err != nil {
		t.Fatal(err)
	}
	a := NewProjectsAdapter(st)
	for _, creds := range []bool{false, true} {
		opts := syncer.ExportOpts{IncludeCredentials: creds}
		st.SetHooks(StoreHooks{})
		all, err := a.ExportAll(t.Context(), opts)
		if err != nil || len(all) != 3 {
			t.Fatalf("全量导出失败 %v", err)
		}
		st.SetHooks(StoreHooks{DeploymentSync: unavailableExport{}})
		for _, rec := range all {
			got, err := a.ExportEntity(t.Context(), rec.EntityType, rec.EntityID, opts)
			if err != nil || got == nil || got.Hash != rec.Hash || !bytes.Equal(got.Payload, rec.Payload) {
				t.Fatalf("%s 增量结果不一致 %v", rec.EntityType, err)
			}
			if got, err := a.ExportEntity(t.Context(), rec.EntityType, "missing", opts); err != nil || got != nil {
				t.Fatalf("%s 缺失实体不应导出 %v", rec.EntityType, err)
			}
		}
	}
}

// TestProjectMissingDeploymentOwner 用 t（*testing.T）检查可选部署提供者缺席时的安全边界。
// 无返回值。独立项目正常工作，已有出站或远端部署数据时必须中止，不得制造墓碑或推进基线。
func TestProjectMissingDeploymentOwner(t *testing.T) {
	_, st := openTestProjectsStore(t)
	a := NewProjectsAdapter(st)
	ctx := t.Context()
	opts := syncer.ExportOpts{}
	if _, err := a.ExportAll(ctx, opts); err != nil {
		t.Fatal(err)
	}
	rec := syncer.ChangeRecord{EntityType: "deployment", EntityID: "dep"}
	if _, err := a.ExportEntity(ctx, rec.EntityType, rec.EntityID, opts); !errors.Is(err, errDeploymentUnavailable) {
		t.Fatalf("不能以空导出表示删除 %v", err)
	}
	if _, err := a.ApplyRemote(ctx, rec, nil, syncer.ApplyOpts{}); !errors.Is(err, errDeploymentUnavailable) {
		t.Fatalf("远端部署被静默丢弃 %v", err)
	}
	if err := a.ApplyConflictPayload(ctx, rec.EntityType, rec.EntityID, nil, true, syncer.ApplyOpts{}); !errors.Is(err, errDeploymentUnavailable) {
		t.Fatalf("不可吞掉冲突处理错误 %v", err)
	}
	if err := st.RecordSyncChange(SyncModProjects, rec.EntityType, rec.EntityID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ExportAll(ctx, opts); !errors.Is(err, errDeploymentUnavailable) {
		t.Fatalf("缺少提供者时不应生成残缺备份 %v", err)
	}
	if _, err := a.RestoreSnapshot(ctx, nil, syncer.ApplyOpts{}); !errors.Is(err, errDeploymentUnavailable) {
		t.Fatalf("缺少提供者时不能重置基线 %v", err)
	}
}
