// 在同一个临时数据库上替换本机发行范围。只检查本模块的公开路由，不改动其他模块的配置或持久化数据。
package practice

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// TestExtensionRollout 接收测试上下文 t（*testing.T），无返回值。每次仅关闭一个扩展，核对路由与运行器的互相隔离。
// 若请求绕过停用限制、读不到原始作品、正常编辑被阻断或导航携带未知配置，立即终止。
func TestExtensionRollout(t *testing.T) {
	_, st := openTestPracticeStore(t)
	// host 接收本机开关字符串，返回新路由。每次装配均读取同一个学习库，不变更历史、导航或同步策略。
	host := func(raw string) http.Handler {
		m := &Module{Store: st, disabled: disabledExtensions(raw)}
		// 临时账号在重启前后不变，仅用于取得工作区权限，无外部请求。
		m.DraftOwner = func(*http.Request) string { return "rollout" }
		router := chi.NewRouter()
		m.Mount(router)
		return router
	}
	var scope string
	// call 接收路由、相对路径及可选命令，返回完整响应。空命令读取，写操作复用原工作区，编码失败即停止。
	call := func(router http.Handler, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/practice/"+path, bytes.NewReader(raw))
		req.Header.Set("X-Practice-Scope", scope)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	initial := host("")
	var access struct{ Scope string }
	if json.Unmarshal(call(initial, "language", nil).Body.Bytes(), &access) != nil || access.Scope == "" {
		t.Fatal("未取得工作区")
	}
	scope = access.Scope
	id := uuid.NewString()
	c := labCommand{Project: id, ID: id, Source: domain.LabSource{Language: "go", Title: "旧版作品", Files: []domain.LabFile{{Name: "main.go", Text: "旧稿"}}, Cases: []domain.LabCase{{Name: "手录"}}}}
	// 中止条件使用机器可识别的错误码，避免把字段错误或账号失效误判成停用生效。
	const disabled = "practice_extension_disabled"
	for _, test := range []struct {
		name, path string
		body       any
	}{
		{"algorithm", "training", map[string]string{"id": uuid.NewString(), "check_pattern": "weekly"}},
		{"job", "interviews/job-review", struct{}{}},
		{"architecture", "interviews/design-review", struct{}{}},
		{"english", "language", struct{}{}},
		{"subjects", "subjects", struct{}{}},
		{"research", "research", struct{}{}},
		{"research", "research/trace", struct{}{}},
		{"lab", "lab", c},
		{"lab", "lab/run", c},
		{"workshop", "lab/targets", struct{}{}},
		{"workshop", "lab", labCommand{Work: &domain.CacheWork{}}},
		{"workshop", "lab/run", labCommand{Work: &domain.CacheWork{}}},
		{"share", "share", map[string]string{"action": "export"}},
	} {
		router := host(" " + test.name + ",unknown," + test.name)
		var nav struct{ Disabled rollout }
		if json.Unmarshal(call(router, "navigation", nil).Body.Bytes(), &nav) != nil || len(nav.Disabled) != 1 || !nav.Disabled[test.name] {
			t.Fatal("导航与本机配置不一致", test.name, nav)
		}
		if w := call(router, test.path, test.body); w.Code != 409 || !strings.Contains(w.Body.String(), disabled) {
			t.Fatal(test.path, w.Code, w.Body.String())
		}
		if w := call(router, "training", nil); w.Code != 200 {
			t.Fatal("通用训练受阻", test.name, w.Code)
		}
	}
	// 逐种语言核对禁用执行、旧令牌和纯手录三条路径，不依赖本机是否已有容器镜像。
	for _, lang := range []string{"go", "javascript", "typescript", "python", "cpp", "java", "rust", "sql", "shell"} {
		router := host("lab." + lang)
		input := c
		input.ID = uuid.NewString()
		input.Project = input.ID
		input.Source.Language = lang
		input.Source.Files = []domain.LabFile{{Name: domain.LabEntry(lang), Text: "草稿"}}
		if w := call(router, "lab/run", input); w.Code != 409 || !strings.Contains(w.Body.String(), disabled) {
			t.Fatal(lang, w.Code, w.Body.String())
		}
		input.Token = "old"
		if w := call(router, "lab", input); w.Code != 409 || !strings.Contains(w.Body.String(), disabled) {
			t.Fatal(lang, w.Code, w.Body.String())
		}
		input.Token = ""
		if w := call(router, "lab", input); w.Code != 200 {
			t.Fatal("不能保存手录", lang, w.Body.String())
		}
	}
	if w := call(host("workshop"), "lab", c); w.Code != 200 {
		t.Fatal("关闭实战误伤自由实验", w.Body.String())
	}
	if w := call(host("lab"), "lab?project="+id, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "旧稿") {
		t.Fatal("未保留原始版本", w.Code)
	}
	if w := call(initial, "lab", c); w.Code != 200 {
		t.Fatal("重新开放后无法核对同号回执", w.Body.String())
	}
	if d := disabledExtensions("lab"); !d.allowTool("go") || d.allowTool("sql") || disabledExtensions("lab,workshop").allowTool("go") {
		t.Fatal("未按实战依赖限制探测")
	}
}
