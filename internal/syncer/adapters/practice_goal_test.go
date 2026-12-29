// 学习目标只依赖本模块的应用接口和同步内核，两个设备分别持有独立的临时数据库。
package adapters_test

import (
	"encoding/json"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeGoalRevisions 接收 t（测试上下文），无返回值。验证并发编辑、幂等重试、零重复上传与修订恢复。
func TestPracticeGoalRevisions(t *testing.T) {
	ctx := t.Context()
	backend := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "goal-a", backend), newPracticeDevice(t, "goal-b", backend)
	id := uuid.NewString()
	g := domain.Goal{Title: "并发", Subject: "Go", Criteria: "独立完成", Minutes: 45, Status: "active", Nodes: []domain.Node{
		{ID: "read", Title: "读资料", Minutes: 10, Concept: "互斥", ConceptID: "mutex"},
		{ID: "write", Title: "练习", Minutes: 15, Requires: []string{"read"}},
	}}
	// save 接收设备、操作号、基线版本和目标内容。重发一次模拟丢失回执，错误时终止。
	save := func(dev *testDevice, op, version string, goal domain.Goal) {
		t.Helper()
		for range 2 {
			if err := application.ConfirmGoal(ctx, dev.st.PracticeStore(), application.GoalEdit{ID: id, Operation: op, Version: version, Goal: goal}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// exchange 按传入顺序同步设备，无返回值。任何同步失败都阻断后续投影比对。
	exchange := func(devices ...*testDevice) {
		t.Helper()
		for _, dev := range devices {
			if _, err := dev.eng.RunSync(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	// read 接收设备，返回可还原的实体集合及有序修订。只通过模块导出读取，避免直接依赖私有表。
	read := func(dev *testDevice) ([]syncer.ChangeRecord, []domain.Revision) {
		t.Helper()
		records, err := newPracticeAdapter(t, dev.st).ExportAll(ctx, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		var history []domain.Revision
		for _, r := range records {
			if r.EntityType == "goal" || r.EntityType == "revision" {
				var rev domain.Revision
				if err := json.Unmarshal(r.Payload, &rev); err != nil {
					t.Fatal(err)
				}
				history = append(history, rev)
			}
		}
		return records, history
	}
	save(a, id, "", g)
	exchange(a, b)
	_, first := read(b)
	if len(first) != 1 {
		t.Fatal("首版未同步或重复登记")
	}
	version, err := syncer.CanonicalHash(first)
	if err != nil {
		t.Fatal(err)
	}
	g.Nodes[0].Title = "读锁文档"
	save(a, uuid.NewString(), version, g)
	g.Nodes[0].Title = "读资料"
	g.Nodes[1].Minutes = 25
	save(b, uuid.NewString(), version, g)
	exchange(a, b, a, b)
	snapshot, _ := read(a)
	c := newPracticeDevice(t, "goal-c", backend)
	if _, err = newPracticeAdapter(t, c.st).RestoreSnapshot(ctx, snapshot, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, dev := range []*testDevice{a, b, c} {
		_, history := read(dev)
		p := domain.Replay(history)
		if len(history) != 3 || len(p.Conflicts) != 0 || p.Goal.Nodes[0].Title != "读锁文档" || p.Goal.Nodes[1].Minutes != 25 || p.Goal.Nodes[0].ConceptID != "mutex" {
			t.Fatalf("目标投影未收敛 %+v", p)
		}
	}
	rep, err := a.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m := rep.Modules[store.SyncModPractice]; m.Pushed != 0 || m.Pulled != 0 {
		t.Fatal("重复同步仍有变更", m)
	}
}
