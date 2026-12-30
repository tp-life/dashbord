// 在单独的临时库验证故障补偿、旧设备协商以及恢复中断。只使用内核公开的同步钩子，不操作宿主的账本表。
package practice

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeRegistrationRetry 接收测试上下文 t，无返回值。检查业务提交后的登记失败与进程重建，漏登、重复或远端覆盖时失败。
func TestPracticeRegistrationRetry(t *testing.T) {
	wb, st := openTestPracticeStore(t)
	unavailable := errors.New("模拟登记服务不可用")
	failing := true
	count := 0
	// 单线程模拟宿主钩子，接收模块、类型、稳定键与删除标记。只在服务恢复后对目标草稿计数，失败不产生回执。
	wb.SetSyncHook(func(mod, kind, id string, deleted bool) error {
		if failing {
			return unavailable
		}
		if kind == "draft" {
			if mod != SyncModPractice || id != "two-sum" || deleted {
				t.Fatal("补登键错误", mod, id, deleted)
			}
			count++
		}
		return nil
	})
	for _, code := range []string{"第一稿", "第二稿"} {
		if err := st.SavePracticeDraft("two-sum", code); err != nil {
			t.Fatal(err)
		}
	}
	reopened := NewStore(wb)
	ad := NewPracticeAdapter(reopened)
	if rows, err := ad.ExportAll(t.Context(), syncer.ExportOpts{}); !errors.Is(err, unavailable) || rows != nil {
		t.Fatal("登记失败仍交付全量结果", err)
	}
	remote := makeRec("draft", "two-sum", practiceDraftPayload{Code: "其他设备"})
	if result, err := ad.ApplyRemote(t.Context(), remote, nil, syncer.ApplyOpts{}); err == nil || !result.Deferred {
		t.Fatal("登记前未拦截同键合入", err)
	}
	m := Module{Store: reopened}
	// retry 接收预期 HTTP 状态码 status（int），无返回值。失败时不能报告已登记，重复成功也不能再写业务数据。
	retry := func(status int) {
		t.Helper()
		w := httptest.NewRecorder()
		m.handleRetrySync(w, httptest.NewRequest("POST", "/practice/settings/retry-sync", nil))
		if w.Code != status || status == 200 && w.Body.String() != "{\"pending_sync\":0}\n" {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	retry(503)
	failing = false
	retry(200)
	retry(200)
	if d, err := reopened.GetPracticeDraft("two-sum"); err != nil || d.Code != "第二稿" || count != 1 {
		t.Fatal("未按最后一次修改补登", count, err)
	}
	// 在临时库模拟读取后半段损坏。前面读到的完整草稿也不能作为成功快照返回。
	if _, err := wb.DB().Exec("ALTER TABLE practice_card_reviews RENAME TO practice_unavailable"); err != nil {
		t.Fatal(err)
	}
	if rows, err := ad.ExportAll(t.Context(), syncer.ExportOpts{}); err == nil || rows != nil {
		t.Fatal("查询失败产生残缺导出")
	}
	if scope, err := ad.PrepareDeviceArchive(t.Context(), syncer.ExportOpts{}, "full_backup"); err == nil || scope != nil {
		t.Fatal("读取损坏时不应签发归档")
	}
}

// TestPracticeLegacyExchange 接收测试上下文 t，无返回值。混用时仅开放旧端可读集合，升级后补传且迟到的声明不能回退版本。
func TestPracticeLegacyExchange(t *testing.T) {
	_, st := openTestPracticeStore(t)
	ctx := t.Context()
	ad := NewPracticeAdapter(st)
	id := uuid.NewString()
	g := domain.Goal{Title: "复习", Subject: "并发", Criteria: "独立完成", Status: "active", Minutes: 30, Nodes: []domain.Node{{ID: "n", Title: "闭卷回忆", Minutes: 5}}}
	if err := application.ConfirmGoal(ctx, st, application.GoalEdit{ID: id, Operation: id, Goal: g}); err != nil {
		t.Fatal(err)
	}
	if err := st.SavePracticeDraft("two-sum", "普通草稿"); err != nil {
		t.Fatal(err)
	}
	// observe 接收偏好消息 body 和单调时钟 clock（string），模拟新旧兼容声明乱序到达，合入错误时终止。
	observe := func(body any, clock string) {
		t.Helper()
		r := makeRec("settings", "practice", body)
		r.DeviceID, r.HLC = "other", clock
		if _, err := ad.ApplyRemote(ctx, r, nil, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	observe(DefaultPracticeSettings(), "0000000000001-00000-other")
	for _, kind := range []string{"goal", "revision", "study_day", "plan_revision", "session", "resume", "tutor_memory", "future_learning"} {
		if legacySyncEntity(kind) {
			t.Fatal("放行未知类型", kind)
		}
		if row, err := ad.ExportEntity(ctx, kind, id, syncer.ExportOpts{}); row != nil || err == nil {
			t.Fatal("未拦截旧端单项", kind)
		}
	}
	rows, err := ad.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rows {
		if !legacySyncEntity(r.EntityType) {
			t.Fatal("旧端收到新实体", r.EntityType)
		}
		found = found || r.EntityType == "draft"
	}
	if !found {
		t.Fatal("误删可兼容的草稿")
	}
	scope, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, "full_backup")
	if err != nil {
		t.Fatal(err)
	}
	goal, err := ad.ExportEntity(scope, "goal", id, syncer.ExportOpts{})
	if err != nil || goal == nil {
		t.Fatal("混用限制误伤独立备份", err)
	}
	// 模拟上层就地改写已交付的缓冲区，下一次读取仍须满足同一张清单。
	goal.Payload[0] = 0
	all, err := ad.ExportAll(scope, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = validateSnapshot(all); err != nil {
		t.Fatal(err)
	}
	for i := range all {
		all[i].Payload[0] = 0
		all[i].EntityID = ""
	}
	again, err := ad.ExportEntity(scope, "goal", id, syncer.ExportOpts{})
	if err != nil || again == nil || !json.Valid(again.Payload) {
		t.Fatal("冻结内容被调用方污染", err)
	}
	cancelled, cancel := context.WithCancel(scope)
	cancel()
	if records, err := ad.ExportAll(cancelled, syncer.ExportOpts{}); err == nil || records != nil {
		t.Fatal("取消后仍交付归档")
	}
	observe(ratingSettings(DefaultPracticeSettings()), "0000000000003-00000-other")
	observe(DefaultPracticeSettings(), "0000000000002-00000-other")
	if row, err := ad.ExportEntity(ctx, "goal", id, syncer.ExportOpts{}); err != nil || row == nil || row.Hash != again.Hash {
		t.Fatal("升级后未能补传目标", err)
	}
	rows, err = ad.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.EntityType == "goal" && r.Hash == again.Hash {
			return
		}
	}
	t.Fatal("升级后全量导出漏掉目标")
}

// TestPracticeRestoreReceipt 接收测试上下文 t，无返回值。验证摘要过期、恢复中断、迟到回执和核销重试，任何保护失效即中止。
func TestPracticeRestoreReceipt(t *testing.T) {
	wb, st := openTestPracticeStore(t)
	ad := NewPracticeAdapter(st)
	ctx := t.Context()
	// capture 无参数，返回本机保护范围内全部记录，准备或导出失败终止。保护点仅保存在本次测试内存。
	capture := func() []syncer.ChangeRecord {
		t.Helper()
		scope, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, "pre_restore_guard")
		if err != nil {
			t.Fatal(err)
		}
		rows, err := ad.ExportAll(scope, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	// arm 接收副本号 key（string）与本机模式 local（bool），返回单次授权上下文。远端队列替身只响应取消。
	arm := func(key string, local bool) context.Context {
		t.Helper()
		request := ad.WithRestorePolicyV1(ctx, false)
		check := func(ctx context.Context) error { return ctx.Err() }
		if local {
			request = ad.WithLocalRestoreV1(ctx)
			check = nil
		}
		if err := ad.BindRestoreGuardV1(request, capture()); err != nil {
			t.Fatal(err)
		}
		if err := ad.ArmRestoreV1(request, key, true, nil, check); err != nil {
			t.Fatal(err)
		}
		return request
	}
	if err := st.SavePracticeDraft("two-sum", "备份时"); err != nil {
		t.Fatal(err)
	}
	source := capture()
	stale := arm("stale", false)
	if err := st.SavePracticeDraft("two-sum", "确认前已修改"); err != nil {
		t.Fatal(err)
	}
	if _, err := ad.RestoreSnapshot(stale, source, syncer.ApplyOpts{}); err == nil {
		t.Fatal("过期预览覆盖了新稿")
	}
	before := capture()
	first := arm("first", false)
	if _, err := ad.RestoreSnapshot(first, source, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	// 模拟在数据库提交与宿主回执之间重启，新的适配器不能通过无保护的恢复或远端日志绕开暂停标志。
	reopened := NewPracticeAdapter(NewStore(wb))
	if key, op, err := reopened.PendingRestoreV1(ctx); err != nil || key != "first" || op == "" {
		t.Fatal("缺少中断标志", key, op, err)
	}
	if _, err := reopened.RestoreSnapshot(ctx, before, syncer.ApplyOpts{}); err == nil {
		t.Fatal("绕过保护点")
	}
	if result, err := reopened.ApplyRemote(ctx, makeRec("draft", "two-sum", practiceDraftPayload{Code: "迟到"}), nil, syncer.ApplyOpts{}); err == nil || !result.Deferred {
		t.Fatal("未阻止中断期间写入", err)
	}
	second := arm("second", true)
	if _, err := ad.RestoreSnapshot(second, before, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if err := ad.FinishRestoreV1(first, false); err == nil {
		t.Fatal("旧回执清除了新标志")
	}
	// 本机恢复要先补登。失败时需允许原请求重试，且不能提前解除同步暂停。
	wb.SetSyncHook(func(string, string, string, bool) error { return errors.New("模拟回执故障") })
	if err := ad.FinishRestoreV1(second, true); err == nil {
		t.Fatal("登记失败仍核销")
	}
	if key, _, err := ad.PendingRestoreV1(ctx); err != nil || key != "second" {
		t.Fatal("中断标志丢失", key, err)
	}
	wb.SetSyncHook(nil)
	if err := ad.FinishRestoreV1(second, true); err != nil {
		t.Fatal(err)
	}
	if key, _, err := ad.PendingRestoreV1(ctx); err != nil || key != "" {
		t.Fatal("未解除中断", key, err)
	}
	if d, err := st.GetPracticeDraft("two-sum"); err != nil || d.Code != "确认前已修改" {
		t.Fatal("保护副本未恢复新稿", err)
	}
}
