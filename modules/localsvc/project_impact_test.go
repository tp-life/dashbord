// 本机服务使用隔离仓储和内存采样验证项目协议，不启动服务或加载项目模块。
package localsvc

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/tp-life/workbench/broker"
)

// TestProjectServiceImpact 接收 t（*testing.T），无返回值。越权、泄漏明细、沿用过期采样或覆盖解绑时失败。
func TestProjectServiceImpact(t *testing.T) {
	m := newTestModule(t)
	ctx := t.Context()
	svc, err := m.st.CreateLocalService(LocalService{Kind: LocalKindSystemd, Ref: "private.service", Name: "private", ProjectID: "p"})
	if err != nil {
		t.Fatal(err)
	}
	request := json.RawMessage(`{"project_id":"p"}`)
	if _, err = m.handleProjectImpact(ctx, broker.BuiltinCaller("other"), request); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatal("允许无关调用方查询服务", err)
	}
	// 测试模块没有启动轮询器。模拟重建时旧进程仍在运行，两个计数允许重叠。
	snap := &Snapshot{LocalService: *svc, CheckedAt: time.Now(), Status: Status{State: StateRunning}}
	m.snaps[svc.ID] = snap
	m.building.Store(svc.ID, true)
	result, err := m.handleProjectImpact(ctx, broker.BuiltinCaller("projects"), request)
	raw, ok := result.([]byte)
	var stats projectServiceStats
	if err != nil || !ok || json.Unmarshal(raw, &stats) != nil || stats != (projectServiceStats{ProjectID: "p", Total: 1, Running: 1, Building: 1}) ||
		bytes.Contains(raw, []byte(svc.ID)) || bytes.Contains(raw, []byte("private")) {
		t.Fatal("统计越界或包含服务明细", err)
	}
	snap.CheckedAt = time.Now().Add(-3 * idleSampleRate)
	if counts, err := m.projectServiceStats(ctx, "p"); err != nil || counts.Unknown != 1 || counts.Running != 0 {
		t.Fatal("过期采样仍被当作运行中", err)
	}
	base, err := m.st.serviceVersion(ctx, svc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.st.UnlinkProject("p"); err != nil {
		t.Fatal(err)
	}
	if _, err = m.st.updateServiceVersion(svc.ID, *svc, base); !errors.Is(err, errServiceChanged) {
		t.Fatal("旧编辑覆盖了并发解绑", err)
	}
	if current, err := m.st.GetLocalService(svc.ID); err != nil || current.ProjectID != "" || current.Ref != svc.Ref {
		t.Fatal("解绑删除或改变了服务", err)
	}
	if m.checkProjectBinding(ctx, "p", "p") != nil || m.checkProjectBinding(ctx, "p", "") != nil ||
		!errors.Is(m.checkProjectBinding(ctx, "", "p"), errBindingUnavailable) {
		t.Fatal("模块缺席时未区分保留、解除与新增关联")
	}
}
