// 目录与详情协议回归仅使用项目模块临时库，避免依赖其他业务模块或本机凭据。
package projects

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestSummaryIndependentOfDetail 接收 t（测试上下文），无返回值。验证损坏配置只影响本项目详情，
// 摘要不读取私有字段，旧列表仍维持原有的完整读取与失败语义。
func TestSummaryIndependentOfDetail(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	ok, err := st.CreateProject(Project{Name: "可用", Kind: ProjectKindCode, BuildCommand: "private-command"})
	if err != nil {
		t.Fatal(err)
	}
	bad, err := st.CreateProject(Project{Name: "损坏", Kind: ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	// 单连接夹具模拟旧版损坏的加密列和未经清理的工作区信息。各行独立，无并发写入或事务要求。
	if _, err = st.db.Exec(`UPDATE projects_items SET default_env_vars_json='private-corrupt',
		repo_remote='https://user:private-token@github.com/org/app.git?key=private-key',
		git_cache_json='{"is_repo":true,"head_author":"private-author","error":"private-output","branch":"main"}'
		WHERE id=?`, bad.ID); err != nil {
		t.Fatal(err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	NewWithStore(st).Mount(r)
	// get 接收 path（当前模块相对路径）和 want（预期状态码），返回响应正文。泄露服务端错误或允许缓存时失败。
	get := func(path string, want int) string {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/"+path, nil))
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("状态或缓存策略错误 %s %d", path, w.Code)
		}
		// 计时只允许固定名称与非负毫秒值。禁止把样本名称、目录或查询语句写入响应头。
		if path == "list-page?view=summary" {
			if ok, _ := regexp.MatchString(`^project_read;dur=[0-9]+\.[0-9]{3}$`, w.Header().Get("Server-Timing")); !ok {
				t.Fatal("目录读取耗时缺失或携带额外信息")
			}
		}
		return w.Body.String()
	}
	body := get("list-page?view=summary", http.StatusOK)
	for _, field := range []string{"private-", "build_command", "default_env_vars", "default_docker_config", "git_account_id", "links", "artifact_mappings"} {
		if strings.Contains(body, field) {
			t.Fatal("摘要越界", field)
		}
	}
	var page listPage[projectSummary]
	if err := json.Unmarshal([]byte(body), &page); err != nil || len(page.Items) != 2 || page.Revision == "" {
		t.Fatal(err)
	}
	found := false
	for _, item := range page.Items {
		if item.ID == bad.ID {
			found = item.Git != nil && item.Git.Branch == "main" && item.Git.Error != "" && item.RepoRemote == "https://github.com/org/app.git"
		}
	}
	if !found {
		t.Fatal("损坏配置阻断了摘要或安全的仓库信息")
	}
	if !strings.Contains(get(ok.ID+"/detail", http.StatusOK), "private-command") {
		t.Fatal("单项配置缺失")
	}
	if strings.Contains(get(bad.ID+"/detail", http.StatusServiceUnavailable), "private-") {
		t.Fatal("错误回显项目配置")
	}
	get("missing/detail", http.StatusNotFound)
	get("list-page", http.StatusServiceUnavailable)
	get("list-page?view=unknown", http.StatusBadRequest)
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
