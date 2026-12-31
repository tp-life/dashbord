// 工作流编辑只操作独立临时目录，不读取真实项目配置、不调用平台或执行工作流。
package projects

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestCIFileAccess 接收 t（*testing.T），无返回值。覆盖模板新建、覆盖授权、编辑时撤权以及工作树内的链接。
// 任何旧内容丢失、外部文件被读写、残留临时副本或冲突未被拦截都会使测试失败。
func TestCIFileAccess(t *testing.T) {
	dir := t.TempDir()
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "工作流编辑", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	router := chi.NewRouter()
	m.Mount(router)
	// 接收 method 和 path（string，方法及相对路径）、body（any，请求对象）和 want（int，期望状态码）。
	// 返回响应字符串。编码错误、意外状态或泄露外部正文立即失败。
	send := func(method, path string, body any, want int) string {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, "/projects-hub/"+p.ID+"/ci/"+path, bytes.NewReader(data)))
		if w.Code != want || strings.Contains(w.Body.String(), "外部正文") {
			t.Fatalf("工作流 %s %s 状态 %d，预期 %d，或泄露链接目标", method, path, w.Code, want)
		}
		return w.Body.String()
	}
	// 保存入口在访问文件前会拒绝空任务列表。两个版本共用有效的最小工作流，
	// 仅更换名称以区分落盘内容，确保冲突和撤权用例确实走到文件写入检查。
	const workflow = `on: push
jobs:
  check:
    runs-on: ubuntu-latest
    steps:
      - run: echo ok
`
	const first = "name: 原始版本\n" + workflow
	const second = "name: 新版本\n" + workflow
	send("POST", "templates/basic", map[string]string{"content": first}, 200)
	change := map[string]string{"content": second}
	send("POST", "templates/basic", change, 409)
	send("PUT", "local/missing.yml", change, 404)
	// 接收能力名称（string），首次核对通过，临时文件写完后撤权。返回当前授权状态，无错误，无计时等待。
	checks := 0
	m.hostAllows = func(capability string) bool {
		if capability == "projects.scripts" {
			checks++
		}
		return checks == 1
	}
	send("PUT", "local/ci.yml", change, 409)
	m.hostAllows = nil
	base := filepath.Join(dir, workflowsDir)
	if entries, err := os.ReadDir(base); err != nil || len(entries) != 1 || checks != 2 ||
		!strings.Contains(send("GET", "local/ci.yml", nil, 200), "原始版本") {
		t.Fatal("撤权后丢失原文件或未清理临时文件")
	}
	send("PUT", "local/ci.yml", change, 200)
	if !strings.Contains(send("GET", "local/ci.yml", nil, 200), "新版本") {
		t.Fatal("未能回读新版本")
	}
	outside := t.TempDir()
	target := filepath.Join(outside, "ci.yml")
	if err := os.WriteFile(target, []byte("外部正文"), 0600); err != nil {
		t.Fatal(err)
	}
	// 分别替换文件和父目录，列表、模板、编辑器均不得跟随链接。
	for _, pair := range [][2]string{{filepath.Join(base, "ci.yml"), target}, {base, outside}} {
		if err := os.Rename(pair[0], pair[0]+".saved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(pair[1], pair[0]); err != nil {
			t.Fatal(err)
		}
		send("GET", "templates", nil, 200)
		send("GET", "local/ci.yml", nil, 409)
		send("PUT", "local/ci.yml", change, 409)
		send("POST", "templates/basic", map[string]any{"overwrite": true, "content": second}, 409)
		if raw, err := os.ReadFile(target); err != nil || string(raw) != "外部正文" {
			t.Fatal("修改了工作树外文件")
		}
	}
}
