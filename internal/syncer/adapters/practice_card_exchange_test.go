// 卡包跨设备检查通过学习公开路由操作两份独立数据库，核对内容标识、回执、撤销以及恢复。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"

	"slices"

	"testing"

	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"

	"github.com/tp-life/workbench/syncer"
)

// TestPracticeCardExchange 接收测试上下文，无返回值。两端离线以不同顺序导入、撤销必须得到相同修订和保护点。
// 模拟保护点先到、归档乱序恢复及残缺回滚，任何一端额外写入或丢失用户数据均视为失败。
func TestPracticeCardExchange(t *testing.T) {
	ctx := t.Context()
	backend := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "exchange-a", backend), newPracticeDevice(t, "exchange-b", backend)
	// send 接收设备、面板字段与期望响应码，返回业务结果，HTTP 或解码失败时给出完整断言。
	send := func(d *testDevice, data map[string]any, status int) application.CardExchangeResult {
		t.Helper()
		router := chi.NewRouter()
		m := practice.Module{Store: d.st.PracticeStore()}
		m.Mount(router)
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/practice/cards/exchange", bytes.NewReader(raw)))
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
		var res application.CardExchangeResult
		if err = json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	// syncBoth 无参数、无返回值。最后一轮不应有重复推拉，任何学习模块错误均直接中止测试。
	syncBoth := func() {
		t.Helper()
		for i, d := range []*testDevice{a, b, a, b, a} {
			run, err := d.eng.RunSync(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			result := run.Modules[store.SyncModPractice]
			if result.Error != "" || i == 4 && result.Pushed+result.Pulled != 0 {
				t.Fatal("重复推拉或同步失败", result)
			}
		}
	}
	// add 接收设备与 TSV 文本，返回预览后全选导入的回执。未确认即产生卡片、丢失行或识别为重复时失败。
	add := func(d *testDevice, text string) string {
		t.Helper()
		req := map[string]any{"action": "preview", "text": text, "format": "tsv"}
		view := send(d, req, 200).Preview
		if len(view.Rows) != 2 || view.Rows[0].Status != "new" || view.Rows[1].Status != "new" {
			t.Fatal("预检错误", view)
		}
		req["action"], req["digest"], req["confirm"], req["picks"] = "import", view.Digest, true, []domain.CardPick{{Index: 0}, {Index: 1}}
		return send(d, req, 200).ID
	}

	const first = "并发\t并行\t概念\n"
	const second = "{{c1::锁}}\t同步\t基础\n"
	batch := add(a, first+second)
	if batch == "" || add(b, second+first) != batch {
		t.Fatal("两端导入产生了不同的保护点")
	}
	syncBoth()
	history := map[string]any{"action": "history"}
	undo := map[string]any{"action": "undo", "batch": batch, "confirm": true}
	adapter := newPracticeAdapter(t, a.st)
	rec, err := adapter.ExportEntity(ctx, "card_receipt", batch, syncer.ExportOpts{})
	if err != nil || rec == nil || rec.EntityID != batch {
		t.Fatal("单条回执导出失败", err)
	}
	late := newPracticeDevice(t, "cards-late", backend)
	if _, err = newPracticeAdapter(t, late.st).ApplyRemote(ctx, *rec, nil, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	send(late, undo, 409)
	for _, d := range []*testDevice{a, b} {
		rows, err := d.st.PracticeStore().ListPracticeCards("", "")
		h := send(d, history, 200).History
		if err != nil || len(rows) != 2 || len(h) != 1 || h[0].Created != 2 || h[0].Reason != "" {
			t.Fatal("保护点不完整或卡片重复", err, h)
		}
		send(d, undo, 200)
	}
	syncBoth()
	// check 接收目标设备，检查已撤销回执、隐藏卡片和可找回范围，无返回值。缺项或复活时失败。
	check := func(d *testDevice) {
		t.Helper()
		h := send(d, history, 200).History
		if len(h) != 1 || !h[0].Undone {
			t.Fatal("撤销没有合并", h)
		}
		if rows, err := d.st.PracticeStore().ListPracticeCards("", ""); err != nil || len(rows) != 0 {
			t.Fatal("复活了已收回的卡片", rows, err)
		}
		if rows, err := d.st.PracticeStore().ListPracticeCards("", "withdrawn"); err != nil || len(rows) != 2 {
			t.Fatal("已收回卡片丢失", rows, err)
		}
	}
	check(a)
	check(b)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		scope, err := adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := adapter.ExportAll(scope, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(records)
		device := newPracticeDevice(t, "cards-"+purpose, backend)
		if _, err = newPracticeAdapter(t, device.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		check(device)
	}
}
