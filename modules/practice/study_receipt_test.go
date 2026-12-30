// 在临时库验证专注停点的身份核验、按原内容重发、跨日续学和计时去重，不依赖外部服务或其他业务模块。
package practice

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// TestStudyReceipt 接收测试上下文 t，无返回值。泄露密钥、重复计时或错误匹配旧停点时中止。
func TestStudyReceipt(t *testing.T) {
	_, st := openTestPracticeStore(t)
	owner := "原工作区"
	// 每次请求完成后才改变身份，无并发读写。复用同一临时库，确保仅凭已知操作号无法跨身份补交。
	now := time.Date(2026, 12, 29, 23, 58, 0, 0, time.UTC)
	m := Module{Store: st, Now: func() time.Time { return now }, DraftOwner: func(*http.Request) string { return owner }}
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
		r := httptest.NewRequest(method, "/practice/study-day"+query, &buf)
		r.Header.Set("X-Practice-Scope", scope)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("意外响应状态 %d，预期 %d", w.Code, status)
		}
		return w.Body.Bytes()
	}
	var data struct {
		Access *draftAccess  `json:"access"`
		Agenda domain.Agenda `json:"agenda"`
	}
	if json.Unmarshal(request("", "", nil, 200), &data) != nil || data.Access != nil {
		t.Fatal("普通日计划不可返回设备密钥")
	}
	if json.Unmarshal(request("?protect=1", "", nil, 200), &data) != nil || data.Access == nil || data.Access.Scope == "" || data.Access.Key == "" {
		t.Fatal("受保护视图未取得密钥")
	}
	scope, day := data.Access.Scope, data.Agenda.Day
	plan := domain.Plan{Budget: 30, Items: []domain.Task{{Kind: "manual", Ref: uuid.NewString(), Title: "停点重试", Minutes: 15}}}
	request("", scope, domain.StudyEvent{ID: uuid.NewString(), Day: day, Plan: &plan}, 200)
	if json.Unmarshal(request("", "", nil, 200), &data) != nil || data.Agenda.Plan == nil {
		t.Fatal("未能读取已采纳的计划")
	}
	session := uuid.NewString()
	focus := domain.Focus{Task: data.Agenda.Plan.Items[0], Mode: "free", Work: 15, Rest: 5}
	request("", scope, domain.StudyEvent{ID: session, Day: day, Focus: &focus}, 200)
	// 单独更新笔记时浏览器传 []，持久化时会省略空字段。原操作在跨日后仍须得到同一回执。
	point := map[string]any{"session": session, "spans": []domain.Span{}, "note": "暂停笔记", "done": false}
	body := map[string]any{"id": uuid.NewString(), "day": day, "point": point}
	owner = "另一个工作区"
	request("", scope, body, 403)
	owner = "原工作区"
	receipt := request("", scope, body, 200)
	start := now.Unix()
	now = now.Add(3 * time.Minute)
	owner = "另一个工作区"
	request("", scope, body, 403)
	owner = "原工作区"
	if !bytes.Equal(receipt, request("", scope, body, 200)) {
		t.Fatal("跨日重发没有匹配原停点")
	}
	point["note"] = ""
	request("", scope, body, 409)
	// 已开始的原会话允许隔日补交。重叠部分只计算一次，显式清空与无笔记字段有不同含义。
	for i := range 2 {
		body["id"] = uuid.NewString()
		from := start + int64(30*i)
		point["spans"] = []domain.Span{{From: from, To: from + 60}}
		point["visible"] = domain.Span{From: from, To: from + 72}
		point["done"] = i == 1
		if i == 1 {
			delete(point, "note")
		}
		if !bytes.Equal(request("", scope, body, 200), request("", scope, body, 200)) {
			t.Fatal("时间段重发不一致")
		}
		// 普通查询和已结束会话只返回时长。跨日会话仍可用当前身份获取续学区间。
		if bytes.Contains(request("", "", nil, 200), []byte(`"clock":`)) {
			t.Fatal("普通请求泄露续学区间")
		}
		protected := request("?protect=1", scope, nil, 200)
		if i == 0 {
			var result struct {
				Agenda domain.Agenda `json:"agenda"`
			}
			if json.Unmarshal(protected, &result) != nil || len(result.Agenda.Sessions) != 1 {
				t.Fatal("无法读取跨日续学区间")
			}
			clock := result.Agenda.Sessions[0].Clock
			if clock == nil || len(clock.Work) != 1 || clock.Work[0] != [2]int64{from, from + 60} ||
				len(clock.Visible) != 1 || clock.Visible[0] != [2]int64{from, from + 72} {
				t.Fatalf("跨日回执计时有误 %+v", clock)
			}
		} else if bytes.Contains(protected, []byte(`"clock":`)) {
			t.Fatal("结束后仍暴露续学区间")
		}
	}
	history, err := st.StudyHistory()
	if err != nil {
		t.Fatal(err)
	}
	agenda, err := domain.ReplayStudy(day, history)
	if err != nil || len(agenda.Sessions) != 1 {
		t.Fatalf("无法恢复原会话 %v", err)
	}
	got := agenda.Sessions[0]
	if !got.Done || got.Seconds != 90 || got.Note != "" || len(got.Notes) != 1 || got.Notes[0] != "暂停笔记" {
		t.Fatalf("计时或笔记历史失真 %+v", got)
	}
}
