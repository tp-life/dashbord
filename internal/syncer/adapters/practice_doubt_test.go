// 双设备通过学习公开接口标疑，并核对真实同步引擎、快照和整机备份的往返。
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
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeReviewDoubts 接收测试上下文 t（*testing.T），无返回值。并发标疑、原卡变更、恢复或删除后状态不符即失败。
func TestPracticeReviewDoubts(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "doubt-a", be), newPracticeDevice(t, "doubt-b", be)
	st := a.st.PracticeStore()
	c, err := st.SavePracticeCard(practice.PracticeCard{Kind: "cloze", Front: "{{c1::甲}} {{c2::乙}}", Status: "active", SourceKind: "note", SourceID: "missing-note"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(c.CreatedAt+60, 0)
	// syncDevices 接收设备列表 ds，按给定次序交换，返回总传输数。同步或模块错误不能视作收敛。
	syncDevices := func(ds ...*testDevice) int {
		t.Helper()
		n := 0
		for _, d := range ds {
			res, err := d.eng.RunSync(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			m := res.Modules[store.SyncModPractice]
			if m.Error != "" {
				t.Fatal(m.Error)
			}
			n += int(m.Pulled + m.Pushed)
		}
		return n
	}
	// call 接收设备 d、可选疑问 body 和预期状态 status，返回响应字节。读取与写入共用冻结的时钟，错误时终止。
	call := func(d *testDevice, body *domain.ReviewDoubt, status int) []byte {
		t.Helper()
		router := chi.NewRouter()
		// 固定时钟无参数，返回模拟的服务端时间，无错误。
		m := practice.Module{Store: d.st.PracticeStore(), Now: func() time.Time { return now }}
		m.Mount(router)
		method, path := "GET", "/practice/review"
		if body != nil {
			method, path = "POST", path+"/doubts"
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, path, bytes.NewReader(raw)))
		if rec.Code != status {
			t.Fatal(rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}
	// queue 接收设备 d 和预期的未解决编号 ids，返回首个卡面版本。标疑若导致评分、隐藏卡片或挖空泄漏则中止。
	queue := func(d *testDevice, ids ...string) string {
		t.Helper()
		var q struct {
			Cards  []practice.CardUnit
			Doubts []struct {
				domain.ReviewDoubt
				Title string
			}
		}
		if err := json.Unmarshal(call(d, nil, 200), &q); err != nil {
			t.Fatal(err)
		}
		if len(q.Cards) != 2 || len(q.Doubts) != len(ids) {
			t.Fatal(q)
		}
		for i, doubt := range q.Doubts {
			if doubt.ID != ids[i] || doubt.Title != "" || doubt.Solved {
				t.Fatal(doubt)
			}
		}
		return q.Cards[0].Version
	}
	syncDevices(a, b, a)
	left := domain.ReviewDoubt{ID: uuid.NewString(), Card: c.ID, Cloze: 1, Version: queue(a), Reason: "explain", Order: now.UnixMilli() - 2}
	right := left
	right.ID, right.Cloze, right.Order, right.Reason = uuid.NewString(), 2, left.Order+1, "source"
	call(a, &left, 200)
	call(a, &left, 200)
	call(b, &right, 200)
	bad := left
	bad.Cloze = 2
	call(a, &bad, 409)
	bad.ID, bad.Version = uuid.NewString(), string(bytes.Repeat([]byte("f"), 64))
	call(a, &bad, 409)
	syncDevices(b, a, b, a)
	queue(a, left.ID, right.ID)
	queue(b, left.ID, right.ID)
	ad := newPracticeAdapter(t, a.st)
	old, err := ad.ExportEntity(ctx, "review_doubt", left.ID, syncer.ExportOpts{})
	if err != nil || old == nil || bytes.Contains(old.Payload, []byte("甲")) {
		t.Fatal(old, err)
	}
	// 已解决状态不能被尚未收到回执的手机重放覆盖；旧版本同步需保留本机结果并补推。
	done := left
	done.Solved = true
	call(a, &done, 200)
	call(a, &left, 200)
	if result, err := ad.ApplyRemote(ctx, *old, &wbstore.SyncState{LocalDirty: true}, syncer.ApplyOpts{}); err != nil || !result.NeedsPush {
		t.Fatal(result, err)
	}
	syncDevices(a, b, a, b)
	queue(b, right.ID)
	if syncDevices(a, b) != 0 {
		t.Fatal("疑问收敛后仍有传输")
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
		restore := newPracticeDevice(t, "doubt-"+purpose, be)
		dst := newPracticeAdapter(t, restore.st)
		// 真实乱序投递应等到父卡到达，不能提前写入或在丢失父项时传出。
		if result, err := dst.ApplyRemote(ctx, *old, nil, syncer.ApplyOpts{}); err != nil || !result.Deferred {
			t.Fatal(result, err)
		}
		if _, err = dst.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		call(restore, &left, 200)
		queue(restore, right.ID)
		// 缺少父卡时必须先拒绝归档，原设备的未处理事项仍可读取。
		partial := slices.DeleteFunc(records, func(r syncer.ChangeRecord) bool { return r.EntityType == "archive" || r.EntityType == "card" })
		if _, err = dst.RestoreSnapshot(ctx, partial, syncer.ApplyOpts{}); err == nil {
			t.Fatal("接受了缺失原卡的疑问")
		}
		queue(restore, right.ID)
		// 旧设备仍支持评分，但尚不能识别疑问。协议能力影响远端交换，不能导致本机整机备份遗漏疑问。
		cfg, err := dst.ExportEntity(ctx, "settings", "practice", syncer.ExportOpts{})
		if err != nil || cfg == nil {
			t.Fatal(err)
		}
		cfg.DeviceID = "old-device"
		cfg.HLC = "1890000000000-00001-old-device"
		cfg.Payload = bytes.ReplaceAll(cfg.Payload, []byte(`"review_doubts":1`), []byte(`"review_doubts":0`))
		cfg.Hash, err = syncer.CanonicalHash(cfg.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = dst.ApplyRemote(ctx, *cfg, nil, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		if one, err := dst.ExportEntity(ctx, "review_doubt", right.ID, syncer.ExportOpts{}); err == nil || one != nil {
			t.Fatal("旧端收到了单条疑问")
		}
		all, err := dst.ExportAll(ctx, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range all {
			if r.EntityType == "review_doubt" {
				t.Fatal("旧端收到了全量疑问")
			}
		}
		archive, err := dst.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		all, err = dst.ExportAll(archive, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, r := range all {
			if r.EntityType == "review_doubt" {
				count++
			}
		}
		if count != 2 {
			t.Fatal("协议降级误删本机备份", count)
		}
	}
	// 面试卡即使在完整复习队列中可见，也不能成为普通疑问的来源。
	private, err := st.SavePracticeCard(practice.PracticeCard{Kind: "qa", Front: "私密问题", SourceKind: "interview", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	var q struct{ Cards []practice.CardUnit }
	if err = json.Unmarshal(call(a, nil, 200), &q); err != nil {
		t.Fatal(err)
	}
	var secret domain.ReviewDoubt
	for _, u := range q.Cards {
		if u.Card.ID == private.ID {
			secret = domain.ReviewDoubt{ID: uuid.NewString(), Card: private.ID, Version: u.Version, Order: now.UnixMilli(), Reason: "source"}
		}
	}
	if secret.Version == "" {
		t.Fatal("缺少测试卡面")
	}
	call(a, &secret, 409)
	forged := *old
	forged.EntityID = secret.ID
	forged.Payload, err = json.Marshal(secret)
	if err != nil {
		t.Fatal(err)
	}
	forged.Hash, err = syncer.CanonicalHash(secret)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := ad.ApplyRemote(ctx, forged, nil, syncer.ApplyOpts{}); err == nil || result.Applied {
		t.Fatal("接受面试卡普通标疑", result)
	}

	// 改版后旧疑问仍指向原挖空，核对提示不得把新内容当作旧题面。
	c.Front = "新题干 {{c1::甲}} {{c2::乙}}"
	if _, err = st.SavePracticeCard(*c); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(call(a, nil, 200), []byte(`"changed":true`)) {
		t.Fatal("疑问未提示原卡改版")
	}
	call(a, &right, 200)
	if err = st.DeletePracticeCard(c.ID); err != nil {
		t.Fatal(err)
	}
	syncDevices(a, b, a, b)
	if got, err := newPracticeAdapter(t, b.st).ExportEntity(ctx, "review_doubt", right.ID, syncer.ExportOpts{}); err != nil || got != nil {
		t.Fatal(got, err)
	}
}
