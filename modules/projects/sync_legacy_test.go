// 旧端升级和字段降级回归。仅使用项目模块、通用同步协议和独立临时库。
package projects

import (
	"bytes"
	"encoding/json"
	"maps"
	"testing"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// TestLegacyProjectPatch 接收 t（*testing.T，独立临时数据库），无返回值。
// 模拟旧端沿用版本元数据，修改项目说明并丢失同一条记录的其他字段。若静默覆盖配置或拒绝安全文本补丁则失败。
func TestLegacyProjectPatch(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "项目", Description: "原说明", BuildCommand: "make"})
	if err != nil {
		t.Fatal(err)
	}
	scripts, err := st.SetProjectScripts(p.ID, []ProjectScript{{Name: "构建", Command: "make", Env: []EnvVar{{Key: "MODE", Value: "fixture"}}}})
	if err != nil {
		t.Fatal(err)
	}
	a := NewProjectsAdapter(st)
	exported, err := a.ExportEntity(t.Context(), "project", p.ID, syncer.ExportOpts{})
	if err != nil || exported == nil {
		t.Fatal("缺少基线", err)
	}
	base := &wbstore.SyncState{BaseHash: exported.Hash, BaseHLC: "1800000000000-00001-first", FieldHLCs: maps.Clone(exported.FieldHLCs)}
	var old projectPayload
	if err = json.Unmarshal(exported.Payload, &old); err != nil {
		t.Fatal(err)
	}
	old.Description = "旧端新说明"
	old.BuildCommand = ""
	old.Scripts = nil
	rec := *exported
	rec.BaseHLC = base.BaseHLC
	rec.HLC = "1800000001000-00001-old"
	rec.Payload, rec.Hash = syncer.MarshalAndHash(old)
	res, err := a.ApplyRemote(t.Context(), rec, base, syncer.ApplyOpts{LocalDeviceID: "first"})
	if err != nil || !res.NeedsPush || res.Conflict == nil || res.Conflict.Kind != "field_conflict" {
		t.Fatal("旧端整条写回未产生可核对的差异", err)
	}
	got, err := st.GetProject(p.ID)
	if err != nil || got.Description != old.Description || got.BuildCommand != p.BuildCommand {
		t.Fatal("安全文本或受保护配置处理错误", err)
	}
	current, err := st.GetProjectScripts(p.ID)
	if err != nil || len(current) != 1 || current[0].ID != scripts[0].ID || len(current[0].Env) != 1 {
		t.Fatal("旧端抹去了脚本或本机凭据", err)
	}
	for _, body := range []string{res.Conflict.LocalPayload, res.Conflict.RemotePayload} {
		var candidate projectPayload
		if json.Unmarshal([]byte(body), &candidate) != nil || candidate.Description != old.Description || bytes.Contains([]byte(body), []byte("fixture")) {
			t.Fatal("候选丢失独立修改或含未授权的凭据")
		}
	}
}

// TestLegacyPlanWithoutParent 接收 t（*testing.T，独立临时数据库），无返回值。
// 旧端无前序的高时钟记录和旧墓碑不得覆盖已有字段基线的任务。现有标题和工作流必须保留。
func TestLegacyPlanWithoutParent(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "项目"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "本机标题"})
	if err != nil {
		t.Fatal(err)
	}
	a := NewProjectsAdapter(st)
	rec, err := a.ExportEntity(t.Context(), "task", task.ID, syncer.ExportOpts{})
	if err != nil || rec == nil {
		t.Fatal("缺少任务基线", err)
	}
	base := &wbstore.SyncState{BaseHash: rec.Hash, BaseHLC: "1800000000000-00001-first", FieldHLCs: rec.FieldHLCs}
	var old projectTaskPayload
	if err = json.Unmarshal(rec.Payload, &old); err != nil {
		t.Fatal(err)
	}
	old.Title = "不应自动覆盖"
	rec.HLC = "1800000001000-00001-old"
	rec.FieldHLCs = nil
	rec.Payload, rec.Hash = syncer.MarshalAndHash(old)
	for _, deleted := range []bool{false, true} {
		rec.Deleted = deleted
		if deleted {
			rec.Payload = nil
			rec.Hash = "deleted"
		}
		res, err := a.ApplyRemote(t.Context(), *rec, base, syncer.ApplyOpts{LocalDeviceID: "first"})
		if err != nil || !res.NeedsPush || res.Conflict == nil {
			t.Fatal("无直接前序时应保留本机任务和核对依据", err)
		}
		got, err := a.ExportEntity(t.Context(), "task", task.ID, syncer.ExportOpts{})
		if err != nil || got == nil || got.Hash != base.BaseHash {
			t.Fatal("旧端改变了任务", err)
		}
	}
}

