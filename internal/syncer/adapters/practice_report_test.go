// 学习报告通过两份临时数据库和内存后端交换，验证内容寻址及独立字段冲突。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"

	"github.com/tp-life/workbench/syncer"
)

// TestPracticeReportSync 接收测试上下文 t，无返回值。验证预览过期、并发合并、复制删除、无回发和两类恢复，失败时输出模拟响应。
func TestPracticeReportSync(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "report-a", be), newPracticeDevice(t, "report-b", be)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	day := domain.Day{Date: "2026-12-01", Zone: "UTC"}
	scope := domain.ReportScope{Kind: "daily", Day: day}
	type state struct {
		Report   domain.StudyReport
		Memo     domain.ReportField
		Schedule domain.ReportField
		Reports  []struct {
			ID      string
			Heads   []string
			Trashed bool
		}
	}
	// request 接收设备、操作与预期状态码，返回通过学习模块公开接口读取的状态。固定时钟，避免跨日导致范围漂移。
	request := func(d *testDevice, cmd any, status int) state {
		t.Helper()
		router := chi.NewRouter()
		// 无参时钟返回两台模拟设备共用的当前时间，不读系统状态。
		m := practice.Module{Store: d.st.PracticeStore(), Now: func() time.Time { return now }}
		m.Mount(router)
		req := httptest.NewRequest("GET", "/practice/reports", nil)
		if cmd != nil {
			raw, err := json.Marshal(cmd)
			if err != nil {
				t.Fatal(err)
			}
			req = httptest.NewRequest("POST", "/practice/reports", bytes.NewReader(raw))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var out state
		if rec.Code != status || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatal(rec.Code, rec.Body.String())
		}
		return out
	}
	// run 接收依次上线的设备，返回最后一轮的传输条数。模块报错直接失败，不能把传输失败当作已收敛。
	run := func(devices ...*testDevice) int {
		n := 0
		for _, d := range devices {
			report, err := d.eng.RunSync(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			mr := report.Modules[store.SyncModPractice]
			if mr.Error != "" {
				t.Fatal(mr.Error)
			}
			n = int(mr.Pushed + mr.Pulled)
		}
		return n
	}

	run(a, b)
	// attempt 接收模拟题目名称，无返回值。通过仓储新建本地作答，失败时中止。
	attempt := func(slug string) {
		if _, err := a.st.PracticeStore().CreatePracticeAttempt(practice.PracticeAttempt{Slug: slug, Grade: "hard", Code: "私有代码", FinishedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	attempt("two-sum")
	preview := map[string]any{"action": "preview", "scope": scope}
	save := map[string]any{"action": "save", "scope": scope, "id": request(a, preview, 200).Report.ID}
	attempt("second")
	request(a, save, 409)
	id := request(a, preview, 200).Report.ID
	save["id"] = id
	request(a, save, 200)
	request(a, save, 200)
	read := map[string]string{"action": "read", "id": id}
	// edit 接收目标设备与已经看到的编辑基线，无返回值。通过真实事务保存，跳过模拟网络期间的隐式合并。
	edit := func(d *testDevice, e domain.ReportEdit) { request(d, map[string]any{"action": "edit", "edit": e}, 200) }
	edit(a, domain.ReportEdit{Field: "schedule", Value: "weekly", Since: &day})
	run(a, b, a)
	if got := request(b, read, 200).Report; got.ID != id || got.Stats.Weak != 2 {
		t.Fatal(got)
	}
	if v := request(b, nil, 200); len(v.Reports) != 1 || len(v.Schedule.Heads) != 1 {
		t.Fatal(v)
	}
	edit(a, domain.ReportEdit{Report: id, Field: "memo", Value: "甲"})
	edit(b, domain.ReportEdit{Report: id, Field: "memo", Value: "乙"})
	if run(b, a, b, a, b) != 0 {
		t.Fatal("批注同步未收敛")
	}
	branches := request(a, read, 200).Memo
	if len(branches.Choices) != 2 {
		t.Fatal(branches)
	}
	edit(a, domain.ReportEdit{Report: id, Field: "memo", Value: "合并", Parents: branches.Heads})
	edit(b, domain.ReportEdit{Report: id, Field: "visibility", Value: "trash"})
	run(a, b, a)
	request(a, read, 409)
	trash := request(a, nil, 200).Reports[0]
	if !trash.Trashed {
		t.Fatal(trash)
	}
	edit(a, domain.ReportEdit{Report: id, Field: "visibility", Value: "restore", Parents: trash.Heads})
	if run(a, b, a, b) != 0 || request(b, read, 200).Memo.Choices[0].Value != "合并" {
		t.Fatal("恢复后内容不符或发生回发")
	}
	ad := newPracticeAdapter(t, a.st)
	one, err := ad.ExportEntity(ctx, "report", id, syncer.ExportOpts{})
	if err != nil || one == nil || one.EntityID != id || bytes.Contains(one.Payload, []byte("私有代码")) {
		t.Fatal(one, err)
	}
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		archive, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := ad.ExportAll(archive, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		edit(a, domain.ReportEdit{Report: id, Field: "memo", Value: "新版本", Parents: request(a, read, 200).Memo.Heads})
		if _, err = ad.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		if got := request(a, read, 200); got.Report.ID != id || len(got.Memo.Choices) != 1 || got.Memo.Choices[0].Value != "合并" || request(a, nil, 200).Schedule.Choices[0].Value != "weekly" {
			t.Fatal(purpose, got)
		}
	}
}
