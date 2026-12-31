// 仅通过协议样本模拟原件服务。同步、恢复和编辑自有资料时，接收端没有任何原件能力也应保留弱引用。
package adapters_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"dashbord/modules/practice"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeReadingMark 接收测试上下文，无返回值。授权绕过、重复同步、隐私泄漏、合并吞分支或任一恢复模式丢失版本时中止。
func TestPracticeReadingMark(t *testing.T) {
	for _, sample := range []struct{ format, owner, kind string }{
		{"book", "books", "bookmark"}, {"bookmark", "collect", "snapshot"}, {"bookmark", "collect", "highlight"}, {"rss", "rss", "highlight"},
	} {
		// 子测试各自使用独立存储与协议样本，失败只影响该来源。设备之间没有原件数据库或实现依赖。
		t.Run(sample.owner+"/"+sample.kind, func(t *testing.T) { checkPracticeMarkRoundTrip(t, sample.format, sample.owner, sample.kind) })
	}
}

// checkPracticeMarkRoundTrip 接收测试上下文和字符串形式的资料类型、能力提供者与标记类别，无返回值。
// 用独立的内存同步后端模拟两个设备。版本并发、权限隔离和备份任一不一致时中断该子测试。
func checkPracticeMarkRoundTrip(t *testing.T, format, owner, kind string) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "book-a", be), newPracticeDevice(t, "book-b", be)
	call, run := sourceHarness(t)
	scope := call(a, "goals?protect=1", "", nil, 200).Access.Scope
	mark, id, target := uuid.NewString(), uuid.NewString(), uuid.NewString()
	stamp := strings.Repeat("a", 64)
	source := domain.MaterialSource{Format: format, Mark: mark, Stamp: stamp}
	enabled := true
	// 开关函数接收模块号，仅控制模拟所有者，无外部错误。拒权时若进入处理函数，调用次数断言会失败。
	bus := broker.New(func(name string) bool { return name != owner || enabled }, nil)
	calls := 0
	// 协议样本处理器接收上下文、调用身份和原始查询，仅响应核验，禁止将资料名或摘录请求夹带到保存过程。
	err := bus.Provide(owner, module.CapabilitySpec{ID: owner + ".reading_mark.v1", Effect: "read", Visibility: "compiled_only"}, func(_ context.Context, c broker.Caller, data json.RawMessage) (any, error) {
		var q map[string]any
		if !c.Internal || c.ID != "practice" || json.Unmarshal(data, &q) != nil || len(q) != 2 || q["mark"] != mark || q["action"] != "inspect" {
			return nil, broker.ErrCapabilityDenied
		}
		calls++
		return map[string]any{"items": []map[string]string{{"mark": mark, "stamp": stamp, "target": target, "kind": kind, "title": "不应同步的原件名", "label": "非公开章节"}}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// 用户回调接收认证后的 HTTP 请求，返回与测试设备相同的账号标识，无失败路径。
	m := practice.Module{Store: a.st.PracticeStore(), Broker: bus, DraftOwner: func(*http.Request) string { return "reader" }}
	router := chi.NewRouter()
	m.Mount(router)
	// send 接收命令和期望响应，向当前工作区提交，错误立即终止。只从返回状态判断结果，不直接写入数据库。
	send := func(cmd domain.MaterialCommand, status int) {
		t.Helper()
		body, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/practice/materials?confirm=1", bytes.NewReader(body))
		r.Header.Set("X-Practice-Scope", scope)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	// read 接收设备，返回独立书目的完整投影。只读回放无需额外锁；本测试按顺序模拟离线设备的交错操作。
	read := func(d *testDevice) domain.MaterialState {
		t.Helper()
		view, err := application.ReadMaterials(d.st.PracticeStore())
		if err != nil || len(view.Items) != 1 {
			t.Fatal("书目投影异常", err)
		}
		return view.Items[0]
	}
	cmd := domain.MaterialCommand{ID: id, Material: id, Value: domain.MaterialValue{Title: "我的书目", Source: source, Progress: domain.MaterialProgress{State: "new"}}}
	call(a, "materials", scope, cmd, 403)
	call(a, "materials?confirm=1", "wrong", cmd, 403)
	enabled = false
	send(cmd, 409)
	if calls != 0 {
		t.Fatal("停用后读到了书签")
	}
	enabled = true
	stamp = strings.Repeat("b", 64)
	send(cmd, 409)
	stamp = source.Stamp
	send(cmd, 200)
	enabled = false
	send(cmd, 200)
	if calls != 2 {
		t.Fatal("重复提交不应要求再次授权", calls)
	}
	if run(a, b, a, b) != 0 || !reflect.DeepEqual(read(a), read(b)) {
		t.Fatal("初始引用没有收敛")
	}
	original := read(b)
	entry := original.PublicEntry(true)
	if entry.Source != (domain.MaterialSource{Format: format}) {
		t.Fatal("分享定位泄露了原件标记")
	}
	entry.Source = source
	if domain.NewMaterialPack([]domain.PublicMaterial{entry}).CheckManifest() == nil {
		t.Fatal("外部文件可伪造私有标记")
	}
	// 两端分别解除引用、修改个人进度。此时均没有可用原件，仍能处理本模块的用户输入。
	cmd.ID, cmd.Parents = uuid.NewString(), original.Heads
	cmd.Value.Source = domain.MaterialSource{Format: format}
	call(a, "materials", "", cmd, 200)
	cmd.ID, cmd.Value.Source = uuid.NewString(), source
	cmd.Value.Progress.Resume = "接着读"
	call(b, "materials", "", cmd, 200)
	if run(b, a, b, a) != 0 || !reflect.DeepEqual(read(a), read(b)) {
		t.Fatal("离线进度和解除关联未收敛")
	}
	// 旧标记的停点不能自动套用到已解绑的资料。两端先收敛到同一冲突，再由用户明确选择保留手写进度。
	conflict := read(a)
	if conflict.Status != "conflict" || len(conflict.Heads) != 2 || len(conflict.History) != 3 {
		t.Fatal("旧版停点未等待确认", conflict)
	}
	cmd.ID, cmd.Parents, cmd.Value.Source = uuid.NewString(), conflict.Heads, domain.MaterialSource{Format: format}
	call(a, "materials", "", cmd, 200)
	if run(a, b, a, b) != 0 || !reflect.DeepEqual(read(a), read(b)) {
		t.Fatal("冲突核对未收敛")
	}
	final := read(a)
	if len(final.History) != 4 || final.Status != "active" || final.Value.Source.Mark != "" || final.Value.Progress.Resume != "接着读" {
		t.Fatal("没有保留独立的进度和解绑结果", final)
	}
	adapter := newPracticeAdapter(t, a.st)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		archive, err := adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := adapter.ExportAll(archive, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range records {
			if bytes.Contains(r.Payload, []byte(target)) || bytes.Contains(r.Payload, []byte("非公开章节")) || bytes.Contains(r.Payload, []byte("不应同步的原件名")) {
				t.Fatal("归档包含所有者数据", purpose)
			}
		}
		slices.Reverse(records)
		restored := newPracticeDevice(t, "reading-mark-"+purpose, be)
		if _, err = newPracticeAdapter(t, restored.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil || !reflect.DeepEqual(final, read(restored)) {
			t.Fatal("还原丢失引用历史", purpose, err)
		}
	}
}
