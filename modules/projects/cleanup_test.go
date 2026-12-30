// 清理预检的模块路由回归。使用独立迁移库和本机端口替身，不读取其他业务模块。
package projects

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"testing"
)

// TestCleanupPreviewOnly 接收 t（*testing.T）管理当前测试库。无返回值，漏报依赖、接受过期批次或检查产生出站时失败。
func TestCleanupPreviewOnly(t *testing.T) {
	wb, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "清理"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.CreateMilestone(Milestone{ProjectID: p.ID, Title: "保留关联"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(Task{ProjectID: p.ID, Title: "不能被删除", MilestoneID: m.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.changeRecycle(t.Context(), "milestone", m.ID, removalVersion{p.ID, m.UpdatedAt}, ""); err != nil {
		t.Fatal(err)
	}
	row, err := s.milestoneRow(m.ID, true)
	if err != nil || row.life == nil {
		t.Fatal("无回收批次", err)
	}
	before, err := wb.PendingOutboxCount(SyncModProjects)
	if err != nil {
		t.Fatal(err)
	}
	path := p.ID + "/recycle/cleanup?"
	q := url.Values{"kind": {"milestone"}, "id": {m.ID}, "batch": {row.life.Batch}}
	adapter := NewWithStore(s).SyncAdapter().(*registeredProjectsAdapter)
	// 无网络回调以请求上下文为参数，模拟一台未知版本的设备、一台未升级和一台落后设备，不返回错误。
	adapter.BindDatasetPeersV2(nil, func(context.Context) ([][]byte, int, int, error) {
		return [][]byte{[]byte(`{"version":3}`), []byte(`{"version":1,"lifecycle":1,"groups":{}}`)}, 1, 1, nil
	}, nil)
	s.restoring.Store(true)
	w := taskRequest(t, s, http.MethodGet, path+q.Encode(), nil)
	s.restoring.Store(false)
	var out cleanupSummary
	// 受影响对象包括里程碑与保留但需解绑的任务。后续再核对预览没有实际改写关联。
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Detach != 1 || out.Affected != 2 || out.Peers.Known != 3 || out.Deployment != nil || out.Confirmation != "" {
		t.Fatal("范围或设备错误", w.Code, w.Body.String())
	}
	for _, reason := range []string{"restoring", "pending", "baseline", "upgrade", "lag", "diverged"} {
		if !slices.Contains(out.Blockers, reason) {
			t.Fatal("未提示", reason, out.Blockers)
		}
	}
	q.Set("batch", "失效批次")
	if w = taskRequest(t, s, http.MethodGet, path+q.Encode(), nil); w.Code != 409 {
		t.Fatal("未拒绝旧批次", w.Code)
	}
	raw, err := s.readTaskRow(task.ID, true)
	if err != nil || raw.MilestoneID != m.ID {
		t.Fatal("预检改写关联", err)
	}
	if after, err := wb.PendingOutboxCount(SyncModProjects); err != nil || before != after {
		t.Fatal("预检改变出站", before, after, err)
	}
	// 设备核对期间允许本地正常编辑，回调接收请求上下文并返回空回执或写入错误。旧范围必须失效。
	q.Set("batch", row.life.Batch)
	adapter.BindDatasetPeersV2(nil, func(context.Context) ([][]byte, int, int, error) {
		_, err := s.CreateTask(Task{ProjectID: p.ID, Title: "核对期间添加"})
		return nil, 0, 0, err
	}, nil)
	if w = taskRequest(t, s, http.MethodGet, path+q.Encode(), nil); w.Code != 409 {
		t.Fatal("未拒绝核对期间的成员变更", w.Code)
	}
}
