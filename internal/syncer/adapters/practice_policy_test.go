// 双端通过正式 HTTP 入口模拟策略切换，包含新评分打断、离线分支和独立整机归档恢复。
package adapters_test

import (
	"bytes"
	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticePolicySync 接收测试上下文 t，无返回值。重放、预览校验、分支保留、恢复或再同步不符时失败。
func TestPracticePolicySync(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "policy-a", be), newPracticeDevice(t, "policy-b", be)
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	type head struct {
		ID     string               `json:"id"`
		Policy domain.ReviewPolicy  `json:"policy"`
		Before *domain.ReviewPolicy `json:"before"`
	}
	type response struct {
		Waiting bool   `json:"waiting"`
		Head    head   `json:"head"`
		Token   string `json:"token"`
		Before  []int  `json:"before"`
		After   []int  `json:"after"`
		Units   int    `json:"units"`
	}
	// request 接收设备、操作路径、参数、凭据与期望状态，返回读取或预览结果。确认回执单独解析，错误立即终止。
	request := func(d *testDevice, path string, p domain.ReviewPolicy, token string, status int) response {
		t.Helper()
		router := chi.NewRouter()
		// 固定两端时钟，跨日变更由用例显式推进，无参数无错误。
		m := practice.Module{Store: d.st.PracticeStore(), Now: func() time.Time { return now }}
		m.Mount(router)
		method := "POST"
		if path == "" {
			method = "GET"
		}
		data, err := json.Marshal(map[string]any{"target": p, "token": token})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, "/practice/review-policy"+path, bytes.NewReader(data)))
		if rec.Code != status {
			t.Fatalf("%s 返回 %d %s", path, rec.Code, rec.Body.String())
		}
		var out response
		if status == 200 {
			var dst any = &out
			if path == "/confirm" {
				dst = &out.Head
			}
			if err = json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	// exchange 接收有序设备列表，无返回值。内核模块级错误也需要立即中止。
	exchange := func(devices ...*testDevice) {
		t.Helper()
		for _, d := range devices {
			r, err := d.eng.RunSync(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if msg := r.Modules[store.SyncModPractice].Error; msg != "" {
				t.Fatal(msg)
			}
		}
	}
	fixed := domain.ReviewPolicy{Algorithm: "fixed", Version: "1", Days: []int{2, 4, 8}, Failure: "reset"}
	if !request(a, "", fixed, "", 200).Waiting {
		t.Fatal("空白同步设备不应提前选定策略")
	}
	exchange(a)
	if v := request(a, "", fixed, "", 200); v.Waiting || v.Head.Policy.Algorithm != "fsrs" {
		t.Fatalf("未解除首次同步等待 %+v", v)
	}
	// answer 接收一次有效评分，写入同一题目，不返回值。每次都是真实新事件，写入失败立即停止。
	answer := func(grade string) {
		t.Helper()
		if _, err := a.st.PracticeStore().CreatePracticeAttempt(practice.PracticeAttempt{Slug: "channel", Grade: grade, FinishedAt: now, StartedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	answer("good")
	v := request(a, "/preview", fixed, "", 200)
	if v.Units != 1 || len(v.Before) != 90 || len(v.After) != 90 || v.Before[3] != 1 || v.After[2] != 1 {
		t.Fatalf("比较不正确 %+v", v)
	}
	if request(a, "", fixed, "", 200).Head.ID != v.Head.ID {
		t.Fatal("预览已经修改排期")
	}
	answer("again")
	request(a, "/confirm", fixed, v.Token, 409)
	// change 接收目标设备与目标策略，返回确认后的版本。每次均重新取得确认凭据。
	change := func(d *testDevice, p domain.ReviewPolicy) head {
		preview := request(d, "/preview", p, "", 200)
		return request(d, "/confirm", p, preview.Token, 200).Head
	}
	switched := change(a, fixed)
	exchange(a, b)
	if request(b, "", fixed, "", 200).Head.ID != switched.ID {
		t.Fatal("策略未到达另一台设备")
	}
	now = now.AddDate(0, 0, 1)
	answer("good")
	restored := change(a, *switched.Before)
	if restored.Policy.Algorithm != "fsrs" {
		t.Fatal("回退未恢复新用户原参数")
	}
	attempts, err := a.st.PracticeStore().ListPracticeAttempts("")
	if err != nil || len(attempts) != 3 {
		t.Fatal("回退丢失作答", attempts, err)
	}
	exchange(a, b)
	left, right := change(a, fixed), change(b, domain.DefaultPolicy(false))
	exchange(b, a, b, a)
	winner := max(left.ID, right.ID)
	ad := newPracticeAdapter(t, a.st)
	scope, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, "full_backup")
	if err != nil {
		t.Fatal(err)
	}
	records, err := ad.ExportAll(scope, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	c := newPracticeDevice(t, "policy-c", be)
	if _, err = newPracticeAdapter(t, c.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*testDevice{a, b, c} {
		if request(d, "", fixed, "", 200).Head.ID != winner {
			t.Fatal("不同步的策略版本")
		}
		for _, id := range []string{left.ID, right.ID} {
			r, err := newPracticeAdapter(t, d.st).ExportEntity(ctx, "review_policy", id, syncer.ExportOpts{})
			if err != nil || r == nil {
				t.Fatal("丢失并发策略修订", id, err)
			}
		}
	}
	for _, d := range []*testDevice{a, b} {
		r, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if mr := r.Modules[store.SyncModPractice]; mr.Error != "" || mr.Pushed != 0 || mr.Pulled != 0 {
			t.Fatal("重复同步未收敛", mr)
		}
	}
}
