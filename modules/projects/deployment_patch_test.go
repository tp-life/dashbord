// 项目配置接口的版本兼容用例。通过模块自有路由和临时项目库验证字段归属。
package projects

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestDeploymentPatchCompatibility 接收 t（*testing.T，管理项目临时库），无返回值。
// 缺少版本仍可写、受保护字段被旧请求修改、部分提交丢失变量或空集合未能清空时失败。
func TestDeploymentPatchCompatibility(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "旧名称", Description: "旧说明", LocalDir: t.TempDir(), Kind: ProjectKindCode,
		DefaultEnvVars:      []EnvVar{{Key: "ONE", Value: "fixture"}},
		DefaultDockerConfig: DockerConfig{Image: "first", BuildArgs: []EnvVar{{Key: "BUILD", Value: "fixture"}}, Ports: []string{"8080"}}})
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	NewWithStore(st).Mount(r)
	// put 接收 prefix（接口前缀）、body（请求字段）和 status（预期状态）。无返回值，失败时只报告状态。
	put := func(prefix string, body map[string]any, status int) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, prefix+p.ID, bytes.NewReader(raw)))
		if w.Code != status {
			t.Fatalf("%s 返回 %d，期望 %d", prefix, w.Code, status)
		}
	}
	// read 无参数，返回当前项目，读取失败时终止，避免把变量写入日志。
	read := func() *Project {
		t.Helper()
		got, err := st.GetProject(p.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	const legacy = "/projects/"
	const versioned = "/projects-hub/deployment/v1/"
	put(legacy, map[string]any{"name": "缺版本"}, 428)
	put(legacy, map[string]any{"updated_at": p.UpdatedAt, "name": "不应写入", "default_env_vars": []EnvVar{}}, 409)
	put(legacy, map[string]any{"updated_at": p.UpdatedAt, "description": ""}, 200)
	put(legacy, map[string]any{"updated_at": p.UpdatedAt, "name": "过时版本"}, 409)
	got := read()
	if got.Description != "" || got.Name != p.Name || got.Kind != ProjectKindCode || got.LocalDir != p.LocalDir || len(got.DefaultEnvVars) != 1 {
		t.Fatal("旧端补丁改变了保护字段或未能清空说明")
	}
	put(versioned, map[string]any{"updated_at": got.UpdatedAt, "default_docker_config": map[string]any{"image": "second", "build_args": nil}}, 200)
	got = read()
	cfg := got.DefaultDockerConfig
	if got.Kind != ProjectKindDeploy || got.LocalDir != p.LocalDir || cfg.Image != "second" || len(cfg.Ports) != 1 || len(cfg.BuildArgs) != 1 || cfg.BuildArgs[0].Value != "fixture" || len(got.DefaultEnvVars) != 1 {
		t.Fatal("缺省字段或嵌套配置丢失")
	}
	// 更换变量名称但省略值，不应从上一版相同位置继承内容。空数组代表明确清除。
	put(versioned, map[string]any{"updated_at": got.UpdatedAt, "default_env_vars": []map[string]string{{"key": "TWO"}}, "default_docker_config": map[string]any{"build_args": []EnvVar{}}}, 200)
	got = read()
	if len(got.DefaultEnvVars) != 1 || got.DefaultEnvVars[0].Value != "" || len(got.DefaultDockerConfig.BuildArgs) != 0 {
		t.Fatal("替换集合时继承了原凭据")
	}
}
