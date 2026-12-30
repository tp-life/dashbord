// 宿主使用真实能力总线验证项目和部署各自的本地协议，不共享请求结构。
package contracts_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"

	"dashbord/internal/store"
	"dashbord/modules/deploy"
	"dashbord/modules/projects"
)

// TestProjectDeploymentProtocol 以 t（*testing.T）装配隔离的真实宿主。无返回值。
// 缺少提供方时不得回退至宿主仓储，摘要与计数不得返回发布凭据，切换功能立即生效。
func TestProjectDeploymentProtocol(t *testing.T) {
	st := openHostStore(t)
	enabled := true
	// 调用均在当前测试协程串行执行，闭包接收模块标识（string），返回项目开关，不产生错误。
	b := broker.New(func(id string) bool { return id != "projects" || enabled }, nil)
	ps := st.ProjectsStore()
	p, err := ps.CreateProject(projects.Project{Name: "服务", Slug: "app", LocalDir: "/private/worktree", GitAccountID: "private-account",
		DefaultEnvVars: []projects.EnvVar{{Key: "TEST", Value: "fixture-secret"}}, DefaultDockerConfig: projects.DockerConfig{BuildArgs: []projects.EnvVar{{Key: "ARG", Value: "fixture-build"}}},
		ArtifactMappings: []projects.ArtifactMapping{{Source: "bin", Target: "server", Executable: true}}, SharedPaths: []projects.SharedPathRule{{Path: "data", Mode: "seed_once"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ps.CreateProject(projects.Project{Name: "代码", Slug: "code", Kind: projects.ProjectKindCode}); err != nil {
		t.Fatal(err)
	}
	// 表和真实记录均已存在。没有总线时必须拒绝读取，不能自行创建一个允许读取配置的提供者。
	if _, err := st.DeployRecords().GetProject(p.ID); !broker.IsUnavailable(err) {
		t.Fatalf("无总线时仍可读取配置 %v", err)
	}
	st.SetModuleBroker(b)
	recs := st.DeployRecords()
	if _, err := recs.GetProject(p.ID); !broker.IsUnavailable(err) {
		t.Fatalf("无提供方仍取得项目 %v", err)
	}
	pm := projects.NewWithStore(ps)
	pm.RegisterCapabilities(b)
	dm := deploy.NewServer(recs, nil)
	dm.RegisterCapabilities(b)
	if n, err := recs.CountDeployProjects(); err != nil || n != 1 {
		t.Fatalf("服务数 %d %v", n, err)
	}
	view, err := recs.GetProject(p.ID)
	if err != nil || view.ID != p.ID || len(view.DefaultEnvVars) != 1 || view.DefaultEnvVars[0].Value != "fixture-secret" || len(view.DefaultDockerConfig.BuildArgs) != 1 || len(view.SharedPaths) != 1 || len(view.ArtifactMappings) != 1 || !view.ArtifactMappings[0].Executable {
		t.Fatalf("发布配置往返失败 %v", err)
	}
	if _, err := recs.GetProject("missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("未正确处理失效标识 %v", err)
	}
	raw, _ := json.Marshal(map[string]string{"op": "summary", "id": p.ID})
	reply, err := b.CallLocal(context.Background(), broker.BuiltinCaller("deploy"), "projects.deployment.v1", json.RawMessage(raw))
	data, ok := reply.([]byte)
	if err != nil || !ok || !strings.Contains(string(data), p.Name) || strings.Contains(string(data), "private") || strings.Contains(string(data), "fixture") || strings.Contains(string(data), "default_env_vars") {
		t.Fatalf("摘要越界或调用失败 %v", err)
	}
	if _, err := b.CallLocal(context.Background(), broker.BuiltinCaller("other"), "projects.deployment.v1", json.RawMessage(raw)); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatalf("非部署调用未拒绝 %v", err)
	}
	// 真实进程内调用使用 JSON 字节。提供者可继续识别旧参数，消费者不用引用另一模块的类型。
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	req, _ := json.Marshal(map[string]any{"path": dir, "dir_only": true})
	reply, err = b.CallLocal(context.Background(), broker.BuiltinCaller("projects"), "deploy.detect_project.v1", json.RawMessage(req))
	data, ok = reply.([]byte)
	var d projects.LocalDetectInfo
	if err != nil || !ok || json.Unmarshal(data, &d) != nil || d.ServiceType == "" || len(d.ArtifactMappings) == 0 {
		t.Fatalf("目录识别协议错误 %v", err)
	}
	// 已认证面板可传 caller_id。直接调用通用 HTTP 路由，确保声明相同调用者也不能获得本地消息。
	r := chi.NewRouter()
	b.Mount(r)
	for _, op := range []struct {
		id, caller string
		input      any
	}{
		{"projects.deployment.v1", "deploy", map[string]string{"op": "get", "id": p.ID}},
		{"projects.local_refs.v1", "codelab", map[string]string{"id": p.ID}},
		{"projects.names.v1", "assets", map[string][]string{"ids": {p.ID}}},
		{"deploy.detect_project.v1", "projects", map[string]string{"path": dir}},
	} {
		body, _ := json.Marshal(map[string]any{"capability": op.id, "caller_id": op.caller, "input": op.input})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/broker/v1/call", strings.NewReader(string(body))))
		if w.Code < 400 || strings.Contains(w.Body.String(), "/private/worktree") || strings.Contains(w.Body.String(), "fixture-secret") || strings.Contains(w.Body.String(), "artifact_mappings") {
			t.Fatalf("通用 HTTP 调用未隔离 %s %d", op.id, w.Code)
		}
	}
	enabled = false
	if _, err := recs.GetProject(p.ID); !broker.IsUnavailable(err) {
		t.Fatalf("停用后仍读取项目 %v", err)
	}
	if n, err := recs.CountDeployProjects(); err != nil || n != 0 {
		t.Fatalf("停用后概览未降级 %d %v", n, err)
	}
	enabled = true
	if _, err := recs.GetProject(p.ID); err != nil {
		t.Fatalf("重新启用后未恢复 %v", err)
	}
}
