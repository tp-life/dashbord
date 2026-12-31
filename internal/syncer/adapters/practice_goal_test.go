// 学习目标只依赖本模块的应用接口和同步内核，两个设备分别持有独立的临时数据库。
package adapters_test

import (
	"encoding/json"
	"testing"
	"time"

	"dashbord/internal/store"
	"dashbord/modules/practice"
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

// TestPracticeOutlineConvergence 接收测试上下文 t，无返回值。两端离线编辑形成跨章节环路，检查裁决和完整快照恢复后仍可继续编辑。
func TestPracticeOutlineConvergence(t *testing.T) {
	ctx := t.Context()
	backend := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "outline-a", backend), newPracticeDevice(t, "outline-b", backend)
	id := uuid.NewString()
	// exchange 接收有序设备列表，无返回值。首轮异步拉取后两端互换，任何传输错误均终止。
	exchange := func(devices ...*testDevice) {
		t.Helper()
		for _, d := range devices {
			if _, err := d.eng.RunSync(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	// read 接收设备，返回最新目标投影。仅经学习模块公开查询读取，目标缺失时终止。
	read := func(dev *testDevice) domain.Projection {
		t.Helper()
		all, err := dev.st.PracticeStore().StudyGoals()
		if err != nil || len(all) != 1 {
			t.Fatal(err, len(all))
		}
		return all[0]
	}
	// save 接收设备、投影和待处理修订编号。每次重复提交一次模拟回执丢失，出错即终止。
	save := func(dev *testDevice, p domain.Projection, resolve string) {
		t.Helper()
		op := uuid.NewString()
		if p.Version == "" {
			op = id
		}
		for range 2 {
			if err := application.ConfirmGoal(ctx, dev.st.PracticeStore(), application.GoalEdit{ID: id, Operation: op, Version: p.Version, Goal: p.Goal, Resolves: resolve}); err != nil {
				t.Fatal(err)
			}
		}
	}
	save(a, domain.Projection{Goal: domain.Goal{Title: "并发", Subject: "Go", Criteria: "验收", Minutes: 30, Status: "active",
		Stages: []domain.RouteStage{{ID: "s", Title: "基础"}}, Chapters: []domain.RouteChapter{{ID: "a", Title: "锁", Stage: "s"}, {ID: "b", Title: "通道", Stage: "s"}},
		Nodes: []domain.Node{{ID: "x", Title: "甲", Minutes: 8, Chapter: "a"}, {ID: "y", Title: "乙", Minutes: 9, Chapter: "b"}}}}, "")
	exchange(a, b)
	left, right := read(a), read(b)
	// 在同一步骤上离线改名和关联原作答。原成绩只属于作答，投影和两类备份均只携带稳定弱引用。
	attempt, err := b.st.PracticeStore().CreatePracticeAttempt(practice.PracticeAttempt{Slug: "channel", Grade: "good", FinishedAt: time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	origin := domain.GoalRecord{Kind: "attempt", ID: attempt.ID}
	left.Goal.Nodes[1].Title = "独立重做"
	right.Goal.Nodes[1].Record = &origin
	left.Goal.Chapters[1].Title = "缓冲通道"
	right.Goal.FocusMode = "deep"
	right.Goal.Stages[0].Title = "入门"
	right.Goal.Nodes[0].SkipReason = "已有经验"
	save(a, left, "")
	save(b, right, "")
	exchange(a, b, a, b)
	left, right = read(a), read(b)
	if left.Version != right.Version || left.Goal.Chapters[1].Title != "缓冲通道" || left.Goal.Stages[0].Title != "入门" || left.Goal.FocusMode != "deep" || left.Goal.Nodes[1].Record == nil || *left.Goal.Nodes[1].Record != origin || left.Goal.Nodes[1].Title != "独立重做" {
		t.Fatal("目录独立改名未收敛", left, right)
	}
	left.Goal.Nodes[0].Requires = []string{"y"}
	right.Goal.Nodes[1].Requires = []string{"x"}
	save(a, left, "")
	save(b, right, "")
	exchange(a, b, a, b)
	p := read(a)
	if len(p.Conflicts) != 1 || p.ConflictReasons[p.Conflicts[0]] != "路线存在循环依赖：甲 → 独立重做 → 甲" || p.Version != read(b).Version {
		t.Fatal("跨端环路未保留", p)
	}
	save(a, p, p.Conflicts[0])
	exchange(a, b, a)
	// 模块快照和整机按模块备份分别还原到第三台设备。每轮先改动接收端，排除复用上一次结果的假阳性。
	source := newPracticeAdapter(t, b.st)
	c := newPracticeDevice(t, "outline-c", backend)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		archive, err := source.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := source.ExportAll(archive, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if purpose == "full_backup" {
			temp := read(c)
			temp.Goal.Stages[0].Title = "待覆盖"
			save(c, temp, "")
		}
		if _, err = newPracticeAdapter(t, c.st).RestoreSnapshot(ctx, snapshot, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		for _, dev := range []*testDevice{a, b, c} {
			resolved := read(dev)
			attempts, err := dev.st.PracticeStore().ListPracticeAttempts("channel")
			if err != nil || len(attempts) != 1 || attempts[0].ID != attempt.ID || resolved.Goal.Nodes[1].Record == nil || *resolved.Goal.Nodes[1].Record != origin {
				t.Fatal("原作答丢失或被重复计分", purpose, err)
			}
			if resolved.Goal.FocusMode != "deep" || resolved.Goal.Nodes[0].SkipReason != "已有经验" || len(resolved.History) != 6 || len(resolved.Conflicts) != 0 || resolved.Version != read(a).Version || resolved.Goal.Validate() != nil {
				t.Fatal("裁决或恢复失败", purpose, resolved)
			}
		}
	}
	exchange(a, b)
	syncReport, err := b.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stat := syncReport.Modules[store.SyncModPractice]; stat.Error != "" || stat.Pushed != 0 || stat.Pulled != 0 {
		t.Fatal("历史关联重复出站", stat)
	}
	p = read(b)
	p.Goal.Stages = []domain.RouteStage{}
	p.Goal.Chapters = []domain.RouteChapter{}
	for i := range p.Goal.Nodes {
		p.Goal.Nodes[i].Chapter = ""
	}
	save(b, p, "")
	exchange(b, a, b)
	if q := read(a); len(q.Goal.Chapters) != 0 || len(q.Goal.Nodes) != 2 || len(q.History) != 7 {
		t.Fatal("移除目录后步骤丢失或重复登记", q)
	}
	rep, err := a.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m := rep.Modules[store.SyncModPractice]; m.Pushed != 0 || m.Pulled != 0 {
		t.Fatal("重复同步仍有变更", m)
	}
}
