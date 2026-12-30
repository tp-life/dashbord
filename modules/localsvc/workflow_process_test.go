// 本机服务边界用例只使用本模块的登记和进程槽，不依赖项目模块或用户机器上的实际服务。
package localsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tp-life/workbench/broker"
)

// TestWorkflowProcessScope 接收 t（测试上下文），无返回值。拒绝非内置项目、跨项目、重复登记和过期实例，不启动任何进程。
func TestWorkflowProcessScope(t *testing.T) {
	m := newTestModule(t)
	svc := LocalService{Kind: LocalKindProcess, Name: "数据库", ProjectID: "p", Spec: LocalServiceSpec{Command: "private-command", Cwd: t.TempDir()}, EnvVars: []EnvVar{{Key: "TOKEN", Value: "private-value"}}}
	saved, err := m.st.CreateLocalService(svc)
	if err != nil {
		t.Fatal(err)
	}
	req := workflowProcessRequest{Project: "p", Action: "inspect", Target: workflowTarget(saved), Port: 34001}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.handleWorkflowProcess(t.Context(), broker.BuiltinCaller("other"), json.RawMessage(raw)); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatal("未拦截非项目调用方")
	}
	if got, version, err := m.workflowService(t.Context(), req); err != nil || got.ID != saved.ID || len(version) != 64 {
		t.Fatal("未找到唯一登记", err)
	}
	req.Project = "q"
	if _, _, err := m.workflowService(t.Context(), req); err == nil {
		t.Fatal("允许跨项目匹配")
	}
	req.Project = "p"
	if _, err := m.st.CreateLocalService(svc); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.workflowService(t.Context(), req); err == nil {
		t.Fatal("多个登记不能擅自选择")
	}
}

// TestWorkflowLeaseFence 接收 t（测试上下文），无返回值。只使用保留动作验证停止凭证一次性消费，旧凭证不能用于后续实例。
func TestWorkflowLeaseFence(t *testing.T) {
	svc := &LocalService{ID: "a"}
	sp := &superProc{lease: "private-lease", instance: "new", done: make(chan struct{})}
	sup := &supervisor{procs: map[string]*superProc{"a": sp}}
	req := workflowProcessRequest{Action: "keep", Instance: "old", Lease: sp.lease}
	for _, invalid := range []workflowProcessRequest{req, {Action: "keep", Instance: "new"}, {Action: "keep", Instance: "new", Lease: "other"}} {
		if _, err := sup.releaseWorkflowProcess(context.Background(), svc, invalid); err == nil || sp.lease == "" {
			t.Fatal("旧回执影响当前实例")
		}
	}
	req.Instance = "new"
	if state, err := sup.releaseWorkflowProcess(t.Context(), svc, req); err != nil || state != "kept" || sp.lease != "" || sp.stopping {
		t.Fatal("未正确交回服务")
	}
	if _, err := sup.releaseWorkflowProcess(t.Context(), svc, req); err == nil {
		t.Fatal("回执可重放")
	}
	raw, err := json.Marshal(pidFile{PID: 123, Version: svc.UpdatedAt})
	if err != nil || strings.Contains(string(raw), "private-lease") {
		t.Fatal("接管文件包含停止授权")
	}
}