// TestLegacyPlanReplay 接收 t（*testing.T，独立临时库），无返回值。逐次核对合入回执，
// 复现旧端升级与空白设备遇到相同历史时的两种前序。误清除待推送编辑或丢失冲突候选均失败。
func TestLegacyPlanReplay(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "升级回放"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "旧端已发布"})
	if err != nil {
		t.Fatal(err)
	}
	a := NewProjectsAdapter(st)
	local, err := a.ExportEntity(t.Context(), "task", task.ID, syncer.ExportOpts{})
	if err != nil || local == nil {
		t.Fatal("缺少任务基线", err)
	}
	const (
		seed      = "1800000000000-000001-first"
		branch    = "1800000001000-000001-new"
		old       = "1800000002000-000001-old"
		confirmed = "1800000003000-000001-new"
		pending   = "1800000005000-000001-local"
	)
	opts := syncer.ApplyOpts{LocalDeviceID: "local"}
	candidate := *local
	var payload projectTaskPayload
	if err := json.Unmarshal(candidate.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	payload.Title = "早期分支"
	candidate.Payload, candidate.Hash = syncer.MarshalAndHash(payload)
	candidate.HLC, candidate.BaseHLC = branch, seed
	if err := exportFields(&candidate, nil, "new"); err != nil {
		t.Fatal(err)
	}
	// 本机已发布的正文无需重发。相同的分支遇到真正的离线编辑时必须保留出站，不能仅凭时间跳过。
	base := &wbstore.SyncState{BaseHash: local.Hash, BaseHLC: old}
	res, err := a.ApplyRemote(t.Context(), candidate, base, opts)
	if err != nil || res.Applied || res.NeedsPush || res.Conflict == nil || res.Conflict.Kind != "edit_conflict" {
		t.Fatal("重放已发布的分支改变了账本或丢失核对记录", err)
	}
	base.BaseHash, base.LocalDirty, base.LocalHLC = "offline-base", true, pending
	res, err = a.ApplyRemote(t.Context(), candidate, base, opts)
	if err != nil || !res.NeedsPush || res.Conflict == nil {
		t.Fatal("未发布编辑不能当作已收敛的旧分支", err)
	}
	// 完整内容相同也必须查验前序。非直接后继保持本机时钟，直接后继用真实发布时钟接收下一条决议。
	local.HLC = confirmed
	for parent, want := range map[string]string{seed: pending, old: confirmed} {
		local.BaseHLC = parent
		res, err = a.ApplyRemote(t.Context(), *local, base, opts)
		if err != nil || !res.Applied || res.NeedsPush || res.Conflict != nil || res.NewHLC != want {
			t.Fatal("相同正文错误确认了重放前序", parent, res.NewHLC, err)
		}
	}

	// 旧设备完成任务后只上传整秒，原库仍有小数。模拟旧格式已发布、用户在新版
	// 决议中保留旧标题并重新打开任务。中间分支只应留下冲突备份，不得再写一个本机版本。
	done := time.Unix(1800000001, 123456789).UTC()
	task.Status, task.DoneAt = TaskDone, &done
	if _, err = st.SyncUpsertTask(*task); err != nil {
		t.Fatal(err)
	}
	legacy := toTaskPayload(*task)
	legacy.DoneAt = syncer.TruncTimePtr(&done)
	_, published := syncer.MarshalAndHash(legacy)
	base = &wbstore.SyncState{BaseHash: published, BaseHLC: old}
	res, err = a.ApplyRemote(t.Context(), candidate, base, opts)
	if err != nil || res.Applied || res.NeedsPush || res.Conflict == nil || res.Conflict.Kind != "edit_conflict" || base.BaseHash != published {
		t.Fatal("旧库完成时间精度变化被当作本机修改", res, err)
	}
	got, err := st.GetTask(task.ID)
	if err != nil || got == nil || got.DoneAt == nil || !got.DoneAt.Equal(done) {
		t.Fatal("比较旧摘要时截断了本机完成时间", err)
	}
	// 即使整秒投影吻合，本机尚未发布，或其他字段与基线不同，仍不能清除本机编辑。
	legacy.Title = "另一条基线"
	_, different := syncer.MarshalAndHash(legacy)
	for _, offline := range []*wbstore.SyncState{
		{BaseHash: published, BaseHLC: old, LocalDirty: true, LocalHLC: pending},
		{BaseHash: different, BaseHLC: old},
	} {
		res, err = a.ApplyRemote(t.Context(), candidate, offline, opts)
		if err != nil || !res.NeedsPush || res.Conflict == nil {
			t.Fatal("时间精度兼容误清除真实差异", res, err)
		}
	}
	payload.Title, payload.TaskType = task.Title, "bug"
	payload.Estimate, payload.Acceptance = 5, "核对升级后的计划"
	decision := syncer.ChangeRecord{EntityType: "task", EntityID: task.ID, HLC: confirmed, BaseHLC: old}
	decision.Payload, decision.Hash = syncer.MarshalAndHash(payload)
	if err := exportFields(&decision, nil, "new"); err != nil {
		t.Fatal(err)
	}
	res, err = a.ApplyRemote(t.Context(), decision, base, opts)
	if err != nil || !res.Applied || !res.NotifyChange || res.NeedsPush || res.Conflict != nil || res.NewHash != decision.Hash {
		t.Fatal("人工决议没有直接接续旧端发布", res, err)
	}
	got, err = st.GetTask(task.ID)
	if err != nil || got == nil || got.Title != task.Title || got.TaskType != "bug" || got.Status != TaskTodo || got.DoneAt != nil ||
		got.Work == nil || got.Work.Estimate != payload.Estimate || got.Work.Acceptance != payload.Acceptance {
		t.Fatal("重放决议后分类、工作明细或重新打开的状态丢失", err)
	}
}

