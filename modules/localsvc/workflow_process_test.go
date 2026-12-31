// 本机服务边界用例只使用本模块的登记和进程槽，不依赖项目模块或用户机器上的实际服务。
package localsvc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/tp-life/workbench"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/features"
	"github.com/tp-life/workbench/moduletest"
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
	// 无参回调模拟提供方已停用，固定返回拒绝，无错误。尚未受理的交回不能消费凭证。
	sup.workflowAllowed = func() bool { return false }
	if _, err := sup.releaseWorkflowProcess(t.Context(), svc, req); !errors.Is(err, errServiceChanged) || sp.lease != req.Lease {
		t.Fatal("停用期间交回了服务")
	}
	sup.workflowAllowed = nil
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

// TestWorkflowProviderAccess 接收 t（*testing.T），无返回值。只在临时宿主撤回本机服务权限，
// 验证取得启动槽后仍会核对权限和目录，失败应释放启动槽。任何一次误启动或误伤项目命令权限都令测试失败。
func TestWorkflowProviderAccess(t *testing.T) {
	m := newTestModule(t)
	caps := features.NewCapabilities(false, true)
	caps.Register("local.services", "本机服务", true, nil)
	caps.Register("projects.scripts", "项目命令", true, nil)
	_, h := moduletest.NewHost(t, m.ID(), workbench.WithCapabilities(caps))
	if err := m.Register(h); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "current")
	if err := os.Symlink(t.TempDir(), dir); err != nil {
		t.Fatal(err)
	}
	svc := &LocalService{ID: "temporary", Kind: LocalKindProcess, ProjectID: "p", Spec: LocalServiceSpec{Command: "exit 0", Cwd: dir}}
	target := workflowTarget(svc)
	if target == "" || !m.sup.canRunWorkflow(t.Context()) {
		t.Fatal("测试宿主未开放工作流委托")
	}
	// 读取登记的回调接收服务编号（string），返回同版快照或文件错误。在同步调用内切换状态，
	// 确保变更发生在端口检查之后、创建进程之前，避免用睡眠猜测竞态窗口。
	reads := 0
	m.sup.lookup = func(id string) (*LocalService, error) {
		if id != svc.ID {
			t.Fatal("读取了其他服务")
		}
		reads++
		if reads == 1 {
			// 无参探针返回不可用状态及原因，不抛错。重新登记会使宿主丢弃旧探测缓存。
			caps.Register("local.services", "本机服务", true, func() (features.CapStatus, string) {
				return features.CapUnavailable, "测试撤权"
			})
		} else {
			if err := os.Remove(dir); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(t.TempDir(), dir); err != nil {
				t.Fatal(err)
			}
		}
		return svc, nil
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if attempt == 2 {
			caps.Register("local.services", "本机服务", true, nil)
		}
		err := m.sup.startProcess(t.Context(), svc, "instance", "lease", target)
		if !errors.Is(err, errServiceChanged) || reads != attempt || !caps.Available("projects.scripts") {
			t.Fatalf("第 %d 次预检未拦截失效授权或目录，读取 %d 次，错误 %v", attempt, reads, err)
		}
	}
}

// TestWorkflowResidualGroup 接收 t（*testing.T），无返回值。以当前测试进程组模拟仍存活的子进程，
// 只允许零信号查询。不能证明整组退出时，预检与收尾均须失败，凭证也不能重放。
func TestWorkflowResidualGroup(t *testing.T) {
	group, err := syscall.Getpgid(os.Getpid())
	if err != nil || group <= 1 {
		t.Skip("当前环境没有可核对的普通进程组")
	}
	svc := &LocalService{ID: "residual", Kind: LocalKindProcess}
	// 用不存在的创建时间防止接管测试进程。模拟组长在收尾时退出，磁盘记录仍须能阻止重启后的重复启动。
	sp := &superProc{pid: group, created: -1, instance: "old", lease: "once", stopping: true, done: make(chan struct{})}
	sup := &supervisor{runDir: t.TempDir(), logDir: t.TempDir(), procs: map[string]*superProc{svc.ID: sp}}
	raw, err := json.Marshal(pidFile{PID: group, Created: sp.created})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sup.pidPath(svc.ID), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	sup.onExit(svc.ID, sp, nil, nil)
	if _, _, err := sup.workflowInstance(svc); !errors.Is(err, errServiceChanged) {
		t.Fatal("残留进程组被当成空闲服务")
	}
	req := workflowProcessRequest{Action: "keep", Instance: sp.instance, Lease: sp.lease}
	if _, err := sup.releaseWorkflowProcess(t.Context(), svc, req); !errors.Is(err, errServiceChanged) || sp.lease != "" {
		t.Fatal("未核实整组退出或仍可重放旧凭证")
	}
	next := &supervisor{runDir: sup.runDir, procs: map[string]*superProc{}}
	next.Adopt([]LocalService{*svc})
	if next.Status(svc.ID).State != StateFailed {
		t.Fatal("重启后丢失了待核对的进程组")
	}
	if _, _, err := next.workflowInstance(svc); !errors.Is(err, errServiceChanged) {
		t.Fatal("重启接管后允许了重复启动")
	}
}
