// 双端在同一休假版本上离线修改，用公开 HTTP 与同步适配器核对派题、并发解决和整机归档恢复。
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

// TestPracticeBreakSync 接收测试上下文 t，无返回值。休假被并发恢复覆盖、修订丢失或重复上传时立即失败。
func TestPracticeBreakSync(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "break-a", be), newPracticeDevice(t, "break-b", be)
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
	// request 接收设备、可选修订及预期状态，返回只读窗口。通过模块路由检查请求，任何异常响应直接报告。
	request := func(d *testDevice, cmd *domain.BreakRequest, status int) domain.ReviewWindow {
		t.Helper()
		router := chi.NewRouter()
		// 使用固定 UTC 时钟，返回同一绝对时刻，不依赖运行设备时区，无异常。
		m := practice.Module{Store: d.st.PracticeStore(), Now: func() time.Time { return now }}
		m.Mount(router)
		path, method := "/practice/review", "GET"
		if cmd != nil {
			path += "/break"
			method = "POST"
		}
		data, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, path, bytes.NewReader(data)))
		if rec.Code != status {
			t.Fatalf("%s 返回 %d %s", method, rec.Code, rec.Body.String())
		}
		var out struct {
			Progress struct{ Window domain.ReviewWindow }
		}
		if err = json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Progress.Window
	}
	syncDevices(a)
	first := domain.BreakRequest{ID: uuid.NewString(), Mode: "pause", Zone: "Asia/Shanghai", Cards: 8, Problems: 2}
	request(a, &first, 200)
	request(a, &first, 200)
	syncDevices(a, b)
	if !request(b, nil, 200).Paused {
		t.Fatal("另一端未暂停")
	}
	left := domain.BreakRequest{ID: uuid.NewString(), Mode: "resume", Zone: first.Zone, Cards: 10, Problems: 3, Parents: []string{first.ID}}
	right := domain.BreakRequest{ID: uuid.NewString(), Mode: "pause", Zone: first.Zone, Return: "2027-01-05", Cards: 5, Problems: 1, Parents: []string{first.ID}}
	request(a, &left, 200)
	request(b, &right, 200)
	syncDevices(a, b, a, b)
	w := request(a, nil, 200)
	if !w.Paused || len(w.Heads) != 2 || w.Cards != 5 || w.Problems != 1 || !slices.Equal(w.Heads, request(b, nil, 200).Heads) {
		t.Fatalf("并发休假未收敛 %+v", w)
	}
	stale := left
	stale.ID = uuid.NewString()
	request(a, &stale, 409)
	resolved := left
	resolved.ID, resolved.Parents = uuid.NewString(), w.Heads
	request(b, &resolved, 200)
	syncDevices(b, a, b, a)
	ad := newPracticeAdapter(t, a.st)
	scope, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, "full_backup")
	if err != nil {
		t.Fatal(err)
	}
	records, err := ad.ExportAll(scope, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	c := newPracticeDevice(t, "break-c", be)
	dst := newPracticeAdapter(t, c.st)
	slices.Reverse(records)
	if _, err = dst.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	var partial []syncer.ChangeRecord
	for _, r := range records {
		if r.EntityType != "archive" && r.EntityID != right.ID {
			partial = append(partial, r)
		}
	}
	if _, err = dst.RestoreSnapshot(ctx, partial, syncer.ApplyOpts{}); err == nil {
		t.Fatal("缺少休假父修订仍可恢复")
	}
	for _, d := range []*testDevice{a, b, c} {
		w = request(d, nil, 200)
		if w.Paused || w.Incomplete || !slices.Equal(w.Heads, []string{resolved.ID}) || w.Return != "2026-12-29" {
			t.Fatal("解决后未恢复", w)
		}
		for _, id := range []string{first.ID, left.ID, right.ID, resolved.ID} {
			if rec, err := newPracticeAdapter(t, d.st).ExportEntity(ctx, "review_break", id, syncer.ExportOpts{}); err != nil || rec == nil {
				t.Fatal("休假修订丢失", id, err)
			}
		}
	}
	if syncDevices(a) != 0 || syncDevices(b) != 0 {
		t.Fatal("已收敛的休假记录仍在传输")
	}
}