// TestUnknownNestedProjectFields 接收 t（*testing.T，管理临时库），无返回值。
// 未来版本的嵌套字段必须阻止普通写入、预览和实际恢复，错误不含原值且未留下半条项目。
func TestUnknownNestedProjectFields(t *testing.T) {
	_, st := openTestProjectsStore(t)
	a := NewProjectsAdapter(st)
	rec := syncer.ChangeRecord{EntityType: "project", EntityID: "future", Payload: json.RawMessage(`{"name":"未来项目","scripts":[{"name":"构建","command":"make","future_option":"fixture-private"}]}`)}
	var err error
	rec.Hash, err = syncer.CanonicalHash(rec.Payload)
	if err != nil {
		t.Fatal(err)
	}
	_, normal := a.ApplyRemote(t.Context(), rec, nil, syncer.ApplyOpts{})
	_, preview := a.restoreItems(t.Context(), []syncer.ChangeRecord{rec})
	_, restore := a.RestoreSnapshot(t.Context(), []syncer.ChangeRecord{rec}, syncer.ApplyOpts{})
	for _, failure := range []error{normal, preview, restore} {
		if failure == nil || bytes.Contains([]byte(failure.Error()), []byte("fixture-private")) {
			t.Fatal("未来字段未拒绝或错误泄密")
		}
	}
	if _, err := st.GetProject(rec.EntityID); err != ErrNotFound {
		t.Fatal("不兼容数据已写入", err)
	}
}

