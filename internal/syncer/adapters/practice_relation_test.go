// 知识关系双端验收仅操作学习的公开路由、目标用例和同步内核。每个设备使用独立工作区，覆盖离线并发与备份重放。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeRelationSync 接收测试上下文 t，无返回值。端点核对、分支保留、依赖环、删除、恢复或二次同步不符合预期时失败。
func TestPracticeRelationSync(t *testing.T) {
	ctx := t.Context()
	backend := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "edge-a", backend), newPracticeDevice(t, "edge-b", backend)
	// exchange 按给定设备顺序同步，返回最后一次的推拉数量。任何模块错误都必须直接报告。
	exchange := func(devices ...*testDevice) int {
		t.Helper()
		count := 0
		for _, device := range devices {
			run, err := device.eng.RunSync(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			result := run.Modules[store.SyncModPractice]
			if result.Error != "" {
				t.Fatal(result.Error)
			}
			count = int(result.Pushed + result.Pulled)
		}
		return count
	}
	// call 接收设备、可选关系命令和预期响应码，返回图谱或空结果，版本冲突以外的异常响应中止验收。
	call := func(device *testDevice, cmd *domain.RelationCommand, status int) domain.KnowledgeMap {
		t.Helper()
		router := chi.NewRouter()
		m := practice.Module{Store: device.st.PracticeStore()}
		m.Mount(router)
		path, method := "/practice/knowledge", "GET"
		if cmd != nil {
			path += "/relations"
			method = "POST"
		}
		body, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(method, path, bytes.NewReader(body)))
		if response.Code != status {
			t.Fatalf("知识关系响应 %d %s", response.Code, response.Body.String())
		}
		var result domain.KnowledgeMap
		if cmd == nil {
			if err = json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	// edge 接收设备和关系编号，返回该关系的所有分支。缺项直接报告，不能将意外丢失解释为正常移除。
	edge := func(device *testDevice, id string) domain.RelationState {
		t.Helper()
		for _, state := range call(device, nil, 200).Relations {
			if state.Edge == id {
				return state
			}
		}
		t.Fatal("缺少关系", id)
		return domain.RelationState{}
	}
	// create 接收起点、终点和关系类型，返回一条新的独立命令。生成器无法取得随机源时由测试运行时报告。
	create := func(from, to, kind string) domain.RelationCommand {
		id := uuid.NewString()
		return domain.RelationCommand{ID: id, Edge: id, Parents: []string{}, Value: domain.RelationValue{From: from, To: to, Kind: kind, Source: "手册第 3 章", Scope: "Go 1.23"}}
	}
	goalID := uuid.NewString()
	goal := domain.Goal{Subject: "Go", Title: "同步", Criteria: "独立解释", Minutes: 25, Status: "active", Nodes: []domain.Node{
		{ID: "one", Title: "理解并发", Minutes: 5, ConceptID: "a", Concept: "并发"},
		{ID: "two", Title: "使用锁", Minutes: 10, ConceptID: "b", Concept: "互斥锁", Requires: []string{"one"}},
		{ID: "three", Title: "练习", Minutes: 10, ConceptID: "c", Concept: "临界区"},
		{ID: "four", Title: "术语", Minutes: 5, ConceptID: "d", Concept: "Mutex", Source: "手册 42 页"},
	}}
	if err := application.ConfirmGoal(ctx, a.st.PracticeStore(), application.GoalEdit{ID: goalID, Operation: goalID, Goal: goal}); err != nil {
		t.Fatal(err)
	}
	invalid := create("b", "a", "prerequisite")
	call(a, &invalid, 409)
	unknown := create("a", "missing", "category")
	call(a, &unknown, 409)
	initial := create("b", "a", "comparison")
	call(a, &initial, 200)
	call(a, &initial, 200)
	exchange(a, b)
	if len(edge(b, initial.ID).History) != 1 {
		t.Fatal("重试重复写入")
	}
	// 两端分别合法，合并后由路线 a→b 与两条手动边 b→c、c→a 形成环，不能让先到一方独占结果。
	left, right := create("b", "c", "prerequisite"), create("c", "a", "prerequisite")
	call(a, &left, 200)
	call(b, &right, 200)
	edit := initial
	edit.ID = uuid.NewString()
	edit.Parents = []string{initial.ID}
	edit.Value.Note = "应区别锁和并发"
	remove := initial
	remove.ID = uuid.NewString()
	remove.Removed = true
	remove.Parents = []string{initial.ID}
	call(a, &edit, 200)
	call(a, &remove, 409)
	call(b, &remove, 200)
	exchange(a, b, a, b)
	for _, device := range []*testDevice{a, b} {
		for _, id := range []string{left.ID, right.ID} {
			state := edge(device, id)
			if state.Status != "cycle" || len(state.Path) != 4 || state.Path[0] != state.Path[3] {
				t.Fatal("成环边未进入待决区", state)
			}
		}
		if state := edge(device, initial.ID); state.Status != "conflict" || len(state.Heads) != 2 {
			t.Fatal("并发删除覆盖了编辑", state)
		}
	}
	resolve := edit
	resolve.ID = uuid.NewString()
	resolve.Parents = edge(b, initial.ID).Heads
	call(b, &resolve, 200)
	cancel := right
	cancel.ID = uuid.NewString()
	cancel.Parents = []string{right.ID}
	cancel.Removed = true
	call(a, &cancel, 200)
	exchange(b, a, b)
	if edge(b, left.ID).Status != "active" || edge(b, right.ID).Status != "removed" || edge(a, initial.ID).Status != "active" {
		t.Fatal("解除冲突后未恢复合法关系")
	}
	restore := cancel
	restore.ID, restore.Parents, restore.Removed = uuid.NewString(), []string{cancel.ID}, false
	restore.Value.Kind = "application"
	call(b, &restore, 200)
	exchange(b, a, b)
	// 保留真实评分与证据。影响范围必须展示这张卡，不能仅凭相同标题把无关卡片纳入合并。
	st := a.st.PracticeStore()
	card, err := st.SavePracticeCard(practice.PracticeCard{Front: "互斥范围", Back: "临界区", SourceKind: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	review, err := st.AddPracticeCardReview(practice.PracticeCardReview{CardID: card.ID, Grade: "good"})
	if err != nil {
		t.Fatal(err)
	}
	eid := uuid.NewString()
	evidence, err := json.Marshal(domain.Evidence{ID: eid, Root: eid, Concept: "d", Scene: "Go", Kind: "recall", Ref: review.ID})
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	m := practice.Module{Store: st}
	m.Mount(router)
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, httptest.NewRequest("POST", "/practice/mastery?concept=d&scene=Go", bytes.NewReader(evidence)))
	if resp.Code != 200 {
		t.Fatal(resp.Body.String())
	}
	// merge 接收设备、操作、确认摘要和期望状态码，返回预览摘要。失败响应必须匹配预期，避免预览意外写入。
	merge := func(device *testDevice, c domain.MergeChoice, tag string, status int) string {
		t.Helper()
		router := chi.NewRouter()
		m := practice.Module{Store: device.st.PracticeStore()}
		m.Mount(router)
		body, err := json.Marshal(struct {
			domain.MergeChoice
			Confirm string `json:"confirm"`
		}{c, tag})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/practice/knowledge/merge", bytes.NewReader(body)))
		if rec.Code != status {
			t.Fatalf("合并响应 %d %s", rec.Code, rec.Body.String())
		}
		if tag != "" || status != 200 {
			return ""
		}
		var preview struct {
			Confirm string             `json:"confirm"`
			Impact  domain.MergeImpact `json:"impact"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil || preview.Confirm == "" || len(preview.Impact.Uses) != 2 {
			t.Fatal("缺少合并预览", rec.Body.String(), err)
		}
		if len(preview.Impact.Cards) != 1 || preview.Impact.Cards[0].ID != card.ID || preview.Impact.Evidence["d"] != 1 {
			t.Fatal("预览未按评分解析卡片和证据", preview.Impact)
		}
		return preview.Confirm
	}
	// 两端把同一个编号分别合并到两个不同编号。同步后两个决定都应暂停，撤销一侧再恢复，不修改原始目标。
	pair, alternative := create("d", "b", "synonym"), create("d", "a", "synonym")
	call(a, &pair, 200)
	call(a, &alternative, 200)
	exchange(a, b)
	first := domain.MergeChoice{ID: uuid.NewString(), Edge: pair.ID, Parents: []string{pair.ID}, Merged: true}
	second := domain.MergeChoice{ID: uuid.NewString(), Edge: alternative.ID, Parents: []string{alternative.ID}, Merged: true}
	tag := merge(a, first, "", 200)
	another := create("d", "c", "comparison")
	call(a, &another, 200)
	merge(a, first, tag, 409)
	if len(edge(a, pair.ID).History) != 1 {
		t.Fatal("过期预览产生了修订")
	}
	tag = merge(a, first, "", 200)
	merge(a, first, tag, 200)
	merge(a, first, tag, 200)
	illegal := pair
	illegal.ID, illegal.Parents = uuid.NewString(), []string{first.ID}
	call(a, &illegal, 409)
	merge(b, second, merge(b, second, "", 200), 200)
	exchange(a, b, a, b)
	if edge(b, pair.ID).Status != "overlap" || edge(a, alternative.ID).Status != "overlap" {
		t.Fatal("离线竞争合并静默覆盖")
	}
	undo := domain.MergeChoice{ID: uuid.NewString(), Edge: alternative.ID, Parents: []string{second.ID}}
	merge(b, undo, merge(b, undo, "", 200), 200)
	exchange(b, a, b)
	if state := edge(a, pair.ID); state.Status != "active" || len(state.History) != 2 || !state.History[1].Merged {
		t.Fatal("撤销后未恢复唯一合并", state)
	}
	if state := edge(a, alternative.ID); state.Status != "active" || len(state.History) != 3 || state.History[2].Merged {
		t.Fatal("撤销后未保留原同义关系", state)
	}
	if graph := call(a, nil, 200); len(graph.Redirects) != 1 || graph.Redirects["d"] != "b" {
		t.Fatal("重定向丢失", graph.Redirects)
	}
	expected := call(a, nil, 200).Relations
	if !reflect.DeepEqual(expected, call(b, nil, 200).Relations) || exchange(a) != 0 || exchange(b) != 0 {
		t.Fatal("双端状态未收敛或重复传输")
	}
	adapter := newPracticeAdapter(t, a.st)
	// 未收到原目标或父版本时不能生成假概念。接收顺序倒置仍能还原关系，不发布新的本地意图。
	late := newPracticeDevice(t, "edge-late", backend)
	dst := newPracticeAdapter(t, late.st)
	for _, id := range []string{restore.ID, cancel.ID, right.ID} {
		rec, err := adapter.ExportEntity(ctx, "relation", id, syncer.ExportOpts{})
		if err != nil || rec == nil || rec.EntityID != id {
			t.Fatal("单项导出缺失", id, err)
		}
		result, err := dst.ApplyRemote(ctx, *rec, nil, syncer.ApplyOpts{})
		if err != nil || !result.Applied {
			t.Fatal("迟到版本未合入", err)
		}
		if id != right.ID && edge(late, right.ID).Status != "incomplete" {
			t.Fatal("缺失父版本仍生效")
		}
	}
	if edge(late, right.ID).Status != "missing" {
		t.Fatal("悬空引用被解析为真实概念")
	}
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		scope, err := adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := adapter.ExportAll(scope, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		device := newPracticeDevice(t, "edge-"+purpose, backend)
		target := newPracticeAdapter(t, device.st)
		slices.Reverse(records)
		if _, err = target.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		partial := []syncer.ChangeRecord{}
		for _, r := range records {
			if r.EntityType != "archive" && r.EntityID != remove.ID {
				partial = append(partial, r)
			}
		}
		if _, err = target.RestoreSnapshot(ctx, partial, syncer.ApplyOpts{}); err == nil || !strings.Contains(err.Error(), "父版本") {
			t.Fatal("缺失被裁决分支的快照未拒绝", err)
		}
		if restored := call(device, nil, 200); !reflect.DeepEqual(expected, restored.Relations) || restored.Redirects["d"] != "b" {
			t.Fatal("备份恢复或失败回滚丢失版本", purpose)
		}
	}
}
