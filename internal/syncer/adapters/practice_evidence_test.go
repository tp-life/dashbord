// 掌握度跨端回归通过学习公开入口写入事实，使用独立数据库模拟断网期间两人分别复核同一份讲解。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeEvidenceSync 接收测试上下文 t，无返回值。并发意见丢失、撤销未生效、隐私越界和重复上传时失败。
func TestPracticeEvidenceSync(t *testing.T) {
	ctx := t.Context()
	backend := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "mastery-a", backend), newPracticeDevice(t, "mastery-b", backend)
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	// exchange 接收顺序设备，逐一执行同步，返回最后一台的变更量，任一模块错误立即终止。
	exchange := func(devices ...*testDevice) int {
		t.Helper()
		changes := 0
		for _, d := range devices {
			r, err := d.eng.RunSync(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			mr := r.Modules[store.SyncModPractice]
			if mr.Error != "" {
				t.Fatal(mr.Error)
			}
			changes = int(mr.Pushed + mr.Pulled)
		}
		return changes
	}
	// request 接收设备、可选操作和期望状态，返回读取的掌握度。错误路径检查状态，成功路径确认无面试卡面外泄。
	request := func(d *testDevice, op *domain.Evidence, status int) domain.Mastery {
		t.Helper()
		router := chi.NewRouter()
		// 两端采用同一测试时钟，无参数，返回固定时间，无异常。
		m := practice.Module{Store: d.st.PracticeStore(), Now: func() time.Time { return now }}
		m.Mount(router)
		method := "GET"
		if op != nil {
			method = "POST"
		}
		data, err := json.Marshal(op)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, "/practice/mastery?concept=mutex&scene=Go", bytes.NewReader(data)))
		if rec.Code != status || bytes.Contains(rec.Body.Bytes(), []byte("私密面试")) {
			t.Fatalf("状态 %d，内容 %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Result domain.Mastery `json:"result"`
		}
		if err = json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Result
	}
	// attention 接收设备与期望建议数，无返回值。核对首页可直达的知识点和场景，禁止展示复核正文。
	attention := func(d *testDevice, want int) {
		t.Helper()
		router := chi.NewRouter()
		// 无参数，返回当前模拟时刻，保持今日入口与掌握度使用同一时钟，无错误。
		m := practice.Module{Store: d.st.PracticeStore(), Now: func() time.Time { return now }}
		m.Mount(router)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", "/practice/mastery/attention", nil))
		var items []struct{ Concept, Scene string }
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &items) != nil || len(items) != want || bytes.Contains(rec.Body.Bytes(), []byte("互斥保护共享数据")) {
			t.Fatal("补弱建议数量或范围错误", rec.Body.String())
		}
		if want > 0 && (items[0].Concept != "mutex" || items[0].Scene != "Go") {
			t.Fatal("补弱入口指向了其他场景")
		}
	}
	exchange(a)
	st := a.st.PracticeStore()
	id := uuid.NewString()
	goal := domain.Goal{Title: "并发", Subject: "Go", Criteria: "独立完成", Status: "active", Minutes: 45, Nodes: []domain.Node{{ID: "lock", Title: "同步", Minutes: 15, Concept: "互斥", ConceptID: "mutex"}}}
	if err := application.ConfirmGoal(ctx, st, application.GoalEdit{ID: id, Operation: id, Goal: goal}); err != nil {
		t.Fatal(err)
	}
	// card 接收卡面与来源，返回已保存的评分号。写入失败时终止，用同一流程覆盖普通卡和隐私卡。
	card := func(title, kind string) string {
		t.Helper()
		c, err := st.SavePracticeCard(practice.PracticeCard{Front: title, Back: "互斥", SourceKind: kind})
		if err != nil {
			t.Fatal(err)
		}
		r, err := st.AddPracticeCardReview(practice.PracticeCardReview{CardID: c.ID, Grade: "good", ReviewedAt: now.Add(-time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	ref := uuid.NewString()
	link := domain.Evidence{ID: ref, Root: ref, Concept: "mutex", Scene: "Go", Kind: "recall", Ref: card("私密面试", "interview")}
	request(a, &link, 409)
	link.Ref = card("何时使用锁", "manual")
	request(a, &link, 200)
	request(a, &link, 200)
	if request(a, nil, 200).Memory.Passed != 1 {
		t.Fatal("评分关联重复或未计入")
	}
	slug, err := st.CreatePracticeAttempt(practice.PracticeAttempt{Slug: "mutex", StartedAt: now, FinishedAt: now, Grade: "good"})
	if err != nil {
		t.Fatal(err)
	}
	codeID := uuid.NewString()
	request(a, &domain.Evidence{ID: codeID, Root: codeID, Kind: "code", Ref: slug.ID, Scene: "Go", Concept: "mutex"}, 200)
	if m := request(a, nil, 200); m.Level != 1 || m.Application.Passed != 0 {
		t.Fatal("未验证作答被认定通过")
	}
	now = now.Add(time.Minute)
	root := uuid.NewString()
	initial := domain.Evidence{ID: root, Root: root, Concept: "mutex", Scene: "Go", Kind: "explain", Body: "互斥保护共享数据"}
	request(a, &initial, 200)
	attention(a, 1)
	exchange(a, b)
	// opinion 接收看见的全部父版本，返回合法复核。各端独立生成操作号，相同评分也须保留独立意见，无错误。
	opinion := func(parents ...string) domain.Evidence {
		rubric := &domain.Rubric{Reviewer: "同伴", Reference: "临界区", Scores: []int{2, 2, 2, 2}}
		for range 4 {
			rubric.Feedback = append(rubric.Feedback, domain.Feedback{Strength: "合理", Gap: "无", Question: "何时释放", Answer: "退出时", Next: "练习"})
		}
		return domain.Evidence{ID: uuid.NewString(), Root: root, Concept: "mutex", Scene: "Go", Kind: "review", Parents: parents, Rubric: rubric}
	}
	left, right := opinion(root), opinion(root)
	right.Rubric.Scores[0] = 0
	request(a, &left, 200)
	request(b, &right, 200)
	exchange(b, a, b, a)
	m := request(a, nil, 200)
	if m.Level != 1 || len(m.Cases) != 3 || m.Cases[0].Status != "conflict" {
		t.Fatal("并发复核丢失", m)
	}
	stale := opinion(left.ID)
	request(a, &stale, 409)
	resolved := opinion(m.Cases[0].Heads...)
	request(a, &resolved, 200)
	attention(a, 0)
	if request(a, nil, 200).Level != 2 {
		t.Fatal("复核未解除冲突")
	}
	exchange(a, b)
	appeal := domain.Evidence{ID: uuid.NewString(), Root: root, Concept: "mutex", Scene: "Go", Kind: "appeal", Body: "请核对退出分支", Parents: []string{resolved.ID}}
	request(b, &appeal, 200)
	attention(b, 1)
	if err = b.st.PracticeStore().DeletePracticeCardReview(link.Ref); err != nil {
		t.Fatal(err)
	}
	exchange(b, a)
	if m = request(a, nil, 200); m.Level != 1 || m.Memory.Passed != 0 || m.Cases[0].Status != "appeal" {
		t.Fatal("撤销或申诉未生效", m)
	}
	final := opinion(appeal.ID)
	request(a, &final, 200)
	exchange(a, b, a, b)
	ad := newPracticeAdapter(t, a.st)
	scope, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, "full_backup")
	if err != nil {
		t.Fatal(err)
	}
	records, err := ad.ExportAll(scope, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	c := newPracticeDevice(t, "mastery-c", backend)
	restored := newPracticeAdapter(t, c.st)
	slices.Reverse(records)
	if _, err = restored.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	// 删除父版本并去掉清单模拟损坏的旧格式归档。恢复前应拒绝，第三库已有的证据必须完整保留。
	var damaged []syncer.ChangeRecord
	for _, r := range records {
		if r.EntityType != "archive" && r.EntityID != left.ID {
			damaged = append(damaged, r)
		}
	}
	if _, err = restored.RestoreSnapshot(ctx, damaged, syncer.ApplyOpts{}); err == nil {
		t.Fatal("允许恢复缺失父版本的归档")
	}
	for _, d := range []*testDevice{a, b, c} {
		m = request(d, nil, 200)
		if m.Level != 2 || len(m.Cases) != 3 || len(m.Cases[0].History) != 5 || m.Memory.Passed != 0 {
			t.Fatal("还原后分支或等级不匹配", m)
		}
	}
	if exchange(a) != 0 || exchange(b) != 0 {
		t.Fatal("再次同步仍有变更")
	}
}
