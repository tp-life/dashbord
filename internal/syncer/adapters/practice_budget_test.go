// 通过学习公开路由和实际同步引擎核验预算冲突与恢复，服务身份及流水各自留在原设备。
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
	"time"
)

// TestPracticeBudgetSync 接收测试上下文 t，无返回值。两台离线设备独立设置后统一规则，禁止重复领取和恢复本机额度。
func TestPracticeBudgetSync(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "budget-a", be), newPracticeDevice(t, "budget-b", be)
	type state struct {
		Policy   domain.BudgetPolicy `json:"policy"`
		Current  domain.BudgetRule   `json:"current"`
		Blocked  string              `json:"blocked"`
		Editable bool                `json:"editable"`
		Today    *domain.TutorMeter  `json:"today"`
	}
	// request 接收设备 d、可选写入 cmd 和预期状态码 code，返回预算视图。拒绝将存储错误误判为正常权限拦截。
	request := func(d *testDevice, cmd any, code int) state {
		t.Helper()
		router := chi.NewRouter()
		m := practice.Module{Store: d.st.PracticeStore(),
			// 接收面板请求，始终返回同一个模拟身份，无鉴权错误。
			DraftOwner: func(*http.Request) string { return "owner" }}
		m.Mount(router)
		req := httptest.NewRequest("GET", "/practice/tutor?budget=1", nil)
		if cmd != nil {
			raw, err := json.Marshal(cmd)
			if err != nil {
				t.Fatal(err)
			}
			req = httptest.NewRequest("POST", "/practice/tutor?budget=1", bytes.NewReader(raw))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var out state
		if rec.Code != code || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatal(rec.Code, rec.Body.String())
		}
		return out
	}
	// edit 接收设备 d、日次数 n、预期状态码 code，返回基于所见版本的操作号。模拟丢失回执后原样提交，不能多生成修订。
	edit := func(d *testDevice, n int64, code int) string {
		id := uuid.NewString()
		cmd := map[string]any{"id": id, "parents": request(d, nil, 200).Policy.Heads, "confirm": true, "limits": domain.TutorLimits{Mode: "limited", DayCalls: n}}
		request(d, cmd, code)
		request(d, cmd, code)
		return id
	}
	// run 接收按序联网设备，返回最后一轮收发合计。任何模块错误均视为失败。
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
	edit(a, 5, 200)
	edit(b, 3, 200)
	if run(b, a, b, a, b) != 0 {
		t.Fatal("离线分支未收敛")
	}
	for _, d := range []*testDevice{a, b} {
		s := request(d, nil, 200)
		if !s.Editable || s.Blocked == "" || s.Today != nil || len(s.Policy.Heads) != 2 {
			t.Fatal(s)
		}
	}
	id := edit(a, 1, 200)
	if run(a, b, a, b) != 0 {
		t.Fatal("合并出现回环")
	}
	edit(b, 9, 409)
	if s := request(b, nil, 200); s.Editable || s.Blocked == "" || s.Today != nil || s.Current.ID != id {
		t.Fatal(s)
	}
	call := application.TutorCall{ID: uuid.NewString(), Started: time.Now().Unix(), State: "unknown", Quote: domain.TutorQuote{Revision: id, Reserved: 1000}}
	if err := b.st.PracticeStore().BeginTutor("owner", call); err == nil {
		t.Fatal("副本可使用独立额度")
	}
	if err := a.st.PracticeStore().BeginTutor("owner", call); err != nil {
		t.Fatal(err)
	}
	ad := newPracticeAdapter(t, a.st)
	one, err := ad.ExportEntity(ctx, "tutor_budget", id, syncer.ExportOpts{})
	if err != nil || one == nil || one.EntityID != id {
		t.Fatal(one, err)
	}
	c := newPracticeDevice(t, "budget-c", be)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		scope, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := ad.ExportAll(scope, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		for _, rec := range records {
			if bytes.Contains(rec.Payload, []byte(call.ID)) {
				t.Fatal("归档泄漏调用流水")
			}
		}
		for _, d := range []*testDevice{a, c} {
			if _, err = newPracticeAdapter(t, d.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
				t.Fatal(err)
			}
			s := request(d, nil, 200)
			if s.Current.ID != id || s.Current.DayCalls != 1 || len(s.Policy.Heads) != 1 {
				t.Fatal(purpose, s)
			}
			if d == a {
				if s.Blocked != "" || s.Today == nil || s.Today.Held != 1000 || s.Today.Calls != 1 {
					t.Fatal("原设备丢失预留", s)
				}
			} else if s.Editable || s.Blocked == "" || s.Today != nil {
				t.Fatal("恢复复制了记账权", s)
			}
		}
	}
}
