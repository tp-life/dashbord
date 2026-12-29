// 项目引用的宿主集成测试。只经授权能力与公开路由读写，项目和消费方各自持有自己的消息。
package contracts_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/modules/projects"

	"github.com/tp-life/workbench/broker"
)

// TestProjectReferenceScopes 接收 t（*testing.T）构造包含私有字段的项目，无返回值。
// 双向越权、目录外泄、错误的请求范围或提供方停用后仍能查到名称均使测试失败。
func TestProjectReferenceScopes(t *testing.T) {
	e := newHubEnv(t)
	p, err := e.pm.Store().CreateProject(projects.Project{Name: "选中项", LocalDir: "/private/checkouts", GitAccountID: "private-account"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pm.Store().CreateProject(projects.Project{Name: "其他项目", Slug: "other", LocalDir: "/other"}); err != nil {
		t.Fatal(err)
	}
	// call 接收调用者、能力名（string）和请求体（any），返回原始字节与调用错误，编码失败由测试报告。
	call := func(caller, id string, input any) ([]byte, error) {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		value, err := e.app.Broker().CallLocal(t.Context(), broker.BuiltinCaller(caller), id, json.RawMessage(raw))
		if err != nil {
			return nil, err
		}
		data, ok := value.([]byte)
		if !ok {
			t.Fatal("项目协议未返回 JSON 字节")
		}
		return data, nil
	}
	ids := map[string][]string{"ids": {p.ID, "missing", p.ID}}
	for _, tc := range []struct{ caller, cap string }{{"assets", "projects.local_refs.v1"}, {"codelab", "projects.names.v1"}, {"other", "projects.names.v1"}} {
		if _, err := call(tc.caller, tc.cap, ids); !errors.Is(err, broker.ErrCapabilityDenied) {
			t.Fatalf("错误放行 %s %v", tc.caller, err)
		}
	}
	raw, err := call("assets", "projects.names.v1", ids)
	var result struct {
		Names map[string]string `json:"names"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || len(result.Names) != 1 || result.Names[p.ID] != p.Name || strings.Contains(string(raw), "private") {
		t.Fatalf("名称范围或字段错误 %v", err)
	}
	if _, err := call("assets", "projects.names.v1", map[string]string{}); err == nil {
		t.Fatal("空名称查询不得变成全量导出")
	}
	if err := e.app.Features().Set("projects", false); err != nil {
		t.Fatal(err)
	}
	if _, err := call("assets", "projects.names.v1", ids); !broker.IsUnavailable(err) {
		t.Fatalf("提供者停用后仍有名称 %v", err)
	}
}

// TestProjectCheckoutImport 接收 t（*testing.T）和仅含本地配置的隔离 Git 目录，无返回值。
// 拒绝过期或串项请求，检查成功导入不会保存带认证参数的地址，能力停用后不得继续创建关联。
func TestProjectCheckoutImport(t *testing.T) {
	e := newHubEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "checkout")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	// 只初始化临时目录和虚构 origin，不发起克隆、推送或网络校验。
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://user:fixture-key@example.invalid/a/repo.git?token=fixture-key#part"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
	p, err := e.pm.Store().CreateProject(projects.Project{Name: "本机仓库", LocalDir: "~/checkout"})
	if err != nil {
		t.Fatal(err)
	}
	unbound, err := e.pm.Store().CreateProject(projects.Project{Name: "没有检出", Slug: "remote-only"})
	if err != nil {
		t.Fatal(err)
	}
	rec := e.do(t, http.MethodGet, "/api/codelab/projects-importable", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), p.ID) || strings.Contains(rec.Body.String(), unbound.ID) || strings.Contains(rec.Body.String(), "local_dir") || strings.Contains(rec.Body.String(), "fixture-key") {
		t.Fatalf("本机目录列表异常 %d", rec.Code)
	}
	// submit 按 body（字符串映射）走真实添加路由，返回值为空，状态与 want（int）不符或凭据泄露时失败。
	submit := func(body map[string]string, want int) {
		t.Helper()
		raw, _ := json.Marshal(body)
		got := e.do(t, http.MethodPost, "/api/codelab/repos", string(raw))
		if got.Code != want || strings.Contains(got.Body.String(), "fixture-key") {
			t.Fatalf("导入返回 %d，预期 %d", got.Code, want)
		}
	}
	submit(map[string]string{"project_id": p.ID, "local_dir": dir}, 400)
	submit(map[string]string{"project_id": "missing"}, 404)
	submit(map[string]string{"project_id": unbound.ID}, 404)
	submit(map[string]string{"project_id": " " + p.ID}, 400)
	valid := map[string]string{"project_id": p.ID}
	submit(valid, 200)
	rec = e.do(t, http.MethodGet, "/api/codelab/repos", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "https://example.invalid/a/repo.git") || strings.Contains(rec.Body.String(), "fixture-key") {
		t.Fatal("检出信息未按安全地址保存")
	}
	if err := e.app.Features().Set("projects", false); err != nil {
		t.Fatal(err)
	}
	submit(valid, 503)
	rec = e.do(t, http.MethodGet, "/api/codelab/projects-importable", "")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), dir) || !strings.Contains(rec.Body.String(), `"unavailable":true`) {
		t.Fatal("模块停用后仍返回了目录或未报告不可用")
	}
}