// TestFutureLedgerWithoutRow 接收 t（*testing.T，独立临时库），无返回值。
// 模拟降级后的本机只有未来版本账本而当前程序找不到正文。单条、全量、恢复和远端删除都不得清空账本。
// 测试独占临时库，逐步提交内核操作，无需跨适配器加锁或在业务事务内访问账本。
func TestFutureLedgerWithoutRow(t *testing.T) {
	_, st := openTestProjectsStore(t)
	a := NewProjectsAdapter(st)
	base := wbstore.SyncState{Module: SyncModProjects, EntityType: "task", EntityID: "future",
		BaseHash: "future-record", BaseHLC: "1800000000000-00001-first", FieldHLCs: map[string]string{"v": "projects/9"}}
	if err := st.wb.UpsertSyncState(base); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	rec := syncer.ChangeRecord{EntityType: base.EntityType, EntityID: base.EntityID, Deleted: true, BaseHLC: base.BaseHLC, HLC: "1800000001000-00001-old"}
	_, single := a.ExportEntity(ctx, base.EntityType, base.EntityID, syncer.ExportOpts{})
	_, all := a.ExportAll(ctx, syncer.ExportOpts{})
	_, apply := a.ApplyRemote(ctx, rec, &base, syncer.ApplyOpts{})
	_, restore := a.RestoreSnapshot(ctx, nil, syncer.ApplyOpts{})
	if single == nil || all == nil || apply == nil || restore == nil {
		t.Fatal("未来版本账本被当成不存在或可以覆盖的记录")
	}
	got, err := st.wb.GetSyncState(base.Module, base.EntityType, base.EntityID)
	if err != nil || got == nil || got.BaseHash != base.BaseHash || got.Deleted || got.FieldHLCs["v"] != "projects/9" {
		t.Fatal("降级客户端重写了原账本", err)
	}
}

// TestPortableFieldIdentity 接收 t（*testing.T，隔离项目库），无返回值。
// 结构字段重名、映射重复身份或无效字符不能借同步、冲突确认或恢复写入。不同大小写的用户标识必须分别保留。
func TestPortableFieldIdentity(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	a := NewProjectsAdapter(st)
	ctx := t.Context()
	for _, raw := range []string{
		`{"name":"fixture-private","Name":"第二份"}`,
		`{"name":"项目","scripts":[{"name":"构建","command":"fixture-private","co\u006dmand":"make"}]}`,
		`{"name":"项目","knowledge":{"fixture-private":1,"fixture-private":2}}`,
		"{\"name\":\"fixture-private\xff\"}",
	} {
		row := syncer.ChangeRecord{EntityType: "project", EntityID: "p", Payload: json.RawMessage(raw)}
		// 摘要规范化可能已经折叠重复键。即使收到对应摘要，也必须核对原文再作合入判断。
		hash, err := syncer.CanonicalHash(row.Payload)
		if err != nil {
			t.Fatal(err)
		}
		row.Hash = hash
		_, merge := a.ApplyRemote(ctx, row, nil, syncer.ApplyOpts{})
		resolve := a.ApplyConflictPayload(ctx, row.EntityType, row.EntityID, row.Payload, false, syncer.ApplyOpts{})
		_, preview := a.restoreItems(ctx, []syncer.ChangeRecord{row})
		_, write := a.RestoreSnapshot(ctx, []syncer.ChangeRecord{row}, syncer.ApplyOpts{})
		for _, failure := range []error{merge, resolve, preview, write} {
			if failure == nil || bytes.Contains([]byte(failure.Error()), []byte("fixture-private")) {
				t.Fatal("歧义字段被接受或错误泄露原文", failure)
			}
		}
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("无效冲突决议登记了出站", n, err)
	}
	row := syncer.ChangeRecord{EntityType: "project", EntityID: "p", Payload: json.RawMessage(`{"name":"项目","knowledge":{"Doc":1,"doc":3}}`)}
	if _, err := a.RestoreSnapshot(ctx, []syncer.ChangeRecord{row}, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetProjectForSync("p")
	if err != nil || got == nil || got.Knowledge["Doc"] != 1 || got.Knowledge["doc"] != 3 {
		t.Fatal("大小写不同的资料标识未能独立恢复", err)
	}
	if checkPortableFields("run_profile", json.RawMessage(`{"definition":{"refs":{"PATH":"A","Path":"B"}}}`)) != nil ||
		checkPortableFields("task", json.RawMessage(`{"checklist":{"id":{"title":"a","Title":"b"}}}`)) == nil {
		t.Fatal("映射键和内部结构字段使用了错误的比较规则")
	}
}
