// 学习导航的双设备验收。只通过模块公开路由、同步适配器和备份接口操作，不读取外部模块数据。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http/httptest"
	"slices"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeNavigationSync 接收测试上下文 t，无返回值。版本竞争、乱序恢复、弱引用或回环与预期不符时报告失败。
func TestPracticeNavigationSync(t *testing.T) {
	ctx := t.Context()
	backend := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "nav-a", backend), newPracticeDevice(t, "nav-b", backend)
	// exchange 接收按顺序上线的设备，返回最后一轮的推拉总数。任意设备的同步错误均立即终止测试。
	exchange := func(devices ...*testDevice) int {
		t.Helper()
		count := 0
		for _, device := range devices {
			result, err := device.eng.RunSync(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			module := result.Modules[store.SyncModPractice]
			if module.Error != "" {
				t.Fatal(module.Error)
			}
			count = int(module.Pushed + module.Pulled)
		}
		return count
	}
	// call 接收设备、可选编辑命令和预期状态，返回可见字段。路由错误、错误接受过期写入或响应损坏时中断测试。
	call := func(d *testDevice, cmd *domain.NavigationCommand, status int) map[string]domain.NavigationEdit {
		t.Helper()
		router := chi.NewRouter()
		m := practice.Module{Store: d.st.PracticeStore()}
		m.Mount(router)
		method := "GET"
		if cmd != nil {
			method = "POST"
		}
		data, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, "/practice/navigation", bytes.NewReader(data)))
		if rec.Code != status {
			t.Fatalf("导航响应 %d %s", rec.Code, rec.Body.String())
		}
		var out domain.NavigationState
		if err = json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Fields
	}
	exchange(a, b)
	// 即使未装配源码提供方，也可以原样保存入口偏好。不能写入私有路径或生成对仓库的强引用。
	initial := domain.NavigationCommand{ID: uuid.NewString(), Changes: map[string]domain.NavigationEdit{
		"entry.repos": {Value: "pinned"}, "fold.specialty": {Value: "closed"}, "order.workspace": {Value: "goals,today"},
		"today.order": {Value: "week,progress"}, "today.week": {Value: "hidden"},
	}}
	call(a, &initial, 200)
	call(a, &initial, 200)
	exchange(a, b)
	if call(b, nil, 200)["entry.repos"].Base != initial.ID {
		t.Fatal("另一端遗失源码入口偏好")
	}
	left := domain.NavigationCommand{ID: uuid.NewString(), Changes: map[string]domain.NavigationEdit{
		"entry.repos": {Base: initial.ID, Value: "hidden"}, "entry.tutor": {Value: "pinned"},
		"today.week": {Base: initial.ID}, "today.reading": {Value: "hidden"},
	}}
	right := domain.NavigationCommand{ID: uuid.NewString(), Changes: map[string]domain.NavigationEdit{
		"entry.repos": {Base: initial.ID, Value: ""}, "fold.knowledge": {Value: "open"},
		"today.order": {Base: initial.ID, Value: "progress,week,reading"},
	}}
	call(a, &left, 200)
	call(b, &right, 200)
	call(a, &right, 409)
	call(a, &domain.NavigationCommand{ID: uuid.NewString(), Changes: map[string]domain.NavigationEdit{"order.training": {Value: "review,review"}}}, 409)
	// 不能通过排序隐藏主操作、混入外部入口或重复登记。校验失败不产生半条可同步的修订。
	for key, value := range map[string]string{"today.order": "week,week", "today.main": "hidden", "today.advice": "pinned", "today.repos": "hidden"} {
		call(a, &domain.NavigationCommand{ID: uuid.NewString(), Changes: map[string]domain.NavigationEdit{key: {Value: value}}}, 409)
	}
	exchange(b, a, b, a)
	current := call(a, nil, 200)
	if current["today.order"].Value != "progress,week,reading" || current["today.week"].Value != "" || current["today.week"].Base != left.ID || current["today.reading"].Value != "hidden" {
		t.Fatal("今日布局与导航字段相互覆盖", current)
	}
	if !maps.Equal(current, call(b, nil, 200)) || current["entry.tutor"].Value != "pinned" || current["fold.knowledge"].Value != "open" || current["entry.repos"].Base != max(left.ID, right.ID) {
		t.Fatalf("独立修改丢失或同项离线竞争未收敛 %+v", current)
	}
	// 恢复默认也有版本。即使收到更早的重复请求或本机另一张旧页面再次提交，也不能复活隐藏项。
	reset := domain.NavigationCommand{ID: uuid.NewString(), Changes: map[string]domain.NavigationEdit{"entry.tutor": {Base: left.ID}}}
	call(b, &reset, 200)
	exchange(b, a, b)
	current = call(a, &left, 200)
	if current["entry.tutor"].Value != "" || current["entry.tutor"].Base != reset.ID || exchange(a) != 0 || exchange(b) != 0 {
		t.Fatal("默认值复活或收敛后仍推拉数据")
	}
	adapter := newPracticeAdapter(t, a.st)
	for _, id := range []string{initial.ID, left.ID, right.ID, reset.ID} {
		rec, err := adapter.ExportEntity(ctx, "navigation", id, syncer.ExportOpts{})
		if err != nil || rec == nil || rec.EntityID != id {
			t.Fatal("增量导出遗漏导航修订", id, err)
		}
	}
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		scope, err := adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := adapter.ExportAll(scope, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		dst := newPracticeDevice(t, "nav-"+purpose, backend)
		target := newPracticeAdapter(t, dst.st)
		slices.Reverse(records)
		if _, err = target.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(current, call(dst, nil, 200)) {
			t.Fatal("恢复后导航字段丢失", purpose)
		}
	}
}
