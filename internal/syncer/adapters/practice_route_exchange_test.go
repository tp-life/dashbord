// 路线包复用目标和修订同步。两端各自导入同一模板后，回执、普通编辑和撤销必须按相同编号收敛。
package adapters_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeRouteExchange 接收测试上下文，无返回值。双端导入、并发改名、撤销、单条导出或乱序恢复不一致时立即失败。
func TestPracticeRouteExchange(t *testing.T) {
	ctx := t.Context()
	backend := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "route-import-a", backend), newPracticeDevice(t, "route-import-b", backend)
	call, run := sourceHarness(t)
	// scope 接收设备，返回其工作区的本地授权范围。读取失败由请求工具中止，不在设备间共享密钥。
	scope := func(d *testDevice) string { return call(d, "goals?protect=1", "", nil, 200).Access.Scope }
	// goals 接收设备，返回已排序的目标投影，数据库失败或出现待决分支均终止。
	goals := func(d *testDevice) []domain.Projection {
		t.Helper()
		rows, err := d.st.PracticeStore().StudyGoals()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range rows {
			if len(p.Conflicts) > 0 {
				t.Fatal("出现意外分支", p.Conflicts)
			}
		}
		return rows
	}
	g := domain.Goal{Title: "同步导入", Subject: "数学", Criteria: "独立证明", Minutes: 15, Nodes: []domain.Node{{ID: "a", Title: "理解定义", Minutes: 4}, {ID: "b", Title: "独立推导", Minutes: 11, Requires: []string{"a"}}}}
	item := domain.PublicRouteOf(g)
	raw, err := json.Marshal(domain.NewRoutePack([]domain.PublicRoute{item}))
	if err != nil {
		t.Fatal(err)
	}
	choice := domain.RouteChoice{Key: item.Key, Mode: "copy", Title: item.Title}
	// submit 接收设备和选择，提交同一公开文件。接口错误时中止，重复请求不得创建新目标。
	submit := func(d *testDevice, c domain.RouteChoice) {
		t.Helper()
		call(d, "goals/exchange", scope(d), map[string]any{"action": "import", "confirm": true, "choices": []domain.RouteChoice{c}, "document": string(raw)}, 200)
	}
	run(a, b, a)
	submit(a, choice)
	submit(b, choice)
	if run(a, b, a, b, a) != 0 || len(goals(a)) != 1 || !reflect.DeepEqual(goals(a), goals(b)) {
		t.Fatal("离线导入生成了重复目标或重复上传")
	}
	original := goals(a)[0]
	addition := g
	addition.Title = "扩展"
	addition.Nodes = []domain.Node{{ID: "x", Title: "证明变式", Minutes: 5, Concept: "归纳法", ConceptID: "z"}}
	second := domain.PublicRouteOf(addition)
	raw, err = json.Marshal(domain.NewRoutePack([]domain.PublicRoute{second}))
	if err != nil {
		t.Fatal(err)
	}
	target := domain.InspectRoutes([]domain.PublicRoute{second}, goals(a))[0].Targets[0]
	appendChoice := domain.RouteChoice{Key: second.Key, Mode: "append", Target: target.ID, Version: target.Version}
	submit(a, appendChoice)
	submit(b, appendChoice)
	if run(b, a, b, a) != 0 || !reflect.DeepEqual(goals(a), goals(b)) {
		t.Fatal("追加未收敛")
	}
	combined := goals(b)[0]
	if len(combined.Goal.Nodes) != 3 || len(combined.History) != 2 {
		t.Fatal("两端追加重复")
	}
	// 甲撤销追加，乙离线修改原目标名称。无关字段不能随撤销被旧前像覆盖。
	call(a, "goals/exchange", scope(a), map[string]any{"action": "undo", "confirm": true, "undo": application.RouteSelection{ID: combined.History[1].ID, Version: combined.Version}}, 200)
	renamed := combined.Goal
	renamed.Title = "保留乙端的改名"
	call(b, "goals", scope(b), application.GoalEdit{ID: combined.ID, Operation: uuid.NewString(), Version: combined.Version, Goal: renamed}, 200)
	if run(a, b, a, b, a, b) != 0 || !reflect.DeepEqual(goals(a), goals(b)) {
		t.Fatal("并发撤销后未收敛")
	}
	check := goals(a)[0]
	if check.Goal.Title != renamed.Title || !reflect.DeepEqual(check.Goal.Nodes, original.Goal.Nodes) || len(check.History) != 4 {
		t.Fatal("撤销覆盖了名称或损坏原步骤", check)
	}
	adapter := newPracticeAdapter(t, a.st)
	for _, row := range check.History {
		kind := "revision"
		if row.Before == nil {
			kind = "goal"
		}
		record, err := adapter.ExportEntity(ctx, kind, row.ID, syncer.ExportOpts{})
		if err != nil || record == nil || record.EntityID != row.ID {
			t.Fatal("单条回执导出失败", err)
		}
	}
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		archive, err := adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := adapter.ExportAll(archive, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(records)
		d := newPracticeDevice(t, "routes-"+purpose, backend)
		if _, err = newPracticeAdapter(t, d.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(goals(a), goals(d)) {
			t.Fatal("恢复后的目标、版本或保护点不一致", purpose)
		}
	}
}
