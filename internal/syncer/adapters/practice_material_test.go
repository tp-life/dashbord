// 独立资料双端验收仅操作学习的公开路由、目标用例和同步内核。每个设备使用独立工作区，覆盖离线并发与备份重放。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http"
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

// TestPracticeMaterialSync 接收测试上下文 t，无返回值。跨路线引用、分支合并、回收、恢复或二次同步不符合预期时失败。
func TestPracticeMaterialSync(t *testing.T) {
	ctx := t.Context()
	backend := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "material-a", backend), newPracticeDevice(t, "material-b", backend)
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
	// request 接收独立设备、可选提交和预期状态，返回目录。只使用公开 HTTP 入口，拒绝写入也核对实际响应码。
	request := func(d *testDevice, cmd *domain.MaterialCommand, want int) application.MaterialShelf {
		t.Helper()
		m := practice.Module{Store: d.st.PracticeStore()}
		router := chi.NewRouter()
		m.Mount(router)
		method := "GET"
		if cmd != nil {
			method = "POST"
		}
		body, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, "/practice/materials", bytes.NewReader(body)))
		if rec.Code != want {
			t.Fatalf("资料响应 %d %s", rec.Code, rec.Body.String())
		}
		var shelf application.MaterialShelf
		if cmd == nil {
			if err = json.Unmarshal(rec.Body.Bytes(), &shelf); err != nil {
				t.Fatal(err)
			}
		}
		return shelf
	}
	// one 接收一台设备，返回唯一一份资料。重试多建或取消关联引起资料丢失时报告失败。
	one := func(d *testDevice) domain.MaterialState {
		t.Helper()
		shelf := request(d, nil, 200)
		if len(shelf.Items) != 1 {
			t.Fatal("资料数量不正确", shelf)
		}
		return shelf.Items[0]
	}
	first, second := uuid.NewString(), uuid.NewString()
	for _, id := range []string{first, second} {
		g := domain.Goal{Title: "并发训练", Subject: "Go", Criteria: "独立解释", Minutes: 25, Status: "active", Nodes: []domain.Node{
			{ID: "step", Title: "第七章", Minutes: 10}, {ID: "next", Title: "第八章", Minutes: 10},
		}}
		if err := application.ConfirmGoal(ctx, a.st.PracticeStore(), application.GoalEdit{ID: id, Operation: id, Goal: g}); err != nil {
			t.Fatal(err)
		}
	}
	id := uuid.NewString()
	v := domain.MaterialValue{Title: "手册", Tags: []string{"并发"}, Source: domain.MaterialSource{Format: "pdf", URL: "https://example.org/book.pdf", Edition: "v1", Page: 32}, Links: []domain.MaterialLink{{Goal: first, Node: "step"}}, Progress: domain.MaterialProgress{State: "reading", Resume: "第六章"}}
	create := domain.MaterialCommand{ID: id, Material: id, Value: v}
	invalid := create
	invalid.Value.Source.URL = "https://example.org/file?access_token=private"
	request(a, &invalid, 409)
	invalid = create
	invalid.Value.Links = []domain.MaterialLink{{Goal: second, Node: "absent"}}
	request(a, &invalid, 409)
	request(a, &create, 200)
	request(a, &create, 200)
	exchange(a, b)
	if len(one(b).History) != 1 {
		t.Fatal("资料重试重复写入")
	}
	// edit 接收用户已见的资料投影，返回带完整父版本的命令，重新分配操作号。随机源出错由测试运行时报告。
	edit := func(s domain.MaterialState) domain.MaterialCommand {
		return domain.MaterialCommand{ID: uuid.NewString(), Material: s.Material, Parents: s.Heads, Value: s.Value}
	}
	left, right := edit(one(a)), edit(one(b))
	left.Value.Links = []domain.MaterialLink{{Goal: second}}
	left.Value.Tags = []string{"并发", "锁"}
	right.Value.Links = append(right.Value.Links, domain.MaterialLink{Goal: first, Node: "next"})
	right.Value.Progress.Resume = "刻意回读第四章"
	request(a, &left, 200)
	request(b, &right, 200)
	request(a, &right, 409)
	exchange(a, b, a, b)
	merged := one(a)
	if !reflect.DeepEqual(merged, one(b)) || merged.Status != "active" || len(merged.Value.Links) != 2 || slices.Contains(merged.Value.Links, v.Links[0]) || merged.Value.Progress.Resume != right.Value.Progress.Resume || len(merged.Value.Tags) != 2 {
		t.Fatal("独立字段或关联没有合并", merged)
	}
	// 资料上有两个可自动合并的分支，实际停点要继承双方关联。重发同号行号只生成一份修订，随后参与快照与整机恢复比对。
	// 身份回调接收测试请求，返回设备甲本机的已验证用户名，未连接外部服务。
	reader := practice.Module{Store: a.st.PracticeStore(), DraftOwner: func(*http.Request) string { return "甲" }}
	routes := chi.NewRouter()
	reader.Mount(routes)
	grant := httptest.NewRecorder()
	routes.ServeHTTP(grant, httptest.NewRequest("GET", "/practice/materials?protect=1", nil))
	var auth struct{ Access struct{ Scope string } }
	if json.Unmarshal(grant.Body.Bytes(), &auth) != nil || auth.Access.Scope == "" {
		t.Fatal("缺少资料阅读授权", grant.Code)
	}
	mark := domain.ReadingMark{ID: uuid.NewString(), Material: id, Parents: merged.Heads, Line: 12}
	payload, err := json.Marshal(mark)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		r := httptest.NewRequest("POST", "/practice/materials/reading", bytes.NewReader(payload))
		r.Header.Set("X-Practice-Scope", auth.Access.Scope)
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	exchange(a, b)
	updated := one(b)
	if !reflect.DeepEqual(updated, one(a)) || len(updated.History) != len(merged.History)+1 || updated.Value.Progress.Resume != "输入第 12 行" ||
		!reflect.DeepEqual(updated.Value.Links, merged.Value.Links) || !reflect.DeepEqual(updated.Value.Tags, merged.Value.Tags) || exchange(b, a, b) != 0 {
		t.Fatal("停点同步没有收敛或覆盖并发关联")
	}
	merged = updated
	// 更新原件版本与旧版位置并发时要求明确核对，避免把旧版位置直接当成新版位置。
	newer, point := edit(merged), edit(merged)
	newer.Value.Source.Edition = "v2"
	point.Value.Progress.Resume = "第四章 12 页"
	request(a, &newer, 200)
	request(b, &point, 200)
	exchange(b, a, b)
	if one(a).Status != "conflict" || one(b).Status != "conflict" {
		t.Fatal("错误合并不同版本的位置")
	}
	resolve := edit(one(a))
	resolve.Value = newer.Value
	resolve.Value.Progress.Resume = "新版第 15 页"
	request(a, &resolve, 200)
	exchange(a, b)
	remove, rename := edit(one(a)), edit(one(b))
	remove.Removed = true
	rename.Value.Title = "新版手册"
	request(a, &remove, 200)
	request(b, &rename, 200)
	exchange(a, b, a)
	if one(b).Status != "conflict" {
		t.Fatal("移除覆盖了另一设备的改名")
	}
	keep := edit(one(a))
	keep.Value = rename.Value
	request(a, &keep, 200)
	drop := edit(one(a))
	drop.Removed = true
	request(a, &drop, 200)
	exchange(a, b)
	if one(b).Status != "removed" {
		t.Fatal("移除没有传到另一端")
	}
	restore := edit(one(b))
	request(b, &restore, 200)
	exchange(b, a, b)
	want := one(a)
	if want.Status != "active" || !reflect.DeepEqual(want, one(b)) || exchange(a) != 0 || exchange(b) != 0 {
		t.Fatal("恢复后未收敛或产生回环")
	}
	// 普通卡可以核对旧版位置，面试卡和已删除的卡不能借引用出现在普通资料同步中。
	// makeCard 接收草案和预期响应码，返回已提交的卡号。透过正式接口验证资料与卡共用一个写事务，异常由测试报告。
	makeCard := func(d domain.MaterialCardDraft, code int) string {
		t.Helper()
		m := practice.Module{Store: a.st.PracticeStore()}
		router := chi.NewRouter()
		m.Mount(router)
		body, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/practice/materials/card", bytes.NewReader(body)))
		if rec.Code != code {
			t.Fatalf("制卡响应 %d %s", rec.Code, rec.Body.String())
		}
		var result struct {
			ID string `json:"id"`
		}
		if err = json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.ID
	}
	draft := domain.MaterialCardDraft{Section: "第一章 · 输入第 1 行", ID: uuid.NewString(), Material: id, Parents: want.Heads, Deck: "default", Front: "如何安全地关闭通道？", Back: "由发送方关闭", Tags: []string{"通道"}}
	invalidDraft := draft
	invalidDraft.Parents = []string{id}
	makeCard(invalidDraft, 409)
	invalidDraft = draft
	invalidDraft.Deck = "missing"
	makeCard(invalidDraft, 409)
	// 形如正常长度但无效的操作号在存储修订时才被拒绝，之前写入的卡片和出站意图必须回滚。
	invalidDraft = draft
	invalidDraft.ID = strings.Repeat("x", 36)
	makeCard(invalidDraft, 409)
	if cards, err := a.st.PracticeStore().ListPracticeCards("", ""); err != nil || len(cards) != 0 || !reflect.DeepEqual(one(a), want) {
		t.Fatal("制卡失败后残留数据", err)
	}
	cardID := makeCard(draft, 200)
	if cardID == "" || cardID != makeCard(draft, 200) {
		t.Fatal("制卡重试更换卡号")
	}
	invalidDraft = draft
	invalidDraft.Back = "其他答案"
	makeCard(invalidDraft, 409)
	exchange(a, b)
	card, err := b.st.PracticeStore().GetPracticeCard(cardID)
	if err != nil || card.Back != draft.Back || !slices.Equal(card.Tags, draft.Tags) || len(one(b).Citations) != 1 || one(b).History[len(one(b).History)-1].Citation.Section != draft.Section {
		t.Fatal("资料新卡或出处未同步", err)
	}
	clear := edit(one(a))
	clear.Citation = &domain.CardCitation{Card: cardID, Detach: true}
	request(a, &clear, 200)
	if makeCard(draft, 200) != cardID || len(one(a).Citations) != 0 {
		t.Fatal("创建回执重试恢复了用户已解绑的出处")
	}
	want = one(a)
	private, err := a.st.PracticeStore().SavePracticeCard(practice.PracticeCard{Front: "面试专属问题", SourceKind: "interview"})
	if err != nil {
		t.Fatal(err)
	}
	cite := edit(want)
	cite.Citation = &domain.CardCitation{Card: private.ID}
	request(a, &cite, 409)
	cite.Citation.Card = uuid.NewString()
	request(a, &cite, 409)
	cite.Citation.Card = card.ID
	request(a, &cite, 200)
	request(a, &cite, 200)
	exchange(a, b)
	changed := edit(one(a))
	changed.Value.Source.Page = 65
	request(a, &changed, 200)
	exchange(a, b)
	before := one(b)
	if len(before.Citations) != 1 || !slices.Equal(before.Citations[0].Heads, []string{cite.ID}) || before.History[len(before.History)-2].Value.Source.Page != 32 {
		t.Fatal("换页自动改写旧版出处")
	}
	rebind, detach := edit(one(a)), edit(before)
	rebind.Citation = &domain.CardCitation{Card: card.ID}
	detach.Citation = &domain.CardCitation{Card: card.ID, Detach: true}
	request(a, &rebind, 200)
	request(b, &detach, 200)
	exchange(b, a, b)
	disputed := one(a)
	if len(disputed.Citations) != 1 || !disputed.Citations[0].Conflict || !reflect.DeepEqual(disputed, one(b)) {
		t.Fatal("并发解绑与更新未保留双方选择")
	}
	confirm := edit(disputed)
	confirm.Citation = rebind.Citation
	request(a, &confirm, 200)
	exchange(a, b)
	want = one(b)
	if len(want.Citations) != 1 || want.Citations[0].Conflict || !slices.Equal(want.Citations[0].Heads, []string{confirm.ID}) || exchange(a, b) != 0 {
		t.Fatal("重新确认后没有收敛")
	}
	adapter := newPracticeAdapter(t, a.st)
	late := newPracticeDevice(t, "material-late", backend)
	target := newPracticeAdapter(t, late.st)
	// 目标未到达的设备可先接收整条资料历史。已有悬空引用不妨碍补记进度，不能借此建立新悬空引用。
	for i := len(want.History) - 1; i >= 0; i-- {
		row := want.History[i]
		rec, err := adapter.ExportEntity(ctx, "material", row.ID, syncer.ExportOpts{})
		if err != nil || rec == nil || rec.EntityID != row.ID {
			t.Fatal("单条导出失败", err)
		}
		if _, err = target.ApplyRemote(ctx, *rec, nil, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		if i > 0 && one(late).Status != "incomplete" {
			t.Fatal("父版本缺失仍激活")
		}
	}
	if len(request(late, nil, 200).Targets) != 0 {
		t.Fatal("未到达的目标泄露名称")
	}
	update := edit(one(late))
	update.Value.Progress.Resume = "回看第三章"
	request(late, &update, 200)
	// 只收到资料而未收到卡片，仍应允许清理关联；同一台设备不能重新绑定尚未到达的卡片。
	unbind := edit(one(late))
	unbind.Citation = detach.Citation
	request(late, &unbind, 200)
	if len(one(late).Citations) != 0 {
		t.Fatal("原卡未同步时无法解除卡片引用")
	}
	missing := edit(one(late))
	missing.Citation = confirm.Citation
	request(late, &missing, 409)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		scope, err := adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := adapter.ExportAll(scope, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		device := newPracticeDevice(t, "material-"+purpose, backend)
		dst := newPracticeAdapter(t, device.st)
		slices.Reverse(records)
		if _, err = dst.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		restoredCard, err := device.st.PracticeStore().GetPracticeCard(cardID)
		if err != nil || restoredCard.Front != draft.Front || !slices.Equal(restoredCard.Tags, draft.Tags) {
			t.Fatal("恢复时丢失引用卡片", purpose, err)
		}
		var partial []syncer.ChangeRecord
		for _, r := range records {
			if r.EntityType != "archive" && r.EntityID != point.ID {
				partial = append(partial, r)
			}
		}
		if _, err = dst.RestoreSnapshot(ctx, partial, syncer.ApplyOpts{}); err == nil || !strings.Contains(err.Error(), "父版本") {
			t.Fatal("残缺资料备份未被拒绝", err)
		}
		if !reflect.DeepEqual(one(device), want) {
			t.Fatal("恢复或失败回滚丢失资料", purpose)
		}
	}
}

