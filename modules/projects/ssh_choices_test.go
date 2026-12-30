// 验证项目候选接口的最小响应和执行时复核。独立仓储不装配部署模块，也不访问磁盘密钥。
package projects

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestProjectSSHKeyChoicesV1 接收 t（*testing.T），无返回值。泄漏底层错误、返回多余字段或失效后改用默认身份均使测试失败。
func TestProjectSSHKeyChoicesV1(t *testing.T) {
	_, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	r := chi.NewRouter()
	// 全局账号管理在项目关闭后仍可用。仅挂载这组路由，宿主的本机文件授权由服务端模式用例单独验证。
	m.MountUngated(r)
	// check 接收 status（int，预期状态码）和 body（string，非空时精确比对），无返回值。禁止浏览器持久缓存候选。
	check := func(status int, body string) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/ssh-key-choices/v1", nil))
		got := strings.TrimSpace(w.Body.String())
		if w.Code != status || w.Header().Get("Cache-Control") != "private, no-store" ||
			strings.Contains(got, "内部错误样本") || (body != "" && got != body) {
			t.Fatalf("候选响应不符合约定 %d %s", w.Code, got)
		}
	}
	check(503, "")
	var choices []SSHKeyChoiceV1
	err := errors.New("内部错误样本")
	// 接收请求上下文，按顺序模拟读取失败、空库和单项。所有调用串行执行，不共享真实凭据。
	st.hooks.SSHKeyChoicesV1 = func(context.Context) ([]SSHKeyChoiceV1, error) { return choices, err }
	var resolved string
	// 接收 id（string，选中标识），记录唯一解析对象并返回已删除错误，禁止在列举时请求材料。
	st.hooks.GetSSHKey = func(id string) (*SSHKeyMaterial, error) {
		resolved = id
		return nil, errors.New("已删除")
	}
	check(503, "")
	err = nil
	check(200, "[]")
	choices = []SSHKeyChoiceV1{{ID: "sample", Name: "本机样本"}}
	check(200, `[{"id":"sample","name":"本机样本"}]`)
	if resolved != "" {
		t.Fatal("候选查询读取了密钥材料")
	}
	if _, err := m.prepareGitExec(t.Context(), "git@example.invalid:team/demo.git", "", "sample", false); err == nil || resolved != "sample" {
		t.Fatal("执行时未按原标识拒绝失效密钥")
	}
}
