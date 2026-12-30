// 使用内核正式的模型客户端向环回地址发送虚构资料。仅捕获本次请求，不读取用户配置、不调用外部模型。
package projects

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tp-life/workbench/ai"
)

// TestAssistantHTTPDisclosure 接收 t（*testing.T），无返回值。预览触发 HTTP、换账号复用确认、材料不一致或凭据泄露均失败。
// 真实客户端负责组装 HTTP 和消费事件流，测试服务只认可预期地址、模拟凭据和单次对话协议。
func TestAssistantHTTPDisclosure(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "出站核对", Description: "这是选中的项目说明\nTOKEN=private-fixture\n/Users/fixture/private"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "未选择的任务", Description: "未授权详情"})
	if err != nil {
		t.Fatal(err)
	}
	const first = "fixture-account-one"
	const second = "fixture-account-two"
	var calls atomic.Int32
	// 只通过单槽通道交付唯一请求。重复调用直接返回错误，避免测试失败时处理器等待无人接收的第二条消息。
	received := make(chan []byte, 1)
	// 接收 w（HTTP 响应）和 r（模型请求），无返回值。请求越界或认证错误只返回状态码，不记录材料和认证头。
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) != 1 || r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/chat/completions" ||
			r.Header.Get("Authorization") != "Bearer "+first || r.Header.Get("Cookie") != "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<16))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		received <- raw
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"model\":\"local-fixture\",\"choices\":[{\"delta\":{\"content\":\"已核对[资料1]\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer endpoint.Close()
	m := NewWithStore(st)
	settings := fixedAISettings{cfg: ai.Settings{Provider: ai.ProviderOpenAI, Model: "local-fixture", APIKey: first, BaseURL: endpoint.URL + "/v1"}}
	m.AI = ai.New(&settings)
	route := p.ID + "/ai/ask"
	in := assistantInput{TaskID: task.ID, Project: true, Question: "说明的范围？"}
	// preview 无参数，返回外发系统指令和用户正文。预览必须完全本地生成，确认标识留给随后的发送。
	preview := func() (string, string) {
		t.Helper()
		in.Confirmation = ""
		w := aiPost(t, m, route+"/preview", in)
		var reply struct{ Confirmation, Content, System string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Confirmation == "" || reply.System == "" ||
			!strings.Contains(reply.Content, "这是选中的项目说明") || calls.Load() != 0 ||
			strings.Contains(w.Body.String(), first) || strings.Contains(w.Body.String(), endpoint.URL) {
			t.Fatal("预览不完整或提前产生外发", w.Code)
		}
		in.Confirmation = reply.Confirmation
		return reply.System, reply.Content
	}
	preview()
	// 设置只在两个同步请求之间修改。即使提供方、地址和模型完全相同，也禁止原确认改用另一份凭据。
	settings.cfg.APIKey = second
	if got := aiPost(t, m, route, in); got.Code != http.StatusConflict || calls.Load() != 0 {
		t.Fatal("换账号后仍能发送", got.Code)
	}
	settings.cfg.APIKey = first
	system, content := preview()
	got := aiPost(t, m, route, in)
	if got.Code != 200 || calls.Load() != 1 || !strings.Contains(got.Body.String(), "已核对") || strings.Contains(got.Body.String(), first) {
		t.Fatal("确认后的模型调用次数或交付内容异常", got.Code)
	}
	raw := <-received
	var wire struct {
		Model    string
		Messages []struct{ Role, Content string }
		Stream   bool
		Tools    json.RawMessage
	}
	if json.Unmarshal(raw, &wire) != nil || wire.Model != settings.cfg.Model || !wire.Stream || len(wire.Tools) != 0 ||
		len(wire.Messages) != 2 || wire.Messages[0].Role != "system" || wire.Messages[0].Content != system ||
		wire.Messages[1].Role != "user" || wire.Messages[1].Content != content {
		t.Fatal("实际发送的模型、指令或资料与预览不一致")
	}
	for _, hidden := range []string{first, second, "private-fixture", "/Users/fixture", task.ID, task.Title, task.Description, p.ID, in.Confirmation} {
		if strings.Contains(string(raw), hidden) {
			t.Fatal("请求体包含未授权资料或本机标识")
		}
	}
}
