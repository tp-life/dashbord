// 宿主只按公开 HTTP 消息验证两端装配，测试不读取其他模块的私有存储或引用业务类型。
package contracts_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestPracticeCalendarReservation 接收测试上下文，无返回值。验证预览无写入、冲突改选、确认幂等和缺少日程时仍能学习。
func TestPracticeCalendarReservation(t *testing.T) {
	e := newHubEnv(t)
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	// clock 无参数，返回固定时刻，便于两模块分别使用相同日界，无异常。
	clock := func() time.Time { return now }
	e.sm.SetClock(clock)
	e.sm.Loc = time.UTC
	e.pr.Now = clock
	// call 输入方法、路径、消息、期望状态码与可选输出，发送到宿主路由，无返回值。协议或状态不符时终止测试。
	call := func(method, path string, payload any, status int, out any) {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, "/api/practice/study-day"+path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.r.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s 得到 %d %s", method, path, w.Code, w.Body.String())
		}
		if out != nil && json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatalf("无法读取响应 %s", w.Body.String())
		}
	}
	day := map[string]string{"zone": "UTC", "date": "2026-12-29"}
	items := []map[string]any{}
	for _, title := range []string{"阅读私人材料", "整理错题"} {
		items = append(items, map[string]any{"kind": "manual", "ref": uuid.NewString(), "title": title, "minutes": 15})
	}
	call("POST", "", map[string]any{"day": day, "id": uuid.NewString(), "plan": map[string]any{"items": items, "budget": 30}}, 200, nil)
	var data struct {
		Calendar bool
		Agenda   struct {
			Version string
			Plan    struct{ Items []struct{ ID string } }
			Done    map[string]bool
		}
	}
	call("GET", "", nil, 200, &data)
	if !data.Calendar || len(data.Agenda.Plan.Items) != 2 {
		t.Fatalf("能力或计划未加载 %+v", data)
	}
	type reply struct {
		State string
		Slots []struct{ Start time.Time }
		Block string `json:"block_id"`
	}
	booking := map[string]any{"day": day, "version": data.Agenda.Version, "task": data.Agenda.Plan.Items[0].ID}
	var preview, first, second, conflict reply
	call("POST", "/calendar", booking, 200, &preview)
	if preview.State != "available" || len(preview.Slots) < 2 {
		t.Fatalf("缺少候选 %+v", preview)
	}
	start := preview.Slots[0].Start
	booking["start"] = start
	booking["confirm"] = true
	call("POST", "/calendar", booking, 200, &first)
	call("POST", "/calendar", booking, 200, &second)
	if first.State != "created" || second.State != "existing" || first.Block == "" || first.Block != second.Block {
		t.Fatalf("重复写入 %+v %+v", first, second)
	}
	booking["task"] = data.Agenda.Plan.Items[1].ID
	call("POST", "/calendar", booking, 200, &conflict)
	if conflict.State != "conflict" || len(conflict.Slots) == 0 || !conflict.Slots[0].Start.After(start) {
		t.Fatalf("未避让冲突 %+v", conflict)
	}
	if err := e.app.Features().Set("schedule", false); err != nil {
		t.Fatal(err)
	}
	call("POST", "/calendar", booking, 409, nil)
	call("GET", "", nil, 200, &data)
	if data.Calendar || len(data.Agenda.Done) != 0 || len(data.Agenda.Plan.Items) != 2 {
		t.Fatalf("日程停用影响学习事实 %+v", data)
	}
}
