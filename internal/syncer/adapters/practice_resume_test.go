// 用两份独立数据库和真实学习适配器核对专注接续。设备离线时独立落盘，只有指定同步步骤才交换事件。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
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

// TestPracticeResume 接收 t（*testing.T），无返回值。回执不一致、位置丢失、重复出站或归档恢复改变会话时立即中止。
func TestPracticeResume(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "resume-a", be), newPracticeDevice(t, "resume-b", be)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	day := domain.Day{Zone: "UTC", Date: now.Format(time.DateOnly)}
	// call 接收隔离设备 d、可选写入事件 e 和保护开关，返回当前日投影。写入沿用业务事务，单线程控制两端的可见次序，接口异常立即报错。
	call := func(d *testDevice, e *domain.StudyEvent, protect bool) domain.Agenda {
		t.Helper()
		// 固定两端的授权主体和时间，避免时区或本机身份差异掩盖顺序问题。
		m := practice.Module{Store: d.st.PracticeStore(), Now: func() time.Time { return now }, DraftOwner: func(*http.Request) string { return "接续测试" }}
		router := chi.NewRouter()
		m.Mount(router)
		method, path := http.MethodGet, "/practice/study-day"
		if protect {
			path += "?protect=1"
		}
		if e != nil {
			method = http.MethodPost
		}
		raw, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(raw)))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var result struct{ Agenda domain.Agenda }
		if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Agenda
	}
	// exchange 接收设备序列 ds（*testDevice），按调用顺序同步并返回学习实体传输数。模块同步失败不能算作零传输。
	exchange := func(ds ...*testDevice) int {
		t.Helper()
		n := 0
		for _, d := range ds {
			report, err := d.eng.RunSync(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			res := report.Modules[store.SyncModPractice]
			if res.Error != "" {
				t.Fatal(res.Error)
			}
			n += int(res.Pulled + res.Pushed)
		}
		return n
	}
	// read 接收设备 d（*testDevice），返回受保护的唯一未完成会话。缺项、版本为空或普通请求泄露历史均失败。
	read := func(d *testDevice) *domain.Session {
		t.Helper()
		plain := call(d, nil, false).Sessions
		if len(plain) != 1 || plain[0].ResumeVersion != "" || len(plain[0].PreviousBookmarks) > 0 {
			t.Fatal("普通请求暴露接续历史")
		}
		list := call(d, nil, true).Sessions
		if len(list) != 1 || len(list[0].ResumeVersion) != 64 {
			t.Fatal("接续版本缺失")
		}
		return list[0]
	}
	plan := domain.Plan{Budget: 30, Items: []domain.Task{{Kind: "manual", Ref: uuid.NewString(), Title: "并发阅读", Minutes: 15}}}
	call(a, &domain.StudyEvent{ID: uuid.NewString(), Day: day, Plan: &plan}, false)
	id := uuid.NewString()
	task := call(a, nil, false).Plan.Items[0]
	call(a, &domain.StudyEvent{ID: id, Day: day, Focus: &domain.Focus{Task: task, Mode: "free", Work: 15, Rest: 5}}, false)
	exchange(a, b)
	base := read(a)
	if read(b).ResumeVersion != base.ResumeVersion {
		t.Fatal("原始会话不一致")
	}
	// 同一资料的两次回读允许反向选行。先提交的设备不能用较大的行号覆盖另一端的回读。
	left, right := "平板批注", "电脑补充"
	first := domain.FocusBookmark{Material: uuid.NewString(), Revision: uuid.NewString(), Line: 42}
	second := first
	second.Line = 3
	one := domain.StudyEvent{ID: uuid.NewString(), Day: day, Point: &domain.Checkpoint{Session: id, Bookmark: &first, Note: &left, Ink: []int{1, 2, 30, 40}}}
	two := domain.StudyEvent{ID: uuid.NewString(), Day: day, Point: &domain.Checkpoint{Session: id, Bookmark: &second, Note: &right}}
	call(a, &one, false)
	call(b, &two, false)
	va, vb := read(a).ResumeVersion, read(b).ResumeVersion
	if va == vb || va == base.ResumeVersion || vb == base.ResumeVersion {
		t.Fatal("离线分支未区分")
	}
	exchange(b, a, b, a)
	got := read(a)
	if !reflect.DeepEqual(got, read(b)) || got.ResumeVersion == va || got.ResumeVersion == vb ||
		len(got.PreviousBookmarks) != 1 || got.Bookmark == nil || *got.Bookmark == got.PreviousBookmarks[0] ||
		len(got.Ink) != 1 || len(got.Notes) != 1 || got.Notes[0] == got.Note {
		t.Fatal("合并丢失并发停点", got)
	}
	call(a, &one, false)
	if read(a).ResumeVersion != got.ResumeVersion || exchange(a, b) != 0 {
		t.Fatal("重复回执改变版本或触发回环")
	}
	// 双端收敛后按两种独立用途归档。倒置导入顺序，核对恢复端从事件重建历史，不依赖本机上次访问顺序。
	ad := newPracticeAdapter(t, a.st)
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
		dst := newPracticeDevice(t, "resume-"+purpose, be)
		if _, err = newPracticeAdapter(t, dst.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, read(dst)) {
			t.Fatal(purpose, "恢复改变接续位置")
		}
	}
}
