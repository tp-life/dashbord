// 项目阶段、发布证据与目录游标的边界用例。每项使用独立数据库，禁止依赖工作区、网络或部署模块。
package projects

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/profile"
	"dashbord/modules/projects/domain/release"
	"github.com/tp-life/workbench/syncer"
)

// TestStagePauseArchive 接收 t（测试上下文），无返回值。过期请求写入、暂停前阶段丢失或恢复重发均导致失败。
func TestStagePauseArchive(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "开发中", Kind: ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.changeStage(t.Context(), p.ID, "pause", p.UpdatedAt); !errors.Is(err, profile.ErrStage) {
		t.Fatalf("不应猜测暂停前阶段 %v", err)
	}
	if err = s.changeStage(t.Context(), p.ID, "planning", p.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if err = s.changeStage(t.Context(), p.ID, "pause", p.UpdatedAt); !errors.Is(err, errStageStale) {
		t.Fatalf("未拒绝旧阶段 %v", err)
	}
	p, err = s.GetProject(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.changeStage(t.Context(), p.ID, "pause", p.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	archived := true
	p, err = s.UpdateProjectMeta(p.ID, ProjectMeta{Archived: &archived})
	if err != nil || p.Stage != "paused:planning" {
		t.Fatalf("归档丢失阶段 %v", err)
	}
	if err = s.changeStage(t.Context(), p.ID, "resume", p.UpdatedAt); !errors.Is(err, errStageStale) {
		t.Fatalf("归档中允许恢复阶段 %v", err)
	}
	ad := NewProjectsAdapter(s)
	rec, err := ad.ExportEntity(t.Context(), "project", p.ID, syncer.ExportOpts{})
	if err != nil || rec == nil || !strings.Contains(string(rec.Payload), "paused:planning") {
		t.Fatalf("缺少阶段 %v", err)
	}
	wb, target := openTestProjectsStore(t)
	if _, err = NewProjectsAdapter(target).RestoreSnapshot(t.Context(), []syncer.ChangeRecord{*rec}, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	got, err := target.GetProject(p.ID)
	if err != nil || !got.Archived || got.Stage != "paused:planning" {
		t.Fatalf("项目恢复后阶段错误 %v", err)
	}
	if entries, err := wb.ListSyncOutbox(SyncModProjects); err != nil || len(entries) != 0 {
		t.Fatalf("恢复重发 %v", err)
	}
	archived = false
	got, err = target.UpdateProjectMeta(p.ID, ProjectMeta{Archived: &archived})
	if err != nil {
		t.Fatal(err)
	}
	if err = target.changeStage(t.Context(), p.ID, "resume", got.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if got, err = target.GetProject(p.ID); err != nil || got.Stage != "planning" {
		t.Fatalf("未恢复到规划 %v", err)
	}
}

// TestListReleaseEvidence 接收 t（测试上下文），无返回值。计划缺少回执、平台未决、草稿与正式发布被混淆时失败。
func TestListReleaseEvidence(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "发布记录", Kind: ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	// 接收 want（期望的状态标识），无返回值。只读取项目投影，不调用发布执行入口。
	check := func(want string) {
		t.Helper()
		rows, err := s.projectListReleases(t.Context())
		if err != nil || len(rows) != 1 || !slices.Equal(rows[0].States, []string{want}) {
			t.Fatalf("需要 %s，实际 %v %v", want, rows, err)
		}
	}
	check("none")
	plan := release.Plan{ProjectID: p.ID, Version: "v1.0.0", Target: strings.Repeat("a", 64), SHA: strings.Repeat("b", 40), Push: true, Create: true, Draft: true}
	if _, err = s.saveReleasePlan(plan); err != nil {
		t.Fatal(err)
	}
	check("planned")
	key := releaseDigest("projects.release.receipt.v1", plan.Target, plan.Version)
	r := releaseReceipt{PlanID: plan.ID(), Local: true, Remote: true, Platform: "pending"}
	if err = s.recordReleaseReceipt(key, releaseReceipt{}, r); err != nil {
		t.Fatal(err)
	}
	check("pending")
	done := r
	done.Platform = "done"
	if err = s.recordReleaseReceipt(key, r, done); err != nil {
		t.Fatal(err)
	}
	check("draft")
	_, other := openTestProjectsStore(t)
	records, err := NewProjectsAdapter(s).ExportAll(t.Context(), syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = NewProjectsAdapter(other).RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	rows, err := other.projectListReleases(t.Context())
	if err != nil || len(rows) != 1 || !slices.Equal(rows[0].States, []string{"planned"}) {
		t.Fatalf("本机回执不应转移 %v %v", rows, err)
	}
}

// TestProjectListCursor 接收 t（测试上下文），无返回值。分页重复、跳行或目录变更后错误续读时失败。
func TestProjectListCursor(t *testing.T) {
	_, s := openTestProjectsStore(t)
	// 批量构造同名且有唯一短名的样本，独占测试库并使用一笔事务减少初始化开销。
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := range listPageSize + 1 {
		id := fmt.Sprintf("p%04d", i)
		if _, err = tx.Exec("INSERT INTO projects_items(id,name,slug,service_type,created_at,updated_at) VALUES(?,'重复名称',?,'binary',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", id, id); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	page, err := s.projectPage(t.Context(), "", "")
	if err != nil || len(page.Items) != listPageSize || page.Next != page.Items[listPageSize-1].ID {
		t.Fatalf("首页游标错误 %v", err)
	}
	next, err := s.projectPage(t.Context(), page.Next, page.Revision)
	if err != nil || len(next.Items) != 1 || next.Items[0].ID <= page.Next || next.Next != "" {
		t.Fatalf("末页错误 %v", err)
	}
	if err = s.changeStage(t.Context(), page.Items[0].ID, "idea", page.Items[0].UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if _, err = s.projectPage(t.Context(), page.Next, page.Revision); !errors.Is(err, errListChanged) {
		t.Fatalf("读取了另一版本的后续页 %v", err)
	}
}
