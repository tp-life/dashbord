// 在两个工作台的真实授权接口、同步引擎和独立恢复库间验证记忆。全部操作只使用测试身份和临时存储。
package adapters_test

import (
	"bytes"
	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestPracticeMemorySync 接收测试上下文 t，无返回值。未授权披露、分支丢失、删除复活、重复同步和恢复自动授权均失败。
func TestPracticeMemorySync(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "mem-a", be), newPracticeDevice(t, "mem-b", be)
	// request 接收设备和命令，返回保存结果，失败时终止。用真实 HTTP 路径覆盖事务与出站登记。
	request := func(d *testDevice, c application.MemoryCommand) {
		t.Helper()
		router := chi.NewRouter()
		// 仅使用固定的临时库身份，忽略请求头，不允许正文指定身份。
		m := practice.Module{Store: d.st.PracticeStore(), DraftOwner: func(*http.Request) string { return "tester" }}
		m.Mount(router)
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/practice/tutor/memories", bytes.NewReader(raw)))
		if rec.Code != 200 {
			t.Fatal(rec.Code, rec.Body.String())
		}
	}
	// access 接收设备，返回本机授权。读取失败时中止，不复用其他设备的许可版本。
	access := func(d *testDevice) application.MemoryAccess {
		t.Helper()
		v, err := d.st.PracticeStore().MemoryAccess("tester")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	// enable 接收设备及同步、备份开关，保存该机许可，无返回值。提交错误由接口检查。
	enable := func(d *testDevice, exchange, backup bool) {
		x := access(d)
		x.Enabled, x.Exchange, x.Backup = true, exchange, backup
		request(d, application.MemoryCommand{Action: "access", Access: x})
	}
	// list 接收设备，返回已存聚合，包括无正文删除标记。读取错误导致用例失败。
	list := func(d *testDevice) []domain.Memory {
		t.Helper()
		all, _, err := d.st.PracticeStore().MemoryList()
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	// run 接收按顺序同步的设备，返回最后一轮数据变更量。同步接口错误直接终止。
	run := func(ds ...*testDevice) int {
		t.Helper()
		n := 0
		for _, d := range ds {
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
	id := uuid.NewString()
	// edit 接收设备与新正文，更新相同编号，以上次看到的版本作为前提。无法提交时立即失败。
	edit := func(d *testDevice, text string) {
		version := ""
		if all := list(d); len(all) > 0 {
			version = all[0].Version()
		}
		request(d, application.MemoryCommand{ID: id, Version: version, Action: "review", Access: access(d), Days: 30, Fact: domain.MemoryFact{Text: text, Category: "preference", Purpose: "coach", Source: "本人复核"}})
	}
	enable(a, false, false)
	edit(a, "只在本机")
	ad := newPracticeAdapter(t, a.st)
	if _, err := ad.ExportEntity(ctx, "tutor_memory", id, syncer.ExportOpts{}); err == nil {
		t.Fatal("单条导出绕过同步授权")
	}
	// archive 接收备份用途，返回授权范围内的归档记录。准备或导出错误终止。
	archive := func(purpose string) []syncer.ChangeRecord {
		scope, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := ad.ExportAll(scope, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		return records
	}
	for _, r := range archive("full_backup") {
		if r.EntityType == "tutor_memory" {
			t.Fatal("未授权备份正文")
		}
	}
	run(a, b)
	if len(list(b)) != 0 {
		t.Fatal("默认上传记忆")
	}
	enable(a, true, false)
	run(a, b)
	if len(list(b)) != 0 {
		t.Fatal("默认读取记忆")
	}
	enable(b, true, false)
	run(b, a, b)
	if len(list(b)) != 1 {
		t.Fatal("授权后未补齐")
	}
	edit(a, "甲")
	edit(b, "乙")
	run(a, b, a, b, a)
	left, right := list(a)[0], list(b)[0]
	if len(left.Heads) != 2 || left.Version() != right.Version() {
		t.Fatal("离线分支未合并", left, right)
	}
	edit(b, "共同复核")
	if run(b, a, b, a, b) != 0 || len(list(a)[0].Heads) != 1 {
		t.Fatal("复核未收敛")
	}
	// 已核对的刷题关联随条目传输。另一台设备即使收到了完整原评级，也不能继承本机授予的读取权。
	attempt, err := a.st.PracticeStore().CreatePracticeAttempt(practice.PracticeAttempt{Slug: "two-sum", Grade: "hard"})
	if err != nil {
		t.Fatal(err)
	}
	record := domain.GoalRecord{Kind: "attempt", ID: attempt.ID}
	source := domain.MemorySource{GoalRecord: record, Version: domain.SourceStamp(record, attempt.FinishedAt.Unix(), attempt.Slug, attempt.Grade, attempt.Slug)}
	fact := list(a)[0].Heads[0].MemoryFact
	fact.Records = []domain.MemorySource{source}
	request(a, application.MemoryCommand{ID: id, Version: list(a)[0].Version(), Access: access(a), Action: "review", Fact: fact, Days: 30, Allow: []string{source.Version}})
	if run(a, b, a, b) != 0 {
		t.Fatal("关联同步未收敛")
	}
	// recall 接收设备与预期许可结果，返回空。以完整来源构造版本模拟已知摘要的客户端，确保授权由接收方独立判断。
	recall := func(d *testDevice, allowed bool) {
		t.Helper()
		m := list(d)[0]
		if len(m.Heads) != 1 || len(m.Heads[0].Records) != 1 || m.Heads[0].Records[0] != source {
			t.Fatal("来源关联丢失")
		}
		ref, _ := m.Selection(domain.MemoryBasis{Allowed: map[domain.MemorySource]bool{source: true}, Visible: map[domain.MemorySource]string{source: "hard"}})
		_, _, err := d.st.PracticeStore().TutorMemories("tester", domain.TutorInput{Purpose: "coach", Access: access(d).Revision, Memories: []domain.MemoryRef{ref}})
		if (err == nil) != allowed {
			t.Fatal("来源授权不符合预期", err)
		}
	}
	recall(a, true)
	recall(b, false)
	request(b, application.MemoryCommand{ID: id, Version: list(b)[0].Version(), Action: "grant", Access: access(b), Stamp: source.Version})
	recall(b, true)
	if run(b) != 0 {
		t.Fatal("仅在本机授权触发了同步")
	}
	enable(a, true, true)
	full := archive("full_backup")
	for _, records := range [][]syncer.ChangeRecord{full, archive("module_snapshot")} {
		third := newPracticeDevice(t, uuid.NewString(), syncer.NewMemoryBackend())
		dst := newPracticeAdapter(t, third.st)
		if _, err := dst.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		if access(third).Enabled || len(list(third)) != 1 || list(third)[0].Heads[0].Text != "共同复核" {
			t.Fatal("恢复内容不完整或自动授权")
		}
		enable(third, false, false)
		recall(third, false)
		request(third, application.MemoryCommand{ID: id, Version: list(third)[0].Version(), Action: "grant", Access: access(third), Stamp: source.Version})
		recall(third, true)
		// 原机重复恢复相同归档时条目摘要没有变化，也必须重置设备授权。
		if _, err := dst.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		enable(third, false, false)
		recall(third, false)
	}
	edit(b, "离线修改")
	request(a, application.MemoryCommand{ID: id, Version: list(a)[0].Version(), Action: "ban", Access: access(a)})
	if run(b, a, b, a, b) != 0 || !list(b)[0].Erased || len(list(b)[0].Bans) != 1 {
		t.Fatal("删除未优先或回发", list(b))
	}
	if _, err := ad.RestoreSnapshot(ctx, full, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if access(a).Enabled || !list(a)[0].Erased {
		t.Fatal("旧归档复活许可或正文")
	}
}
