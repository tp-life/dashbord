// 归档核对用例只使用隔离项目库、本地模拟运行与版本化服务消息。不会执行进程或访问其他业务模块。
package projects

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestArchiveReadScopes 接收 t（测试上下文），无返回值。运行重复、跨目录复用、跨权限取数或未授权内容进入预览时失败。
func TestArchiveReadScopes(t *testing.T) {
	_, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	p, err := st.CreateProject(Project{Name: "归档项目", LocalDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	archived := true
	if _, err := st.UpdateProjectMeta(p.ID, ProjectMeta{Archived: &archived}); err != nil {
		t.Fatal(err)
	}
	// 模拟运行只在同步请求之间变化。重复索引和旧绑定均不能导致重复统计，不启动真实后台观察器。
	add := func(id string) *ScriptRun {
		r := &ScriptRun{binding: p.LocalDir, RunInfo: RunInfo{ProjectID: p.ID, ID: "private-" + id, Name: "private-name", Command: "private-command", StartedAt: time.Now(), Status: "running"}}
		m.runs.byID[r.ID] = r
		m.runs.list[p.ID] = append(m.runs.list[p.ID], r, r)
		return r
	}
	cmd := add("cmd")
	add("ci").LocalCI = "push"
	add("finished").Status = "success"
	add("previous").binding = "private-old-directory"
	add("other").ProjectID = "private-project"
	add("owned").WorkflowOwner = p.ID
	add("delegated").WorkflowOwner = "private-project"
	m.workflows.jobs = map[string]workflowJob{"private-job": {owner: p.ID}, "private-other": {owner: "private-project"}}
	owner := "reader-A"
	// 接收本次请求（*http.Request），返回模拟工作台身份。身份变化只发生在串行请求之间，无错误。
	m.DraftOwner = func(*http.Request) string { return owner }
	reportRange := reportRequest{Kind: "archive", Zone: "UTC", Day: "2026-12-29", End: "2026-12-30"}
	version := readReportPreview(t, m, p.ID, reportRange).ArchiveRevision
	router := chi.NewRouter()
	m.Mount(router)
	// read 接收 source（受限路由后缀）、want（预期状态），返回只读样本，错误返回空样本。泄露标识、名称或命令即失败。
	read := func(source string, want int) archiveObservation {
		t.Helper()
		w := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/reports/"+source, nil)
		if version != "" {
			request.Header.Set("X-Project-Archive", version)
		}
		router.ServeHTTP(w, request)
		var sample archiveObservation
		if w.Code != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), p.LocalDir) {
			t.Fatal(w.Code, w.Body.String())
		}
		if want != 200 && (strings.Contains(w.Body.String(), `"commands"`) || strings.Contains(w.Body.String(), `"services"`)) {
			t.Fatal("失效窗口收到设备统计", w.Body.String())
		}
		if want == 200 && (json.Unmarshal(w.Body.Bytes(), &sample) != nil || sample.Project != p.ID || sample.Observed.IsZero()) {
			t.Fatal(w.Body.String())
		}
		return sample
	}
	sample := read("active", 200)
	counts := sample.Commands
	if sample.Services != nil || counts == nil || counts.Scripts != 1 || counts.LocalCI != 1 || counts.Workflows != 1 || counts.Delegated != 1 {
		t.Fatal(sample)
	}
	cmd.FinishedAt = &cmd.StartedAt
	read("active", 409)
	cmd.Status = "success"
	if result := read("active", 200); result.Commands == nil || result.Commands.Scripts != 0 {
		t.Fatal(result)
	}
	read("services", 409)
	m.Broker = broker.New(func(string) bool { return true }, func() bool { return false })
	var calls atomic.Int32
	var revoked, restore atomic.Bool
	// 模拟能力接收调用上下文、内置调用身份和原生请求，返回计数或拒绝。原子标识让能力线程安全读取撤权状态。
	err = m.Broker.ProvideWithLocal("local", module.CapabilitySpec{ID: localProjectImpactV1, Visibility: "compiled_only", Effect: "read"}, nil,
		func(_ context.Context, caller broker.Caller, arg any) (any, error) {
			calls.Add(1)
			// 能力返回前完成一次恢复。原工作台即使仍有权限也不能采纳旧统计。
			if restore.Load() {
				st.restoreEpoch.Add(2)
			}
			raw, ok := arg.(json.RawMessage)
			var req struct {
				ID string `json:"project_id"`
			}
			if revoked.Load() || !caller.Internal || caller.ID != "projects" || !ok || json.Unmarshal(raw, &req) != nil || req.ID != p.ID {
				return nil, broker.ErrCapabilityDenied
			}
			return json.Marshal(map[string]any{"project_id": p.ID, "total": 2, "running": 1, "building": 1, "unknown": 1, "ignored": "private-details"})
		})
	if err != nil {
		t.Fatal(err)
	}
	for _, verify := range []bool{false, true} {
		w := aiPost(t, m, p.ID+"/reports/preview", reportRequest{Kind: "archive", Zone: "UTC", Day: "2026-12-29", End: "2026-12-30", VerifyOnly: verify})
		if w.Code != 200 || calls.Load() != 0 || strings.Contains(w.Body.String(), "private-") || strings.Contains(w.Body.String(), `"commands"`) || strings.Contains(w.Body.String(), `"services"`) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	owner = "reader-B"
	read("active", 409)
	read("services", 409)
	owner = "reader-A"
	version = ""
	read("services", 409)
	version = readReportPreview(t, m, p.ID, reportRange).ArchiveRevision
	if calls.Load() != 0 {
		t.Fatal("失效窗口触发了服务采样")
	}
	services := read("services", 200)
	if services.Services == nil || services.Services.Unknown != 1 || services.Services.Building != 1 || services.Commands != nil {
		t.Fatal(services)
	}
	restore.Store(true)
	read("services", 409)
	read("active", 409)
	restore.Store(false)
	version = readReportPreview(t, m, p.ID, reportRange).ArchiveRevision
	revoked.Store(true)
	read("services", 409)
	if calls.Load() != 3 {
		t.Fatal("发生隐式探测或重试", calls.Load())
	}
}
