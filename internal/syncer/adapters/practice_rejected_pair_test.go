// 学习资料的双端拒绝与撤销验收。通过公开请求执行用户写入，两个独立工作区只共享内存同步服务。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeRejectedPair 接收测试上下文 t（*testing.T），无返回值。重复修订、异版丢失、回环或备份丢决定时报告失败。
func TestPracticeRejectedPair(t *testing.T) {
	ctx := t.Context()
	remote := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "decline-a", remote), newPracticeDevice(t, "decline-b", remote)
	// invoke 接收设备 d、路由后缀 path 和可选命令 cmd，核对状态码 want，读取时返回目录与工作区范围。异常响应即终止测试。
	invoke := func(d *testDevice, path, scope string, cmd any, want int) (application.MaterialShelf, string) {
		t.Helper()
		router := chi.NewRouter()
		// 身份回调忽略请求内容，固定同一使用者。两台设备的本机保护范围仍由各自的工作区提供。
		m := practice.Module{Store: d.st.PracticeStore(), DraftOwner: func(*http.Request) string { return "pair-review" }}
		m.Mount(router)
		body, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		method := "POST"
		if cmd == nil {
			method = "GET"
		}
		req := httptest.NewRequest(method, "/practice/materials"+path, bytes.NewReader(body))
		req.Header.Set("X-Practice-Scope", scope)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatal(path, rec.Code, rec.Body.String())
		}
		var res struct {
			application.MaterialShelf
			Access struct{ Scope string }
		}
		if cmd == nil && json.Unmarshal(rec.Body.Bytes(), &res) != nil {
			t.Fatal("目录不可读")
		}
		return res.MaterialShelf, res.Access.Scope
	}
	// merge 无参数，执行双向同步至稳定并检查两端均无新增上传与下载，无返回值。失败后不得继续用旧目录判断。
	merge := func() {
		t.Helper()
		for i, d := range []*testDevice{a, b, a, b, a, b} {
			report, err := d.eng.RunSync(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			r := report.Modules[store.SyncModPractice]
			if i >= 4 && (r.Pushed != 0 || r.Pulled != 0) {
				t.Fatal("拒绝记录重复同步", r)
			}
		}
	}
	for _, title := range []string{"算法导论", "Introduction to Algorithms"} {
		id := uuid.NewString()
		value := domain.MaterialValue{Title: title, Source: domain.MaterialSource{Format: "book", Edition: "3"}, Progress: domain.MaterialProgress{State: "new"}}
		invoke(a, "", "", domain.MaterialCommand{ID: id, Material: id, Value: value}, 200)
	}
	merge()
	before, sa := invoke(a, "?protect=1", "", nil, 200)
	_, sb := invoke(b, "?protect=1", "", nil, 200)
	if len(before.Items) != 2 || len(before.Candidates) == 0 {
		t.Fatal("未找到译本候选")
	}
	// reject 接收保留项下标 i，按所见版本构造反向或正向拒绝命令，无读写错误。
	reject := func(i int) application.MatchRequest {
		l, r := before.Items[i], before.Items[1-i]
		return application.MatchRequest{Keep: l.Material, Heads: l.Heads, Confirm: true, Choice: domain.MaterialMatch{Source: r.Material, Heads: r.Heads, Reject: true}}
	}
	bad := reject(0)
	bad.Choice.Remove = true
	invoke(a, "/match", sa, bad, 409)
	bad.Choice.Reject = false
	invoke(a, "/match", sa, bad, 409)
	invoke(a, "/match", sa, reject(0), 200)
	invoke(b, "/match", sb, reject(1), 200)
	merge()
	now, _ := invoke(a, "", "", nil, 200)
	other, _ := invoke(b, "", "", nil, 200)
	if !reflect.DeepEqual(now, other) || len(now.Comparisons) != 1 || len(now.Comparisons[0].HiddenPair) != 2 {
		t.Fatal("双端拒绝未收敛", now.Comparisons)
	}
	for i, v := range now.Items {
		if v.Status != "active" || !domain.SameMaterial(before.Items[i].Value, v.Value) {
			t.Fatal("拒绝候选改写了原资料")
		}
	}
	// 两种恢复都用空工作区，避免原有书目掩盖归档缺项。只比较公开目录，排除设备密钥。
	adapter := newPracticeAdapter(t, a.st)
	for _, kind := range []string{"module_snapshot", "full_backup"} {
		c, err := adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, kind)
		if err != nil {
			t.Fatal(err)
		}
		records, err := adapter.ExportAll(c, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		d := newPracticeDevice(t, "reject-"+kind, remote)
		if _, err = newPracticeAdapter(t, d.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		restored, _ := invoke(d, "", "", nil, 200)
		if !reflect.DeepEqual(restored, now) {
			t.Fatal("恢复后拒绝记录变化", kind)
		}
	}
	undo := application.MatchRequest{Undo: now.Comparisons[0].ID, Confirm: true}
	invoke(b, "/match", sb, undo, 200)
	merge()
	after, _ := invoke(a, "", "", nil, 200)
	if len(after.Comparisons) != 1 || !after.Comparisons[0].Undone || len(after.Comparisons[0].HiddenPair) != 0 {
		t.Fatal("撤销后候选未恢复")
	}
}
