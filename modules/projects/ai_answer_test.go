// 助手的最终响应只交给发起本轮确认的身份。模拟模型按顺序产生增量，便于精确复现回答返回前切换会话。
package projects

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/tp-life/workbench/ai"
)

// answerFixture 复用项目的模拟配置和请求记录。after 回调在最后一段文字生成后、处理器取回结果前执行。
type answerFixture struct {
	captureAI
	after func()
}

// Stream 接收 ctx（可取消上下文）、req（最终发送的模型消息）与 delta（增量接收函数）。
// 返回固定模型结果或请求取消错误。刻意拆开资料序号与标题，确保完整回答才会进入过滤和分段。
func (f *answerFixture) Stream(ctx context.Context, req ai.Request, delta func(string)) (ai.Result, error) {
	f.calls++
	f.last = req
	for _, part := range []string{"需要确认[资", "料2]\n【证据", "缺口】\n交付日期缺失\n【建议】\n查看计划[资料99]"} {
		if err := ctx.Err(); err != nil {
			return ai.Result{}, err
		}
		delta(part)
	}
	if f.after != nil {
		f.after()
	}
	return ai.Result{Model: f.model}, nil
}

// TestAssistantAnswerEvidence 接收 t（*testing.T 测试上下文），无返回值。资料顺序、预览与发送的正文、身份复核出现偏差时失败。
func TestAssistantAnswerEvidence(t *testing.T) {
	_, st := openTestProjectsStore(t)
	project, err := st.CreateProject(Project{Name: "回答范围"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: project.ID, Title: "待核实的任务"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	client := &answerFixture{captureAI: captureAI{model: "fixture"}}
	m.AI = client
	owner := "first"
	// DraftOwner 接收模拟 HTTP 请求，返回本次测试的当前身份，无异常。回调与模型串行执行，无共享并发写入。
	m.DraftOwner = func(*http.Request) string { return owner }
	// preview 接收 route（当前项目相对地址）和 input（本轮选择），返回一次性确认和实际预览内容。缺失确认立即失败。
	preview := func(route string, input any) (string, string) {
		t.Helper()
		got := aiPost(t, m, route+"/preview", input)
		var view struct{ Confirmation, Content string }
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &view) != nil || view.Confirmation == "" {
			t.Fatal(got.Code, got.Body)
		}
		return view.Confirmation, view.Content
	}
	route := project.ID + "/ai/ask"
	in := assistantInput{Project: true, Task: true, TaskID: task.ID, Question: "还需核实什么？"}
	token, content := preview(route, in)
	in.Confirmation = token
	got := aiPost(t, m, route, in)
	var answer struct {
		Inference, Gaps, Suggestion string
		Sources                     []assistantSource
	}
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &answer) != nil || answer.Inference != "需要确认[资料2]" || answer.Gaps != "交付日期缺失" || answer.Suggestion != "查看计划[资料99]" {
		t.Fatal("回答分段错误", got.Code, got.Body)
	}
	if len(answer.Sources) != 2 || answer.Sources[0].ID != project.ID || answer.Sources[1].ID != task.ID ||
		len(client.last.Messages) != 1 || client.last.Messages[0].Content != content || !strings.Contains(content, "资料 2 · task") {
		t.Fatal("伪造编号新增来源或发送材料与预览不符")
	}
	// 在模拟模型已经收到请求并生成文字时更换身份。无法撤回外发请求，但不能向新身份展示原文或候选。
	client.after = func() { owner = "second" }
	in.Confirmation, _ = preview(route, in)
	got = aiPost(t, m, route, in)
	if got.Code != 409 || strings.Contains(got.Body.String(), task.Title) || strings.Contains(got.Body.String(), answer.Gaps) || client.calls != 2 {
		t.Fatal("身份变化后仍返回回答或来源", got.Code)
	}
	owner = "first"
	route = project.ID + "/ai/report-polish"
	polish := polishInput{Field: "next", Text: "重新核实交付计划"}
	polish.Confirmation, _ = preview(route, polish)
	got = aiPost(t, m, route, polish)
	if got.Code != 409 || strings.Contains(got.Body.String(), answer.Gaps) || client.calls != 3 {
		t.Fatal("旧身份的候选被交给新会话", got.Code)
	}
}
