// 通过真实学习接口、同步引擎和空白设备恢复验证重练，避免只验证单页内存。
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
	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeRelearnSync 接收测试上下文 t，无返回值。跨端并发、乱序备份、独立挖空、撤销或权限不一致即失败。
func TestPracticeRelearnSync(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "learn-a", be), newPracticeDevice(t, "learn-b", be)
	st := a.st.PracticeStore()
	card, err := st.SavePracticeCard(practice.PracticeCard{Kind: "cloze", Front: "{{c1::甲}} {{c2::乙}}", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(card.CreatedAt+30, 0).UTC()
	// exchange 接收设备列表 ds，依次交换后返回最后一轮变更数。模块失败时中断，不能以失败冒充零传输。
	exchange := func(ds ...*testDevice) int {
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
			n = int(mr.Pulled + mr.Pushed)
		}
		return n
	}
	// call 接收设备 d、路径 path、请求体 body 和预期状态码 status，返回响应数据。空请求体表示读取，编码或状态错误即失败。
	call := func(d *testDevice, path string, body any, status int) []byte {
		t.Helper()
		router := chi.NewRouter()
		// 测试时钟无参数，返回当前模拟时刻，无异常。两台设备共用同一时刻以验证同秒并发。
		m := practice.Module{Store: d.st.PracticeStore(), Now: func() time.Time { return now }}
		m.Mount(router)
		method := "GET"
		if body != nil {
			method = "POST"
		}
		buf, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, "/practice/"+path, bytes.NewReader(buf)))
		if rec.Code != status {
			t.Fatal(path, rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}
	// queue 接收设备 d、预期的重练次数 repeats，负数要求无重练。返回首个单元，串空、重复评分或丢失进度即失败。
	queue := func(d *testDevice, repeats int) practice.CardUnit {
		t.Helper()
		var q struct{ Cards, Relearn []practice.CardUnit }
		if err := json.Unmarshal(call(d, "review", nil, 200), &q); err != nil {
			t.Fatal(err)
		}
		if repeats < 0 {
			if len(q.Relearn) != 0 {
				t.Fatal(q.Relearn)
			}
			return practice.CardUnit{}
		}
		if len(q.Cards) != 1 || q.Cards[0].Cloze != 2 || len(q.Relearn) != 1 || q.Relearn[0].Repeats != repeats || q.Relearn[0].Cloze != 1 || q.Relearn[0].Schedule.TotalCount != 1 {
			t.Fatal(q)
		}
		return q.Relearn[0]
	}
	exchange(a, b, a)
	id := uuid.NewString()
	grade := map[string]any{"grade": "again", "operation": id, "cloze": 1, "relearn": true}
	call(a, "cards/"+card.ID+"/review", grade, 200)
	call(a, "cards/"+card.ID+"/review", grade, 200)
	u := queue(a, 0)
	exchange(a, b, a)
	if queue(b, 0).Review != id {
		t.Fatal("另一端未关联原评分")
	}
	const route = "review/relearn"
	step := domain.RelearnEvent{ID: uuid.NewString(), Review: id, Card: card.ID, Version: u.Version, Cloze: 1, Action: "repeat", Order: u.Order + 1}
	finish := step
	finish.ID = uuid.NewString()
	finish.Action = "finish"
	call(a, route, step, 200)
	call(a, route, step, 200)
	queue(a, 1)
	call(b, route, finish, 200)
	queue(b, -1)
	exchange(b, a, b)
	queue(a, -1)
	queue(b, -1)
	undo := step
	undo.ID = uuid.NewString()
	undo.Action = "undo"
	undo.Target = finish.ID
	call(b, route, undo, 200)
	exchange(b, a, b)
	queue(a, 1)
	queue(b, 1)
	if exchange(a) != 0 || exchange(b) != 0 {
		t.Fatal("重练收敛后仍有传输")
	}
	ad := newPracticeAdapter(t, a.st)
	old, err := ad.ExportEntity(ctx, "relearn", step.ID, syncer.ExportOpts{})
	if err != nil || old == nil {
		t.Fatal(err)
	}
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		scope, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := ad.ExportAll(scope, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(records)
		c := newPracticeDevice(t, "learn-"+purpose, be)
		dst := newPracticeAdapter(t, c.st)
		if _, err = dst.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		queue(c, 1)
		// 故意移除完成步骤。即使没有归档摘要保护，也应拒绝丢失撤销目标的恢复并保留原状态。
		var partial []syncer.ChangeRecord
		for _, r := range records {
			if r.EntityType != "archive" && r.EntityID != finish.ID {
				partial = append(partial, r)
			}
		}
		if _, err = dst.RestoreSnapshot(ctx, partial, syncer.ApplyOpts{}); err == nil {
			t.Fatal("接受了缺失撤销目标的重练")
		}
		queue(c, 1)
	}
	now = now.AddDate(0, 0, 90)
	queue(a, -1)
	now = now.AddDate(0, 0, -90)
	if err = st.DeletePracticeCardReview(id); err != nil {
		t.Fatal(err)
	}
	exchange(a, b, a, b)
	queue(b, -1)
	if res, err := ad.ApplyRemote(ctx, *old, nil, syncer.ApplyOpts{}); err != nil || res.Applied {
		t.Fatal("撤销后复活", res, err)
	}
	if got, err := ad.ExportEntity(ctx, "relearn", step.ID, syncer.ExportOpts{}); err != nil || got != nil {
		t.Fatal(got, err)
	}
	grade["operation"] = uuid.NewString()
	call(a, "cards/"+card.ID+"/review", grade, 200)
	u = queue(a, 0)
	// 替换答案且移除第二个挖空会改变评分身份，必须拒绝。随后只改上下文，验证旧重练票据确实失效。
	card.Front = "{{c1::新版}}"
	if _, err = st.SavePracticeCard(*card); err == nil {
		t.Fatal("允许新答案复用旧排期")
	}
	card.Front = "新版上下文：{{c1::甲}} {{c2::乙}}"
	if _, err = st.SavePracticeCard(*card); err != nil {
		t.Fatal(err)
	}
	step.ID = uuid.NewString()
	step.Review = u.Review
	call(a, route, step, 409)
	queue(a, -1)
	private, err := st.SavePracticeCard(practice.PracticeCard{Kind: "cloze", Front: "{{c1::私密}}", SourceKind: "interview", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	secret := uuid.NewString()
	grade["operation"] = secret
	call(a, "cards/"+private.ID+"/review", grade, 200)
	records, err := ad.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if r.EntityID == secret {
			t.Fatal("泄露面试重练", r.EntityType)
		}
	}
	if err = st.DeletePracticeCard(card.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := ad.ExportEntity(ctx, "relearn", u.Review, syncer.ExportOpts{}); err != nil || got != nil {
		t.Fatal(got, err)
	}
}
