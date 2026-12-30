// 路线交换测试走正式接口和临时数据库。整包回滚、重试及保护点读取须共享真实事务与身份检查。
package practice

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// TestRouteExchange 接收测试上下文，无返回值。越权、个人字段泄露、损坏文件、旧版本覆盖或失败后残留写入均终止测试。
func TestRouteExchange(t *testing.T) {
	wb, s := openTestPracticeStore(t)
	// 测试身份由临时库独占，接收请求后返回固定账号，不访问真实用户数据。
	m := Module{Store: s, DraftOwner: func(*http.Request) string { return "course" }}
	access, err := m.accessFor(httptest.NewRequest("GET", "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	// call 接收范围、请求与期望状态，返回接口结果。所有失败消息都必须屏蔽数据库内部细节。
	call := func(scope string, q routeRequest, status int) application.RouteResult {
		t.Helper()
		raw, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/practice/goals/exchange", bytes.NewReader(raw))
		req.Header.Set("X-Practice-Scope", scope)
		m.handleRouteExchange(w, req)
		var result application.RouteResult
		if w.Code != status || strings.Contains(w.Body.String(), "触发回滚") || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(q.Action, w.Code, w.Body.String())
		}
		return result
	}
	// goals 无参数，返回当前目标投影。读取失败时终止，不允许将数据库故障误判为无残留。
	goals := func() []domain.Projection {
		t.Helper()
		g, err := s.StudyGoals()
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	id := uuid.NewString()
	g := domain.Goal{Title: "信道", Subject: "并发", Minutes: 12, Criteria: "写出示例", Accepted: []string{"写出示例"}, Status: "active", Deadline: "2027-04-30", Stages: []domain.RouteStage{{ID: "private-stage", Title: "基础"}}, Chapters: []domain.RouteChapter{{ID: "private-chapter", Stage: "private-stage", Title: "一"}}, Nodes: []domain.Node{
		{ID: "private-a", Chapter: "private-chapter", Minutes: 2, Title: "理解", Source: "private-path", ConceptID: "private-topic", Concept: "通信", SkipReason: "private-reason"},
		{ID: "private-b", Title: "练习", Minutes: 3, ConceptID: "private-topic", Concept: "通信", Requires: []string{"private-a"}},
	}}
	if err = s.SaveGoal(t.Context(), application.GoalEdit{ID: id, Operation: id, Goal: g}); err != nil {
		t.Fatal(err)
	}
	original := goals()[0]
	scope := access.Scope
	export := routeRequest{Action: "export", Scope: []application.RouteSelection{{ID: id, Version: original.Version}}}
	call("", export, 403)
	data := call(scope, export, 200).Pack
	raw, _ := json.Marshal(data)
	if bytes.Contains(raw, []byte("private-")) || bytes.Contains(raw, []byte(id)) || bytes.Contains(raw, []byte(g.Deadline)) {
		t.Fatal(string(raw))
	}
	for _, bad := range []string{string(raw) + "{}", strings.Replace(string(raw), "理解", "破损", 1), strings.Replace(string(raw), "\"attachments\":[]", "\"attachments\":[\"../外部\"]", 1), strings.Replace(string(raw), "{", "{\"code\":\"x\",", 1)} {
		call(scope, routeRequest{Action: "preview", Document: bad}, 409)
	}
	preview := routeRequest{Action: "preview", Document: string(raw)}
	match := call(scope, preview, 200).Matches[0]
	if !match.Duplicate || !match.SameName || len(match.Concepts) != 1 || len(match.Targets) != 0 || len(goals()) != 1 {
		t.Fatal(match)
	}
	copyReq := routeRequest{Action: "import", Document: string(raw), Choices: []domain.RouteChoice{{Key: data.Items[0].Key, Mode: "copy", Title: "独立副本"}}}
	call(scope, copyReq, 400)
	copyReq.Confirm = true
	call("wrong", copyReq, 403)
	if call(scope, copyReq, 200).Saved != 1 || call(scope, copyReq, 200).Repeated != 1 {
		t.Fatal("重复导入没有识别回执")
	}
	var copyGoal domain.Projection
	for _, p := range goals() {
		if p.ID != id {
			copyGoal = p
		}
	}
	a, b := copyGoal.Goal.Nodes[0], copyGoal.Goal.Nodes[1]
	if a.ConceptID == "" || a.ConceptID != b.ConceptID || a.ConceptID == g.Nodes[0].ConceptID || a.ID != b.Requires[0] || a.Chapter != copyGoal.Goal.Chapters[0].ID || a.SkipReason != "" || a.Source != "" || len(copyGoal.Goal.Accepted) != 0 {
		t.Fatal(copyGoal)
	}
	hist := routeRequest{Action: "history"}
	point := call(scope, hist, 200).History[0]
	undo := routeRequest{Action: "undo", Confirm: true, Undo: application.RouteSelection{ID: point.ID, Version: point.Version}}
	if call(scope, undo, 200).Saved != 1 || call(scope, undo, 200).Repeated != 1 || !call(scope, hist, 200).History[0].Undone {
		t.Fatal("撤销没有稳定回执")
	}
	// 对第二条追加故意注入写入故障。第一条独立创建和同步意图必须随事务一并消失，随后仍可按原选择提交。
	extra := g
	extra.Title = "进阶"
	extra.Nodes = []domain.Node{{ID: "z", Title: "新题", Minutes: 3, ConceptID: "topic", Concept: "通信"}}
	more := domain.NewRoutePack([]domain.PublicRoute{data.Items[0], domain.PublicRouteOf(extra)})
	raw, _ = json.Marshal(more)
	preview.Document = string(raw)
	target := call(scope, preview, 200).Matches[1].Targets[0]
	batch := routeRequest{Action: "import", Confirm: true, Document: string(raw), Choices: []domain.RouteChoice{{Key: more.Items[0].Key, Mode: "copy", Title: "回滚样本"}, {Key: more.Items[1].Key, Mode: "append", Target: target.ID, Version: target.Version}}}
	if _, err = wb.DB().Exec("CREATE TRIGGER route_failure BEFORE INSERT ON practice_goals WHEN NEW.seq>1 BEGIN SELECT RAISE(ABORT,'触发回滚'); END"); err != nil {
		t.Fatal(err)
	}
	before := goals()
	call(scope, batch, 409)
	if !reflect.DeepEqual(before, goals()) {
		t.Fatal("出错后部分路线仍然入库")
	}
	if _, err = wb.DB().Exec("DROP TRIGGER route_failure"); err != nil {
		t.Fatal(err)
	}
	if call(scope, batch, 200).Saved != 2 || call(scope, batch, 200).Repeated != 2 {
		t.Fatal("批量重试失败")
	}
	var appended domain.RouteProtection
	for _, p := range call(scope, hist, 200).History {
		if p.Append {
			appended = p
		}
	}
	if appended.ID == "" || appended.Count != 1 {
		t.Fatal(appended)
	}
	undo.Undo = application.RouteSelection{ID: appended.ID, Version: appended.Version}
	call(scope, undo, 200)
	for _, p := range goals() {
		if p.ID == id && !reflect.DeepEqual(p.Goal, original.Goal) {
			t.Fatal("撤销追加没有保留原始个人字段", p.Goal)
		}
	}
	// 旧选择无法覆盖已经撤销的版本。新包须重新预检，即使原来的目标标题和节点数没有变化。
	extra.Title = "异步追加"
	more = domain.NewRoutePack([]domain.PublicRoute{domain.PublicRouteOf(extra)})
	raw, _ = json.Marshal(more)
	batch.Document = string(raw)
	batch.Choices = batch.Choices[1:]
	batch.Choices[0].Key = more.Items[0].Key
	call(scope, batch, 409)
}
