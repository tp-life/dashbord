// 在临时库验证学习目标的草稿比较、身份切换与重复提交，不依赖外部服务或其他业务模块。
package practice

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// TestGoalDraftReceipt 接收测试上下文 t，无返回值。身份泄漏、重复修订、只读比较误写或冲突覆盖时中止。
func TestGoalDraftReceipt(t *testing.T) {
	_, st := openTestPracticeStore(t)
	owner := "原工作区"
	// 每次请求完成后才改变身份，无并发读写。复用同一临时库，确保仅凭已知操作号无法跨身份补交。
	m := Module{Store: st, DraftOwner: func(*http.Request) string { return owner }}
	router := chi.NewRouter()
	m.Mount(router)

	// request 接收查询串、身份范围、可选请求体和期望状态码，返回响应字节。缓存策略错误或状态不符立即失败。
	request := func(query, scope string, body any, status int) []byte {
		t.Helper()
		method := http.MethodGet
		var buf bytes.Buffer
		if body != nil {
			method = http.MethodPost
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
		r := httptest.NewRequest(method, "/practice/goals"+query, &buf)
		r.Header.Set("X-Practice-Scope", scope)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("意外响应状态 %d，预期 %d", w.Code, status)
		}
		return w.Body.Bytes()
	}
	var data struct {
		Access *draftAccess        `json:"access"`
		Items  []domain.Projection `json:"items"`
	}
	if json.Unmarshal(request("", "", nil, 200), &data) != nil || data.Access != nil {
		t.Fatal("普通列表不应返回本机密钥")
	}
	if json.Unmarshal(request("?protect=1", "", nil, 200), &data) != nil || data.Access == nil || data.Access.Scope == "" || data.Access.Key == "" {
		t.Fatal("未能取得当前工作区的保护材料")
	}
	scope := data.Access.Scope
	id := uuid.NewString()
	base := domain.Goal{Title: "学会并发", Subject: "Go", Minutes: 30, Status: "active", Criteria: "写出示例",
		Nodes: []domain.Node{{ID: "one", Title: "通道", Minutes: 10}}}
	create := application.GoalEdit{ID: id, Operation: id, Goal: base}
	owner = "另一个工作区"
	request("", scope, create, 403)
	owner = "原工作区"
	var receipt struct {
		Operation string `json:"operation"`
	}
	if json.Unmarshal(request("", scope, create, 200), &receipt) != nil || receipt.Operation != id {
		t.Fatal("创建回执与原始操作不匹配")
	}
	// current 接收预期修订条数，读取唯一目标投影。独立 GET 验证事务已提交，缺项或多写均报错。
	current := func(count int) domain.Projection {
		t.Helper()
		if json.Unmarshal(request("", "", nil, 200), &data) != nil || len(data.Items) != 1 || len(data.Items[0].History) != count {
			t.Fatalf("需要唯一目标和 %d 条修订", count)
		}
		return data.Items[0]
	}
	before := current(1)
	edit := application.GoalEdit{ID: id, Operation: uuid.NewString(), Version: before.Version, Goal: base}
	edit.Goal.Minutes = 50
	request("", scope, edit, 200)
	// 丢失创建回执后，另一台设备已经修订了目标。匹配原操作应优先于拒绝过期基线。
	request("", scope, create, 200)
	latest := current(2)
	draft := base
	draft.Title = "本机修改"
	preview := map[string]any{"id": id, "version": latest.Version, "base": base, "draft": draft}
	var result domain.Projection
	if json.Unmarshal(request("?compare=1", scope, preview, 200), &result) != nil || result.Version != latest.Version || result.Goal.Title != draft.Title || result.Goal.Minutes != 50 {
		t.Fatal("未保留两个独立字段")
	}
	draft.Minutes = 35
	preview["draft"] = draft
	request("?compare=1", scope, preview, 409)
	preview["version"] = before.Version
	request("?compare=1", scope, preview, 409)
	edit.Goal = draft
	request("", scope, edit, 409)
	edit.Operation = uuid.NewString()
	request("", scope, edit, 409)
	if current(2).Version != latest.Version {
		t.Fatal("预览或被拒操作产生了写入")
	}
}