// TestPracticeMaterialGoal 接收测试上下文 t，无返回值。两份资料中的后一份过期时，目标、第一份关联及出站记录必须同时回滚。
// 再提交正确版本时两端应得到相同的目标和引用，重试不新增修订，同号更换选择也不得冒充成功。
func TestPracticeMaterialGoal(t *testing.T) {
	ctx := t.Context()
	backend := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "shelf-goal-a", backend), newPracticeDevice(t, "shelf-goal-b", backend)
	router := chi.NewRouter()
	m := practice.Module{Store: a.st.PracticeStore()}
	m.Mount(router)
	// save 接收资料命令，无返回值。通过正式路由触发事务与出站登记，写入失败时报告实际错误。
	save := func(c domain.MaterialCommand) {
		t.Helper()
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, httptest.NewRequest("POST", "/practice/materials", bytes.NewReader(raw)))
		if resp.Code != 200 {
			t.Fatal(resp.Body.String())
		}
	}
	id := uuid.NewString()
	edit := application.GoalEdit{ID: id, Operation: id, Goal: domain.Goal{Title: "两章研习", Subject: "系统设计", Status: "active", Minutes: 25, Criteria: "讲解关键取舍"}}
	var second domain.MaterialCommand
	for _, name := range []string{"第一章", "第二章"} {
		ref := uuid.NewString()
		second = domain.MaterialCommand{Material: ref, ID: ref, Value: domain.MaterialValue{Title: name, Source: domain.MaterialSource{Format: "book"}, Progress: domain.MaterialProgress{State: "new"}}}
		save(second)
		edit.Goal.Nodes = append(edit.Goal.Nodes, domain.Node{ID: name, Title: name, Minutes: 15})
		edit.Materials = append(edit.Materials, domain.MaterialAttachment{Material: ref, Heads: []string{ref}, Node: name})
	}
	second.Parents = []string{second.ID}
	second.ID = uuid.NewString()
	second.Value.Source.Edition = "第二版"
	save(second)
	st := a.st.PracticeStore()
	if err := application.ConfirmGoal(ctx, st, edit); err == nil || !strings.Contains(err.Error(), "资料已变化") {
		t.Fatal("接受过期资料", err)
	}
	if goals, err := st.StudyGoals(); err != nil || len(goals) != 0 {
		t.Fatal("残留目标", err)
	}
	if rows, err := st.MaterialRevisions(edit.Materials[0].Material); err != nil || len(rows) != 1 {
		t.Fatal("残留第一份关联", err)
	}
	edit.Materials[1].Heads = []string{second.ID}
	// 同一份资料选中两章时，两个步骤共同基于该资料的初始头，不能以第二个步骤覆盖第一个或制造并发分支。
	extra := edit.Materials[0]
	extra.Node = "第三章"
	edit.Goal.Nodes = append(edit.Goal.Nodes, domain.Node{ID: extra.Node, Title: extra.Node, Minutes: 20})
	edit.Materials = append(edit.Materials, extra)
	for range 2 {
		if err := application.ConfirmGoal(ctx, st, edit); err != nil {
			t.Fatal(err)
		}
	}
	altered := edit
	altered.Materials = nil
	if err := application.ConfirmGoal(ctx, st, altered); err == nil {
		t.Fatal("重用操作号变更了资料选择")
	}
	for _, d := range []*testDevice{a, b, a, b} {
		result, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if info := result.Modules[store.SyncModPractice]; info.Error != "" {
			t.Fatal(info.Error)
		}
		goals, err := d.st.PracticeStore().StudyGoals()
		if err != nil || len(goals) != 1 || goals[0].ID != id {
			t.Fatal("目标未同步", err)
		}
		for i, ref := range edit.Materials[:2] {
			rows, err := d.st.PracticeStore().MaterialRevisions(ref.Material)
			if err != nil || len(rows) != 2+i {
				t.Fatal("资料关联重复或未同步", err)
			}
			states, err := domain.MaterialHistory(rows)
			wantLinks := []domain.MaterialLink{{Goal: id, Node: ref.Node}}
			if i == 0 {
				wantLinks = append(wantLinks, domain.MaterialLink{Goal: id, Node: extra.Node})
				slices.SortFunc(wantLinks, domain.CompareMaterialLinks)
			}
			if err != nil || len(states) != 1 || !slices.Equal(states[0].Value.Links, wantLinks) {
				t.Fatal("资料指向错误步骤", err)
			}
		}
	}

	// 从资料创建的目标首版含创建回执摘要。两种归档恢复到空库后，重试同一请求时应仍然只保留一次创建与关联。
	goals, err := st.StudyGoals()
	if err != nil || len(goals) != 1 || len(goals[0].History[0].MaterialBatch) != 2 {
		t.Fatal("批次回执缺失", err)
	}
	undo := application.GoalEdit{UndoBatch: true, ID: id, Operation: uuid.NewString(), Version: goals[0].Version, Goal: edit.Goal}
	undo.Goal.Status = "trashed"
	adapter := newPracticeAdapter(t, a.st)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		scope, err := adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := adapter.ExportAll(scope, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		device := newPracticeDevice(t, "linked-goal-"+purpose, backend)
		slices.Reverse(records)
		if _, err = newPracticeAdapter(t, device.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		restored := device.st.PracticeStore()
		if err = application.ConfirmGoal(ctx, restored, edit); err != nil {
			t.Fatal("恢复后未识别原请求", err)
		}
		if goals, err := restored.StudyGoals(); err != nil || len(goals) != 1 || goals[0].ID != id {
			t.Fatal("目标恢复失败", purpose, err)
		}
		for _, ref := range edit.Materials {
			rows, err := restored.MaterialRevisions(ref.Material)
			original, srcErr := st.MaterialRevisions(ref.Material)
			if err != nil || srcErr != nil || !reflect.DeepEqual(rows, original) {
				t.Fatal("归档恢复后关联或修订与原库不同", purpose, err, srcErr)
			}
		}

		// 在恢复库中修改第二份资料，证明第一份已处理的反向关联也会回滚，不留下孤立操作。
		other := chi.NewRouter()
		instance := practice.Module{Store: restored}
		instance.Mount(other)
		current, err := restored.MaterialRevisions(second.Material)
		if err != nil {
			t.Fatal(err)
		}
		before, err := domain.MaterialHistory(current)
		if err != nil {
			t.Fatal(err)
		}
		changed := domain.MaterialCommand{ID: uuid.NewString(), Material: second.Material, Parents: before[0].Heads, Value: before[0].Value}
		changed.Value.Title = "新修订"
		raw, err := json.Marshal(changed)
		if err != nil {
			t.Fatal(err)
		}
		resp := httptest.NewRecorder()
		other.ServeHTTP(resp, httptest.NewRequest("POST", "/practice/materials", bytes.NewReader(raw)))
		if resp.Code != 200 {
			t.Fatal(resp.Body.String())
		}
		if err := application.ConfirmGoal(ctx, restored, undo); err == nil {
			t.Fatal("后续编辑被撤销")
		}
		if rows, err := restored.MaterialRevisions(extra.Material); err != nil || len(rows) != 2 {
			t.Fatal("前一份资料没有回滚", err)
		}
		if items, err := restored.StudyGoals(); err != nil || items[0].Goal.Status != "active" {
			t.Fatal("目标被部分撤销", err)
		}
	}
	// 从第二台设备发起撤销，首次操作和撤销均允许重试，不能重新创建关联。同步后两端均保留可恢复的原路线。
	for range 2 {
		if err := application.ConfirmGoal(ctx, b.st.PracticeStore(), undo); err != nil {
			t.Fatal(err)
		}
		if err := application.ConfirmGoal(ctx, b.st.PracticeStore(), edit); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []*testDevice{b, a, b, a} {
		res, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if info := res.Modules[store.SyncModPractice]; info.Error != "" {
			t.Fatal(info.Error)
		}
		dev := d.st.PracticeStore()
		if items, err := dev.StudyGoals(); err != nil || len(items) != 1 || items[0].Goal.Status != "trashed" || len(items[0].History) != 2 || !items[0].History[1].UndoBatch {
			t.Fatal("撤销未同步", err)
		}
		for i, ref := range edit.Materials[:2] {
			rows, err := dev.MaterialRevisions(ref.Material)
			if err != nil || len(rows) != 3+i {
				t.Fatal("重复解除资料关联", err)
			}
			state, err := domain.MaterialHistory(rows)
			if err != nil || len(state[0].Value.Links) != 0 {
				t.Fatal("残留批次关联", err)
			}
		}
	}
}

// TestPracticeMaterialExchange 接收测试上下文，无返回值。两端离线以不同顺序导入、撤销必须得到相同修订和保护点。
// 模拟保护点先到、归档乱序恢复及残缺回滚，任何一端额外写入或丢失用户数据均视为失败。
func TestPracticeMaterialExchange(t *testing.T) {
	ctx := t.Context()
	backend := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "exchange-a", backend), newPracticeDevice(t, "exchange-b", backend)
	// send 接收设备、面板字段与期望响应码，返回业务结果，HTTP 或解码失败时给出完整断言。
	send := func(d *testDevice, data map[string]any, status int) application.ExchangeResult {
		t.Helper()
		router := chi.NewRouter()
		m := practice.Module{Store: d.st.PracticeStore()}
		m.Mount(router)
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/practice/materials/exchange", bytes.NewReader(raw)))
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
		var res application.ExchangeResult
		if err = json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	// syncBoth 无参数、无返回值。最后一轮不应有重复推拉，任何学习模块错误均直接中止测试。
	syncBoth := func() {
		t.Helper()
		for i, d := range []*testDevice{a, b, a, b, a} {
			run, err := d.eng.RunSync(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			result := run.Modules[store.SyncModPractice]
			if result.Error != "" || i == 4 && result.Pushed+result.Pulled != 0 {
				t.Fatal("重复推拉或同步失败", result)
			}
		}
	}
	// add 接收设备与 CSV 文本，返回预览后全选导入的回执。未确认即产生资料、丢失行或识别为重复时失败。
	add := func(d *testDevice, text string) string {
		t.Helper()
		req := map[string]any{"action": "preview", "document": text, "format": "csv"}
		view := send(d, req, 200).Preview
		if len(view.Rows) != 2 || view.Rows[0].Status != "new" || view.Rows[1].Status != "new" {
			t.Fatal("预检错误", view)
		}
		req["action"], req["digest"], req["confirm"], req["choices"] = "import", view.Digest, true, []domain.MaterialChoice{{Index: 0}, {Index: 1}}
		return send(d, req, 200).ID
	}
	const header = "title,subject,format,ignored\n"
	const first = "锁,Go,pdf,排除列\n"
	const second = "通道,Go,book,排除列\n"
	id := add(a, header+first+second)
	if id == "" || add(b, header+second+first) != id {
		t.Fatal("离线批次没有去重")
	}
	syncBoth()
	adapter := newPracticeAdapter(t, a.st)
	receipt, err := adapter.ExportEntity(ctx, "material_batch", id, syncer.ExportOpts{})
	if err != nil || receipt == nil || receipt.EntityID != id {
		t.Fatal("保护点单条导出失败", err)
	}
	late := newPracticeDevice(t, "exchange-late", backend)
	dst := newPracticeAdapter(t, late.st)
	if _, err = dst.ApplyRemote(ctx, *receipt, nil, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	history := map[string]any{"action": "history"}
	undo := map[string]any{"action": "undo", "confirm": true, "batch": id}
	if !send(late, history, 200).Incomplete {
		t.Fatal("缺项保护点可用")
	}
	send(late, undo, 409)
	for _, d := range []*testDevice{a, b} {
		rows, err := d.st.PracticeStore().MaterialRevisions("")
		if err != nil || len(rows) != 2 {
			t.Fatal("重复创建书目", err)
		}
		if data := send(d, history, 200); len(data.Batches) != 1 || data.Batches[0].Created != 2 || data.Incomplete {
			t.Fatal("保护点不完整", data)
		}
		send(d, undo, 200)
	}
	syncBoth()
	expected, err := a.st.PracticeStore().MaterialRevisions("")
	if err != nil || len(expected) != 4 {
		t.Fatal("两端撤销重复写入", err)
	}
	if other, err := b.st.PracticeStore().MaterialRevisions(""); err != nil || !reflect.DeepEqual(other, expected) {
		t.Fatal("两端撤销未收敛", err)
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
		device := newPracticeDevice(t, "exchange-"+purpose, backend)
		target := newPracticeAdapter(t, device.st)
		slices.Reverse(records)
		if _, err = target.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		if restored := send(device, history, 200); len(restored.Batches) != 1 || !restored.Batches[0].Undone {
			t.Fatal("恢复复活了已撤销资料")
		}
		var partial []syncer.ChangeRecord
		for _, r := range records {
			if bytes.Contains(r.Payload, []byte("排除列")) {
				t.Fatal("备份包含忽略字段")
			}
			if r.EntityType != "material_batch" && r.EntityType != "archive" {
				partial = append(partial, r)
			}
		}
		if _, err = target.RestoreSnapshot(ctx, partial, syncer.ApplyOpts{}); err == nil || !strings.Contains(err.Error(), "保护点") {
			t.Fatal("丢失保护点未被拒绝", err)
		}
		if after, err := device.st.PracticeStore().MaterialRevisions(""); err != nil || !reflect.DeepEqual(expected, after) {
			t.Fatal("恢复失败未回滚", err)
		}
	}
}
