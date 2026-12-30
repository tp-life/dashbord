// 项目仅通过本地协议模拟服务计数，避免测试依赖其他业务模块或设备上的实际服务。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestProjectReferenceImpact 接收 t（*testing.T），无返回值。越权、错误统计、接受过期确认或允许绑定已回收项目时失败。
func TestProjectReferenceImpact(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "关联预检"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	m := NewWithStore(st)
	raw, err := json.Marshal(map[string]string{"project_id": p.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.localBinding(ctx, broker.BuiltinCaller("other"), json.RawMessage(raw)); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatal("其他模块可以核对项目", err)
	}
	// checkBinding 比较 expected（bool）与当前授权结果，无返回值。缺字段、标识不符或错误时终止。
	checkBinding := func(expected bool) {
		t.Helper()
		result, err := m.localBinding(ctx, broker.BuiltinCaller("local"), json.RawMessage(raw))
		data, ok := result.([]byte)
		var reply struct {
			ID        string `json:"project_id"`
			Available *bool  `json:"available"`
		}
		if err != nil || !ok || json.Unmarshal(data, &reply) != nil || reply.ID != p.ID || reply.Available == nil || *reply.Available != expected {
			t.Fatal("关联资格不匹配", err)
		}
	}
	checkBinding(true)
	// 夹具允许内置调用，关闭受限模式。可选处理器可能异步执行，计数用原子值模拟独立的服务状态。
	m.Broker = broker.New(func(string) bool { return true }, func() bool { return false })
	var running atomic.Int32
	// 处理器仅接受 projects 的单项目 JSON 请求，返回统计或拒绝错误，无服务明细。
	err = m.Broker.ProvideWithLocal("local", module.CapabilitySpec{ID: localProjectImpactV1, Visibility: "compiled_only", Effect: "read"}, nil,
		func(_ context.Context, caller broker.Caller, arg any) (any, error) {
			request, ok := arg.(json.RawMessage)
			if !ok || !caller.Internal || caller.ID != "projects" || string(request) != string(raw) {
				return nil, broker.ErrCapabilityDenied
			}
			return json.Marshal(map[string]any{"project_id": p.ID, "total": 1, "running": running.Load(), "unknown": 0, "building": 0})
		})
	if err != nil {
		t.Fatal(err)
	}
	running.Store(2)
	if m.serviceSummary(ctx, p.ID) != nil {
		t.Fatal("错误统计未降级为未知")
	}
	running.Store(1)
	first, _, err := m.previewProject(ctx, p.ID, m.confirmationFor(&http.Request{}))
	if err != nil || first.References.Services == nil || first.References.Services.Running != 1 {
		t.Fatal("预览未核对服务", err)
	}
	running.Store(0)
	if err = m.changeProject(ctx, p.ID, first.Token, "", m.confirmationFor(&http.Request{})); !errors.Is(err, errRemovalConflict) {
		t.Fatal("接受了过期的服务统计", err)
	}
	current, _, err := m.previewProject(ctx, p.ID, m.confirmationFor(&http.Request{}))
	if err != nil {
		t.Fatal(err)
	}
	if err = m.changeProject(ctx, p.ID, current.Token, "", m.confirmationFor(&http.Request{})); err != nil {
		t.Fatal(err)
	}
	checkBinding(false)
	recycled, _, err := m.previewProject(ctx, p.ID, m.confirmationFor(&http.Request{}))
	if err != nil {
		t.Fatal(err)
	}
	if err = m.changeProject(ctx, p.ID, recycled.Token, recycled.Batch, m.confirmationFor(&http.Request{})); err != nil {
		t.Fatal(err)
	}
	checkBinding(true)
}
