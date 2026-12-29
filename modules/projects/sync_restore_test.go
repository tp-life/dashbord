// 本文件用隔离库及本地协议替身验证快照失败不会被计作完整恢复。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tp-life/workbench/syncer"
)

// restoreBridge 只实现恢复回执，避免测试引用部署模块的实现或测试工具。
type restoreBridge struct {
	DeploymentSyncV1
	count int
	err   error
}

// RestoreSnapshot 模拟所有者返回部分成功或失败。
// 参数依次为 context.Context、[]syncer.ChangeRecord、syncer.ApplyOpts，均无需解包。
// 返回预设的成功数（int）与错误（error），不访问外部服务。
func (b restoreBridge) RestoreSnapshot(context.Context, []syncer.ChangeRecord, syncer.ApplyOpts) (int, error) {
	return b.count, b.err
}

// TestRestoreProjectFailureAtomic 验证解析失败、缺失关联和实际写入失败时保留原项目。
// 参数 t（*testing.T）管理隔离库，无返回值，误报成功、部分提交或错误泄露内容时失败。
func TestRestoreProjectFailureAtomic(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "原项目"})
	if err != nil {
		t.Fatal(err)
	}
	// 单次建触发器仅影响测试库，模拟写入最后一条任务失败，检验前面的项目更新是否一并回滚。
	if _, err := st.db.Exec("CREATE TRIGGER reject_task BEFORE INSERT ON projects_tasks BEGIN SELECT RAISE(ABORT, 'write failed'); END"); err != nil {
		t.Fatal(err)
	}
	a := NewProjectsAdapter(st)
	project := syncer.ChangeRecord{EntityType: "project", EntityID: p.ID, Payload: json.RawMessage(`{"name":"不应写入"}`)}
	task, err := json.Marshal(projectTaskPayload{Title: "正常任务", ProjectID: p.ID, Number: 1, Status: TaskTodo})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		reason  string
		payload json.RawMessage
	}{
		{"损坏的任务", json.RawMessage(`{"title":"fixture-secret"`)},
		{"空对象", json.RawMessage(`{}`)},
		{"空值", json.RawMessage(`null`)},
		{"缺少父项目", json.RawMessage(`{"project_id":"missing","title":"fixture-secret","number":1}`)},
		{"写入失败", task},
	} {
		records := []syncer.ChangeRecord{project, {EntityType: "task", EntityID: "task-1", Payload: tc.payload}}
		res, err := a.RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{})
		if err == nil || !strings.Contains(err.Error(), "task-1") || strings.Contains(err.Error(), "fixture-secret") || res.Restored != 0 {
			t.Errorf("%s：失败必须定位到任务且不能报告成功", tc.reason)
		}
		got, err := st.GetProject(p.ID)
		if err != nil || got.Name != p.Name {
			t.Errorf("%s：项目被部分覆盖", tc.reason)
		}
	}
}

// TestRestoreDeploymentReceipt 确认能力缺席、无错误的少计及下游报错都阻止上层重设基线。
// 参数 t（*testing.T）控制测试库，无返回值，吞掉错误、数量不符或错误链丢失时失败。
func TestRestoreDeploymentReceipt(t *testing.T) {
	_, st := openTestProjectsStore(t)
	failure := errors.New("模拟部署写入失败")
	records := []syncer.ChangeRecord{{EntityType: "deployment", EntityID: "d", Payload: json.RawMessage(`{}`)}}
	for _, bridge := range []DeploymentSyncV1{nil, restoreBridge{}, restoreBridge{err: failure}, restoreBridge{count: 1, err: failure}} {
		st.SetHooks(StoreHooks{DeploymentSync: bridge})
		_, err := NewProjectsAdapter(st).RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{})
		if err == nil {
			t.Error("未核实的部署恢复被视为成功")
		}
		if b, ok := bridge.(restoreBridge); ok && b.err != nil && !errors.Is(err, failure) {
			t.Error("下游错误未透传")
		}
	}
}

// TestRestoreProjectRecordOrder 验证乱序、重复、缺失里程碑和旧版已完成任务的兼容读取。
// 参数 t（*testing.T）管理空库，无返回值。意外写入、历史字段丢失或产生回环时失败。
func TestRestoreProjectRecordOrder(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	a := NewProjectsAdapter(st)
	project := syncer.ChangeRecord{EntityType: "project", EntityID: "p", Payload: json.RawMessage(`{"name":"历史项目","repo_remote":"https://fixture-secret@host/org/repo.git"}`)}
	milestone := syncer.ChangeRecord{EntityType: "milestone", EntityID: "m", Payload: json.RawMessage(`{"project_id":"p","title":"发布"}`)}
	task := syncer.ChangeRecord{EntityType: "task", EntityID: "t", Payload: json.RawMessage(`{"project_id":"p","milestone_id":"m","number":1,"title":"验收","status":"done","closed_by_commit":"deadbeef","done_at":"2026-01-01T00:00:00Z"}`)}
	for _, invalid := range [][]syncer.ChangeRecord{
		{project, project}, {project, task}, {project, {EntityType: "future", EntityID: "unknown", Payload: json.RawMessage(`{}`)}},
		{project, {EntityType: "deployment", EntityID: "d", Payload: json.RawMessage(`{}`)}},
	} {
		if _, err := a.RestoreSnapshot(t.Context(), invalid, syncer.ApplyOpts{}); err == nil {
			t.Fatal("不完整的快照被报告为成功")
		}
		if _, err := st.GetProject("p"); !errors.Is(err, ErrNotFound) {
			t.Fatal("无效快照留下部分项目数据")
		}
	}
	records := []syncer.ChangeRecord{task, milestone, project}
	for range 2 {
		result, err := a.RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{})
		if err != nil || result.Restored != 3 || result.Skipped != 0 {
			t.Fatalf("乱序恢复失败 %+v %v", result, err)
		}
	}
	got, err := st.GetTask("t")
	if err != nil || got.MilestoneID != "m" || got.ClosedByCommit != "deadbeef" || got.DoneAt == nil || got.Status != TaskDone {
		t.Fatal("旧版任务的关联或关闭记录未保留")
	}
	if got, err := st.GetProject("p"); err != nil || got.RepoRemote != "https://host/org/repo.git" {
		t.Fatal("快照中的历史地址未清理")
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatalf("快照恢复产生出站记录 %d %v", n, err)
	}
}
