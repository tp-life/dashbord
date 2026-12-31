// 同场离线分支应合并辅助限制，版本、错因、复测和真实证据均须通过模块归档往返。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"reflect"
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

// TestPracticeDrillSync 接收测试上下文 t，无返回值。作答被覆盖、独立判定或备份错误、重复上传时立即失败。
func TestPracticeDrillSync(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "drill-a", be), newPracticeDevice(t, "drill-b", be)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	// syncDevices 接收指定顺序的设备，返回最后一次同步的变更量。引擎和模块错误均中止测试。
	syncDevices := func(devices ...*testDevice) int {
		t.Helper()
		n := 0
		for _, d := range devices {
			r, err := d.eng.RunSync(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			mr := r.Modules[store.SyncModPractice]
			if mr.Error != "" {
				t.Fatal(mr.Error)
			}
			n = int(mr.Pushed + mr.Pulled)
		}
		return n
	}
	// request 接收设备、可选写入和期望状态码。返回只读训练投影，网络或解码异常立即失败。
	request := func(d *testDevice, cmd *domain.DrillCommand, status int) domain.DrillBoard {
		t.Helper()
		router := chi.NewRouter()
		// 以同一时刻模拟两台设备离线并发，返回固定 UTC 时刻，无错误。
		m := practice.Module{Store: d.st.PracticeStore(), Now: func() time.Time { return now }}
		m.Mount(router)
		method := "GET"
		if cmd != nil {
			method = "POST"
		}
		buf, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, "/practice/training", bytes.NewReader(buf)))
		if rec.Code != status {
			t.Fatal(method, rec.Code, rec.Body.String())
		}
		var out domain.DrillBoard
		if err = json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	// importPack 接收尚未同步的设备 d，返回首次导入的题号。两端分别创建相同题目，合并后只能保留同一条记录。
	importPack := func(d *testDevice) string {
		t.Helper()
		router := chi.NewRouter()
		m := practice.Module{Store: d.st.PracticeStore()}
		m.Mount(router)
		body, err := json.Marshal(map[string]any{
			"document": `{"format":"practice.exercises.v1","items":[{"kind":"blank","prompt":"导入题","key":"答案","reason":"示例说明","hint":"线索"}]}`,
			"choices":  []application.PackChoice{{Row: 1, Status: "new"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/practice/training?pack=1", bytes.NewReader(body)))
		var result application.PackResult
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || len(result.Added) != 1 {
			t.Fatal(rec.Code, rec.Body.String())
		}
		return result.Added[0]
	}
	syncDevices(a)
	packID := importPack(a)
	if importPack(b) != packID {
		t.Fatal("同包离线导入生成了不同版本号")
	}
	// 同一批次的两次离线撤销应归并到相同状态。先开卷再撤销，另一端重连后仍能保存旧进度，不能再次从已撤销的题库开卷。
	savedPack := request(a, nil, 200).Packs[0]
	openPack := domain.DrillCommand{ID: uuid.NewString(), Action: "start", Set: &domain.DrillSet{Mode: "strict", Title: "题包", Scene: "通用", Items: []string{packID}}}
	request(a, &openPack, 200)
	for _, device := range []*testDevice{a, b} {
		hide := domain.DrillCommand{ID: uuid.NewString(), Action: "pack_hide", Base: savedPack.Head}
		request(device, &hide, 200)
	}
	syncDevices(a, b, a, b)
	hidden := request(b, nil, 200)
	if len(hidden.Packs) != 1 || !hidden.Packs[0].Hidden || len(hidden.Catalog) != 4 {
		t.Fatal("离线撤销未收敛", hidden.Packs)
	}
	staleStart := openPack
	staleStart.ID = uuid.NewString()
	request(b, &staleStart, 409)
	pausedPack := domain.DrillCommand{ID: uuid.NewString(), Action: "pause", Base: openPack.ID, Answer: "未完成"}
	request(b, &pausedPack, 200)
	restorePack := domain.DrillCommand{ID: uuid.NewString(), Action: "pack_restore", Base: hidden.Packs[0].Head}
	request(b, &restorePack, 200)
	syncDevices(b, a)
	id := uuid.NewString()
	goal := domain.Goal{Title: "并发", Subject: "Go", Criteria: "独立完成", Status: "active", Minutes: 45, Nodes: []domain.Node{{ID: "channel", Title: "通道", Minutes: 10, Concept: "接收", ConceptID: "receive"}}}
	if err := application.ConfirmGoal(ctx, a.st.PracticeStore(), application.GoalEdit{ID: id, Operation: id, Goal: goal}); err != nil {
		t.Fatal(err)
	}
	q := domain.DrillCommand{ID: uuid.NewString(), Action: "exercise", Exercise: &domain.Exercise{Kind: "blank", Prompt: "关闭排空后 ok？", Key: "false", Reason: "已无待接收值", Hint: "排空"}}
	request(a, &q, 200)
	start := domain.DrillCommand{ID: uuid.NewString(), Action: "start", Set: &domain.DrillSet{Title: "边界", Scene: "Go", Concept: "receive", Mode: "strict", Items: []string{q.ID}}}
	request(a, &start, 200)
	edit := q
	edit.ID, edit.Base = uuid.NewString(), q.ID
	edit.Exercise = &domain.Exercise{Kind: "blank", Prompt: "关闭前收到实际值时 ok？", Key: "true", Reason: "实际发送", Hint: "非空"}
	request(a, &edit, 200)
	syncDevices(a, b)
	state := request(b, nil, 200)
	// findSession 接收同秒创建的训练看板和分支头，返回该分支。只按标识定位，避免依赖随机编号的排序结果。
	findSession := func(board domain.DrillBoard, head string) domain.DrillState {
		t.Helper()
		for _, v := range board.Sessions {
			if v.Head == head {
				return v
			}
		}
		t.Fatal("未找到训练分支", head)
		return domain.DrillState{}
	}
	current := findSession(state, start.ID).Current
	if current.ID != q.ID || current.Key != "" || current.Hint != "" || current.Reason != "" {
		t.Fatal("题目版本漂移或提前暴露", current)
	}
	hint := domain.DrillCommand{ID: uuid.NewString(), Action: "hint", Base: start.ID}
	request(a, &hint, 409)
	hint.Answer = "true"
	request(a, &hint, 200)
	// 思路和验证方法按分支顺序选择。同号重发不能额外升级，提示和方法选项均不能带出参考答案。
	focus := domain.DrillCommand{ID: uuid.NewString(), Action: "hint", Base: hint.ID, Answer: "true", Guide: "trace"}
	check := domain.DrillCommand{ID: uuid.NewString(), Action: "hint", Base: hint.ID, Answer: "true", Guide: "minimal"}
	request(a, &check, 409)
	request(a, &focus, 200)
	request(a, &focus, 200)
	guided := findSession(request(a, nil, 200), focus.ID)
	if guided.Help != 1 || len(guided.Guides) != 1 || len(guided.GuideChoices) != 3 || guided.GuideChoices[0].Text != "" || guided.Current.Key != "" || guided.Current.Reason != "" {
		t.Fatal("越级提示", guided)
	}
	check.Base = focus.ID
	request(a, &check, 200)
	reveal := domain.DrillCommand{ID: uuid.NewString(), Action: "reveal", Base: check.ID, Answer: "true"}
	request(a, &reveal, 200)
	answer := domain.DrillCommand{ID: uuid.NewString(), Action: "submit", Base: start.ID, Answer: "false", Raw: "easy"}
	request(b, &answer, 200)
	request(b, &answer, 200)
	request(a, &answer, 409)
	syncDevices(a, b, a, b)
	state = request(a, nil, 200)
	if len(state.Sessions) != 3 || len(state.Attempts) != 1 || state.Attempts[answer.ID].Grade != "again" || state.Attempts[answer.ID].Status != "assisted" {
		t.Fatal("分支辅助未合并", state)
	}
	cause := domain.DrillCommand{ID: uuid.NewString(), Action: "cause", Base: answer.ID, Cause: "边界"}
	request(b, &cause, 200)
	retry := domain.DrillCommand{ID: uuid.NewString(), Action: "start", Set: &domain.DrillSet{Title: "复测", Scene: "Go", Mode: "retest", Concept: "receive", Items: []string{q.ID}, Retry: []string{answer.ID}}}
	request(a, &retry, 200)
	pass := domain.DrillCommand{ID: uuid.NewString(), Action: "submit", Base: retry.ID, Answer: "false", Raw: "good"}
	request(a, &pass, 200)
	syncDevices(b, a, b, a)
	// 变式建立独立版本链。另一端离线更正原题错因时，来源仍指向发布版本，推荐按更正后的分类展示。
	variant := domain.DrillCommand{ID: uuid.NewString(), Action: "exercise", Variation: &domain.Variation{Origin: answer.ID, Head: cause.ID, Step: "边界", Difficulty: "进阶", Minutes: 5},
		Exercise: &domain.Exercise{Kind: "blank", Prompt: "缓冲容量为一且关闭前已写一次，首次接收的 ok？", Key: "true", Hint: "区分关闭和排空", Reason: "缓冲区中还有一项"}}
	request(a, &variant, 200)
	request(a, &variant, 200)
	change := domain.DrillCommand{ID: uuid.NewString(), Action: "cause", Base: cause.ID, Cause: "概念"}
	request(b, &change, 200)
	another := domain.DrillCommand{ID: uuid.NewString(), Action: "cause", Base: cause.ID, Cause: "边界", More: []string{"思路"}}
	request(a, &another, 200)
	syncDevices(a, b, a, b)
	concurrent := request(a, nil, 200).Attempts[answer.ID].Attribution
	if len(concurrent.Heads) != 2 || len(concurrent.Kinds) != 3 {
		t.Fatal("未保留两端归因", concurrent)
	}
	merge := domain.DrillCommand{ID: uuid.NewString(), Action: "cause", Base: concurrent.Heads[0], Cause: "概念", More: []string{"表达"}}
	request(a, &merge, 409)
	merge.MergeHeads = concurrent.Heads[1:]
	request(a, &merge, 200)
	request(a, &merge, 200)
	syncDevices(a, b, a)
	stale := variant
	stale.ID = uuid.NewString()
	stale.Exercise = &domain.Exercise{Kind: "blank", Prompt: "关闭前能否再写", Key: "能", Hint: "检查容量", Reason: "允许未关闭的通道发送"}
	request(a, &stale, 409)
	// 两台设备都在离线时首次答对。时钟不同也要保留两份独立的披露事实，不能把后到的首练自动升级。
	var trials []string
	for _, d := range []*testDevice{a, b} {
		now = now.Add(time.Second)
		begin := domain.DrillCommand{ID: uuid.NewString(), Action: "start", Set: &domain.DrillSet{Title: "变式专项", Scene: "Go", Mode: "strict", Items: []string{variant.ID}}}
		request(d, &begin, 200)
		submit := domain.DrillCommand{ID: uuid.NewString(), Action: "submit", Base: begin.ID, Answer: "true", Raw: "good"}
		request(d, &submit, 200)
		request(d, &submit, 200)
		trials = append(trials, submit.ID)
	}
	syncDevices(b, a, b, a)
	// 在当前版本独立通过后跨端开卷。开卷前必须复查资格，已经有未交卷的同题抽查时不可重复创建。
	qualify := domain.DrillCommand{ID: uuid.NewString(), Action: "start", Set: &domain.DrillSet{Title: "独立练习", Scene: "Go", Mode: "strict", Items: []string{edit.ID}}}
	request(a, &qualify, 200)
	scored := domain.DrillCommand{ID: uuid.NewString(), Action: "submit", Base: qualify.ID, Answer: "true", Raw: "good"}
	request(a, &scored, 200)
	syncDevices(a, b)
	spot := domain.DrillCommand{ID: uuid.NewString(), Action: "start", Set: &domain.DrillSet{Spot: true, Title: "随机抽查", Scene: "Go", Mode: "strict", Items: []string{edit.ID}}}
	request(b, &spot, 200)
	request(b, &spot, 200)
	duplicate := spot
	duplicate.ID = uuid.NewString()
	request(b, &duplicate, 409)
	syncDevices(b, a, b)
	ad := newPracticeAdapter(t, a.st)
	scope, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, "full_backup")
	if err != nil {
		t.Fatal(err)
	}
	records, err := ad.ExportAll(scope, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	c := newPracticeDevice(t, "drill-c", be)
	dst := newPracticeAdapter(t, c.st)
	slices.Reverse(records)
	if _, err = dst.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	var partial []syncer.ChangeRecord
	for _, r := range records {
		if r.EntityType != "archive" && r.EntityID != q.ID {
			partial = append(partial, r)
		}
	}
	if _, err = dst.RestoreSnapshot(ctx, partial, syncer.ApplyOpts{}); err == nil {
		t.Fatal("缺少原始题目仍可恢复")
	}
	// 读两端与逆序还原实例的公开分组，确认原始历史足以重建分类，无需额外同步聚合结果。
	var baseline domain.MistakeIndex
	for _, d := range []*testDevice{a, b, c} {
		router := chi.NewRouter()
		module := practice.Module{Store: d.st.PracticeStore(), Now: func() time.Time { return now }}
		module.Mount(router)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", "/practice/mistakes?groups=1", nil))
		var report struct {
			Index domain.MistakeIndex `json:"index"`
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &report) != nil || len(report.Index.Entries) != 3 || len(report.Index.Groups) != 3 {
			t.Fatal("训练失败或多分类缺失", rec.Code, report.Index)
		}
		if d == a {
			baseline = report.Index
		} else if !reflect.DeepEqual(baseline, report.Index) {
			t.Fatal("同步或逆序恢复后的跨题分组不一致", report.Index)
		}
		for _, g := range report.Index.Groups {
			if g.Concept == "receive" && (g.Open != 0 || g.Scene != "Go" || !slices.Equal(g.History, []string{"quiz:" + answer.ID})) {
				t.Fatal("合并归因错误或复测结果丢失", g)
			}
		}
		state = request(d, nil, 200)
		// 不依赖目录排序，明确核对单条导出、真实题目参考答案与目录脱敏。
		if len(state.Packs) != 1 || state.Packs[0].Head != restorePack.ID || state.Packs[0].Hidden {
			t.Fatal("保护点恢复错误", state.Packs)
		}
		if paused := findSession(state, pausedPack.ID); !paused.Paused || paused.Answer != "未完成" {
			t.Fatal("已开卷训练受撤销影响", paused)
		}
		packed := 0
		for _, entry := range state.Catalog {
			if entry.Prompt == "导入题" {
				packed++
				if entry.ID != packID || entry.Key != "" || entry.Reason != "" {
					t.Fatal(entry)
				}
			}
		}
		record, err := newPracticeAdapter(t, d.st).ExportEntity(ctx, "exercise", packID, syncer.ExportOpts{})
		if err != nil || record == nil || packed != 1 {
			t.Fatal("导入题同步与恢复异常", packed, err)
		}
		imported, err := d.st.PracticeStore().FindDrill(packID)
		if err != nil || imported == nil || imported.Exercise == nil || imported.Exercise.Key != "答案" {
			t.Fatal("导入题答案未恢复", err)
		}
		if len(state.Attempts) != 5 || !state.Attempts[answer.ID].Resolved || state.Attempts[answer.ID].Cause != "概念" || state.Attempts[pass.ID].Status != "passed" {
			t.Fatal("复测恢复错误", state)
		}
		guides := state.Attempts[answer.ID].Guides
		if len(guides) != 2 || guides[0].Code != "trace" || guides[1].Code != "minimal" || guides[1].Text == "" || len(state.Attempts[pass.ID].Guides) != 0 {
			t.Fatal("原作答的引导记录丢失或污染独立复测", guides)
		}
		// 只核对已冻结的抽查版本，恢复后不得重新抽样或解锁答案。
		found := false
		for _, s := range state.Sessions {
			if s.Session == spot.ID {
				found = s.Set.Spot && s.Current != nil && s.Current.ID == edit.ID && s.Current.Key == "" && s.Current.Hint == ""
			}
		}
		if !found {
			t.Fatal("跨端恢复未能接续原抽查")
		}
		groups := state.VariationGroups()
		if len(groups) != 2 || groups[0].Cause != "概念" || groups[1].Cause != "表达" || !groups[0].Ready || !slices.Equal(groups[0].Items, []string{variant.ID}) || !slices.Equal(groups[0].Items, groups[1].Items) || len(state.Attempts[answer.ID].CauseHistory) != 4 {
			t.Fatal("恢复未按最新错因组卷", groups)
		}
		for _, id := range trials {
			row := state.Attempts[id]
			if row == nil || !row.Previewed || row.Status != "assisted" || row.Question.Variation == nil || !reflect.DeepEqual(row.Question.Variation, variant.Variation) {
				t.Fatal("首练披露或来源丢失", row)
			}
		}
		st := d.st.PracticeStore()
		facts, err := st.Training()
		if err != nil {
			t.Fatal(err)
		}
		events, err := st.EvidenceHistory("receive")
		if err != nil {
			t.Fatal(err)
		}
		mastery := domain.EvaluateMastery(events, facts, "Go", now)
		if len(events) != 2 || mastery.Memory.Passed != 1 || mastery.Application.Passed != 0 || mastery.Level != 1 {
			t.Fatal("证据重复或错误升级", mastery)
		}
		for _, row := range []domain.DrillCommand{q, edit, start, hint, focus, check, reveal, answer, cause, retry, pass, variant, change, another, merge, qualify, scored, spot} {
			e := domain.DrillEvent{DrillCommand: row}
			if rec, err := newPracticeAdapter(t, d.st).ExportEntity(ctx, e.Entity(), row.ID, syncer.ExportOpts{}); err != nil || rec == nil {
				t.Fatal("缺少单条导出", row.ID, err)
			}
		}
	}
	if syncDevices(a) != 0 || syncDevices(b) != 0 {
		t.Fatal("训练收敛后仍有传输")
	}
}
