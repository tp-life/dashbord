// 提醒偏好通过真实学习同步引擎往返，通知许可由各测试设备独立确认，不连接任何外部通道。
package adapters_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeAdviceSync 接收测试上下文，无返回值。检查便携修订、并发保守合并、无回发、撤权和两类归档，任一不符立即报错。
func TestPracticeAdviceSync(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "advice-a", be), newPracticeDevice(t, "advice-b", be)
	type state struct {
		Policy  domain.AdvicePolicy `json:"policy"`
		Granted bool                `json:"granted"`
	}
	// request 接收设备和可选操作，返回真实路由读取的偏好与授权。错误时打印仅含虚构数据的响应。
	request := func(d *testDevice, cmd any) state {
		t.Helper()
		router := chi.NewRouter()
		m := practice.Module{Store: d.st.PracticeStore(),
			// 无参数，始终返回可用，模拟已有推送模块，不产生外部访问。
			AdviceAvailable: func() bool { return true },
			// 接收上下文和固定文案。设置和同步不得触发推送，发生调用即失败。
			NotifyAdviceV1: func(context.Context, practice.AdviceNoticeV1) error {
				t.Fatal("修改偏好触发了投递")
				return nil
			}}
		m.Mount(router)
		req := httptest.NewRequest("GET", "/practice/tutor/advice?place=settings", nil)
		if cmd != nil {
			raw, err := json.Marshal(cmd)
			if err != nil {
				t.Fatal(err)
			}
			req = httptest.NewRequest("POST", "/practice/tutor/advice", bytes.NewReader(raw))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var out state
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatal(rec.Code, rec.Body.String())
		}
		return out
	}
	// edit 接收设备、档位和每日限额，返回写入的修订号。每次基于该设备实际所见版本，模拟离线修改。
	edit := func(d *testDevice, level string, limit int) string {
		r := domain.AdviceRule{ID: uuid.NewString(), Parents: request(d, nil).Policy.Heads, Level: level, Limit: limit, Personalized: true, From: "22:00", Until: "08:00"}
		request(d, map[string]any{"action": "save", "rule": r})
		return r.ID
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
	if initial := request(a, nil); initial.Policy.Level != "standard" || initial.Granted {
		t.Fatal(initial)
	}
	id := edit(a, "active", 2)
	if !request(a, map[string]string{"action": "grant", "revision": id}).Granted {
		t.Fatal("授权未生效")
	}
	run(a, b, a)
	if next := request(b, nil); next.Granted || next.Policy.Level != "active" {
		t.Fatal(next)
	}
	if !request(a, nil).Granted {
		t.Fatal("幂等同步撤销许可")
	}
	edit(a, "silent", 3)
	edit(b, "active", 1)
	if run(b, a, b, a, b) != 0 {
		t.Fatal("多端未收敛")
	}
	for _, d := range []*testDevice{a, b} {
		if s := request(d, nil); s.Granted || s.Policy.Level != "silent" || s.Policy.Limit != 1 || len(s.Policy.Heads) != 2 {
			t.Fatal(s)
		}
	}
	id = edit(b, "active", 4)
	if run(b, a, b, a) != 0 || len(request(a, nil).Policy.Heads) != 1 {
		t.Fatal("合并父版本后仍在回发")
	}
	grant := map[string]string{"action": "grant", "revision": id}
	if !request(a, grant).Granted || request(a, map[string]string{"action": "revoke"}).Granted {
		t.Fatal("无法撤销")
	}
	ad := newPracticeAdapter(t, a.st)
	one, err := ad.ExportEntity(ctx, "tutor_reminder", id, syncer.ExportOpts{})
	if err != nil || one == nil || one.EntityID != id {
		t.Fatal(one, err)
	}
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		if !request(a, grant).Granted {
			t.Fatal("恢复前授权失败")
		}
		scope, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := ad.ExportAll(scope, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = ad.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		if s := request(a, nil); s.Granted || len(s.Policy.Heads) != 1 || s.Policy.Heads[0] != id || s.Policy.Limit != 4 {
			t.Fatal(purpose, s)
		}
	}
}
