// 本机打开路径回归。只在临时目录内验证解析和旧绑定拒绝，不启动应用或探测真实桌面。
package projects

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestProjectOpenerTarget 接收 t（测试上下文），无返回值。路径失效、跨目录链接和单文件越界必须在启动前拒绝。
func TestProjectOpenerTarget(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "readme.md")
	if err := os.WriteFile(file, []byte("demo"), 0600); err != nil {
		t.Fatal(err)
	}
	dir, target, err := openerTarget(root, "readme.md", "code")
	if err != nil || filepath.Join(dir, "readme.md") != target {
		t.Fatalf("项目内文件定位错误 %q %q %v", dir, target, err)
	}
	if _, _, err := openerTarget(file, "readme.md", "code"); err == nil {
		t.Fatal("单文件绑定被当作目录")
	}
	if _, _, err := openerTarget(root, "missing", "code"); err == nil {
		t.Fatal("已消失的目标不应交给编辑器新建")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "outside")); err != nil {
		t.Skipf("当前系统不允许符号链接 %v", err)
	}
	if _, _, err := openerTarget(root, "outside", "code"); err == nil {
		t.Fatal("接受了项目外部的符号链接")
	}
}

// TestProjectOpenRejectsReboundPath 接收 t（测试上下文），无返回值。过期页面必须收到冲突提示，不依赖图形会话。
func TestProjectOpenRejectsReboundPath(t *testing.T) {
	_, st := openTestProjectsStore(t)
	project, err := st.CreateProject(Project{Name: "demo", LocalDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	NewWithStore(st).mountOpeners(router)
	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"opener":"invalid","expected_local_dir":"/previous"}`)
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/projects-hub/"+project.ID+"/open", body))
	if rec.Code != http.StatusConflict {
		t.Fatalf("旧绑定未被拒绝 %d %s", rec.Code, rec.Body.String())
	}
}
