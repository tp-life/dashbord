// 部署概览样本使用独立的部署数据库、进程内能力消息和本机运行证据，不执行网络探测或发布。
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"

	"dashbord/modules/deploy/deploytest"
	"dashbord/modules/deploy/domain/delivery"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	deploystore "dashbord/modules/deploy/store"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// overviewSource 是部署端本地协议替身。按申请标识生成最小展示消息，计时覆盖总线编解码，不包含其他业务模块数据库。
type overviewSource struct {
	names map[string]string
	calls int
}

// summaries 接收 ctx（总线期限）、caller（内置身份）及 arg（请求消息），返回倒序摘要或协议错误。
// 故意打乱项目顺序以确认列表按标识匹配，任何逐项查询或重复标识均使样本失效。
func (s *overviewSource) summaries(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	s.calls++
	raw, ok := arg.(json.RawMessage)
	var q struct {
		Op  string
		IDs []string
	}
	if !ok || caller.ID != "deploy" || json.Unmarshal(raw, &q) != nil || q.Op != "summaries" || len(q.IDs) != len(s.names) {
		return nil, errors.New("部署概览没有按批次申请摘要")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	items := make([]map[string]string, 0, len(q.IDs))
	seen := make(map[string]bool, len(q.IDs))
	for _, id := range slices.Backward(q.IDs) {
		if s.names[id] == "" || seen[id] {
			return nil, errors.New("部署概览项目范围异常")
		}
		seen[id] = true
		items = append(items, map[string]string{"id": id, "name": s.names[id], "slug": s.names[id], "service_type": "frontend"})
	}
	return json.Marshal(map[string]any{"projects": items})
}

// overviewSample 接收 t（测试环境）与 n（四的倍数，最多五百），返回只读服务、摘要计数器和各实例预期类别。
// 逐项创建由部署仓储管理事务。全部写入完成后装配只读端口，避免把造数和连接初始化计入概览耗时。
func overviewSample(t *testing.T, n int) (*Server, *overviewSource, map[string]int) {
	t.Helper()
	st := deploytest.Open(t)
	host, err := st.CreateHost(deploymodel.HostInput{Name: "sample", Host: "192.0.2.15", Username: "sample"})
	if err != nil {
		t.Fatal(err)
	}
	src := &overviewSource{names: map[string]string{}}
	deps := make([]deploymodel.Deployment, 0, n)
	for i := 0; i < n; i++ {
		p, err := st.CreateProject(records.Project{Name: fmt.Sprintf("service-%03d", i), ServiceType: "frontend"})
		if err != nil {
			t.Fatal(err)
		}
		src.names[p.ID] = p.Name
		d, err := st.CreateDeployment(deploymodel.Deployment{ProjectID: p.ID, HostID: host.ID, ProcessMode: "static"})
		if err != nil {
			t.Fatal(err)
		}
		deps = append(deps, *d)
	}
	// enabled 接收模块标识（字符串），只允许两个协议参与方，无错误。测试宿主没有外部扩展。
	enabled := func(id string) bool { return id == "projects" || id == "deploy" }
	b := broker.New(enabled, nil)
	const capability = "projects.deployment.v1"
	b.DeclareConsumer("deploy", capability)
	if err := b.ProvideWithLocal("projects", module.CapabilitySpec{ID: capability, Visibility: "compiled_only", Effect: "read"}, nil, src.summaries); err != nil {
		t.Fatal(err)
	}
	reader := records.NewProjectReader(b)
	st.Deploy = deploystore.NewStore(st.Kernel, deploystore.Hooks{ProjectSummaries: reader.Summaries})
	server := &Server{Store: st}
	server.recovery.entries = make(map[string]*recoveryEntry)
	kinds := make(map[string]int, n)
	// 分开构造四类证据。维护授权只存在本次服务对象中，未启动后台任务，无并发修改名册的协程。
	now := time.Now().UTC()
	for i, d := range deps {
		kinds[d.ID] = i % 4
		switch i % 4 {
		case 0, 3:
			if err := st.RecordInspection(d, delivery.Inspection{Started: now, Reachable: i%4 == 3, Status: "running"}, "样本"); err != nil {
				t.Fatal(err)
			}
		case 1:
			permit, ok := delivery.AuthorizeRecovery(now, time.Minute, 30*time.Minute, true)
			if !ok || !permit.Pause(now) {
				t.Fatal("无法建立维护样本")
			}
			server.recovery.entries[d.ID] = &recoveryEntry{permit: permit}
		case 2:
			if _, err := st.CreateRelease(deploymodel.Release{DeploymentID: d.ID, Action: "deploy", Status: "unverified", StartedAt: now.Add(-time.Minute), FinishedAt: &now}); err != nil {
				t.Fatal(err)
			}
		}
	}
	return server, src, kinds
}

// readOverviewSample 接收 server（样本服务）、src（摘要计数器）和 kinds（预期状态），返回处理耗时与校验错误。
// 只计概览处理和响应编码，解码与逐条核对均在计时之外。失败请求仍须记录耗时。
func readOverviewSample(server *Server, src *overviewSource, kinds map[string]int) (time.Duration, error) {
	before := src.calls
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/overview", nil)
	start := time.Now()
	server.handleOverview(w, r)
	elapsed := time.Since(start)
	var view struct {
		Deployments []struct {
			deploymodel.Deployment
			RouteKey string `json:"route_key"`
		}
		Signals  map[string]delivery.RuntimeSignal
		Recovery map[string]delivery.Recovery
		Count    int `json:"projects_count"`
		Running  int `json:"running_deps"`
		Stopped  int `json:"stopped_deps"`
		Failed   int `json:"failed_deps"`
		Unknown  int `json:"unknown_deps"`
	}
	if w.Code != http.StatusOK || src.calls-before != 1 || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Count != len(kinds) || len(view.Deployments) != len(kinds) || len(view.Signals) != len(kinds) || len(view.Recovery) != len(kinds)/4 {
		return elapsed, fmt.Errorf("概览异常 HTTP=%d 摘要调用=%d 实例=%d 证据=%d 维护=%d", w.Code, src.calls-before, len(view.Deployments), len(view.Signals), len(view.Recovery))
	}
	// 仅最后一类有可达且运行的证据。离线、维护和交付待核实均不足以证明停止。
	if view.Running != len(kinds)/4 || view.Unknown != len(kinds)-view.Running || view.Failed != 0 || view.Stopped != 0 {
		return elapsed, errors.New("概览误把缺失的进程证据计入运行、失败或停止")
	}
	seen := make(map[string]bool, len(kinds))
	for _, d := range view.Deployments {
		kind, found := kinds[d.ID]
		signal, ok := view.Signals[d.ID]
		if !found || !ok || seen[d.ID] || d.RouteKey == "" || d.ProjectName == "" || d.ProjectName != src.names[d.ProjectID] {
			return elapsed, errors.New("实例或项目摘要串项")
		}
		seen[d.ID] = true
		if kind == 0 && (signal.CheckedAt == nil || signal.Reachable || signal.Status != "unknown") ||
			kind == 1 && view.Recovery[d.ID].State != "maintenance" ||
			kind == 2 && signal.Unverified != 1 ||
			kind == 3 && (!signal.Reachable || signal.Status != "running") {
			return elapsed, fmt.Errorf("实例状态与第 %d 类证据不一致", kind)
		}
	}
	return elapsed, nil
}

// TestDeploymentOverviewBatch 接收 t（测试环境），无返回值。若四类状态错配或额外申请项目摘要则失败。
func TestDeploymentOverviewBatch(t *testing.T) {
	server, src, kinds := overviewSample(t, 4)
	if _, err := readOverviewSample(server, src, kinds); err != nil {
		t.Fatal(err)
	}
}

// TestDeploymentOverviewLoad 接收 t（测试环境），按开关采集五百个实例的首读与一百次热读。无返回值，任何错配单列报错。
func TestDeploymentOverviewLoad(t *testing.T) {
	if os.Getenv("PROJECTS_DEPLOY_SAMPLE") != "1" {
		t.Skip("阶段联验才生成五百个部署实例")
	}
	server, src, kinds := overviewSample(t, 500)
	var samples []time.Duration
	failed := 0
	for i := -1; i < 100; i++ {
		elapsed, err := readOverviewSample(server, src, kinds)
		if i < 0 {
			t.Logf("first=%s", elapsed)
		} else {
			samples = append(samples, elapsed)
		}
		if err != nil {
			failed++
			t.Errorf("sample=%d err=%v", i, err)
		}
	}
	t.Logf("raw=%v", samples)
	slices.Sort(samples)
	t.Logf("p50=%s p95=%s max=%s batches=%d failures_including_first=%d", samples[49], samples[94], samples[99], src.calls, failed)
}
