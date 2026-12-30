// 宿主通过公开消息核对日程与学习的数据归属。全程使用临时宿主，不引用业务模块类型或访问私有表。
package contracts_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestPracticeCalendarCompletion 接收测试上下文 t（*testing.T），无返回值。标记时段完成只改变日程状态，不能产生学习记录。
// 在同一临时宿主使用两个独立公开接口，不跨模块加锁或共享事务。取回写入后的状态再检查，防止只验证了请求接收。
func TestPracticeCalendarCompletion(t *testing.T) {
	e := newHubEnv(t)
	// clock 无参数，固定共同的 UTC 日界，返回预约前的时间，不读取真实设备时间。
	clock := func() time.Time { return time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC) }
	e.sm.SetClock(clock)
	e.sm.Loc = time.UTC
	e.pr.Now = clock
	// request 接收方法 method、公开路径 path（string）、消息 payload 与响应指针 out（any），无返回值，协议不符立即停止。
	request := func(method, path string, payload, out any) {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, "/api/"+path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.r.ServeHTTP(w, r)
		if w.Code != 200 || out != nil && json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	const study = "practice/study-day"
	// 由公开题单生成真实任务键，不在宿主测试中复制学习模块的身份计算规则。
	var listID struct{ ID string }
	request("POST", "practice/lists", map[string]any{"name": "日程联验", "slugs": []string{"two-sum"}}, &listID)
	request("PUT", "practice/settings", map[string]any{"settings": map[string]any{"recommend_source": listID.ID, "daily_count": 1}}, nil)
	var initial struct {
		Agenda   struct{ Day map[string]string }
		Proposal struct{ Plan map[string]any }
	}
	request("GET", study+"?budget=25", nil, &initial)
	day := initial.Agenda.Day
	request("POST", study, map[string]any{"id": uuid.NewString(), "day": day, "plan": initial.Proposal.Plan}, nil)
	var saved struct {
		Agenda struct {
			Version string
			Plan    struct{ Items []struct{ ID string } }
		}
	}
	request("GET", study, nil, &saved)
	if len(saved.Agenda.Plan.Items) != 1 {
		t.Fatal(saved)
	}
	booking := map[string]any{"day": day, "version": saved.Agenda.Version, "task": saved.Agenda.Plan.Items[0].ID}
	var slots struct{ Slots []struct{ Start time.Time } }
	request("POST", study+"/calendar", booking, &slots)
	if len(slots.Slots) == 0 {
		t.Fatal("缺少可预约的时段")
	}
	booking["start"] = slots.Slots[0].Start
	booking["confirm"] = true
	var result struct {
		Block string `json:"block_id"`
	}
	request("POST", study+"/calendar", booking, &result)
	var list struct {
		Blocks []map[string]any `json:"time_blocks"`
	}
	request("GET", "schedule/time-blocks?date=2026-12-29", nil, &list)
	if len(list.Blocks) != 1 || result.Block == "" || list.Blocks[0]["id"] != result.Block {
		t.Fatal(list, result)
	}
	block := list.Blocks[0]
	block["status"] = "completed"
	var edited struct{ Status string }
	request("PUT", "schedule/time-blocks/"+result.Block, block, &edited)
	if edited.Status != "completed" {
		t.Fatal(edited)
	}
	var after struct {
		Agenda struct {
			Version  string
			Done     map[string]bool
			Sessions []any
		}
	}
	request("GET", study, nil, &after)
	var today struct {
		Count int `json:"daily_done"`
		Items []struct {
			Done bool `json:"done_today"`
		}
	}
	request("GET", "practice/today", nil, &today)
	if after.Agenda.Version != saved.Agenda.Version || len(after.Agenda.Done) != 0 || len(after.Agenda.Sessions) != 0 || len(today.Items) != 1 || today.Count != 0 || today.Items[0].Done {
		t.Fatal(after, today)
	}
}
