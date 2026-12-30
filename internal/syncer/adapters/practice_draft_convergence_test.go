// 学习模块跨设备验收只调用学习公开入口和宿主同步引擎。临时内存后端统计实际上传字节，不读取同步私表。
package adapters_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeDraftConvergence 接收测试上下文 t，无返回值。非重叠改动应合并，冲突原文应可取回，合并后重复上传时失败。
func TestPracticeDraftConvergence(t *testing.T) {
	ctx := t.Context()
	remote := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "draft-a", remote), newPracticeDevice(t, "draft-b", remote)
	// exchange 接收按时间顺序联网的设备列表，无返回值。串行模拟离线重连，任何一端报错都不能当成收敛。
	exchange := func(devices ...*testDevice) {
		t.Helper()
		for _, d := range devices {
			report, err := d.eng.RunSync(ctx, nil)
			if err != nil || report.Modules[store.SyncModPractice].Error != "" {
				t.Fatal(err, report.Modules)
			}
		}
	}
	// save 接收设备、题号与正文，保存至该设备的临时库，不主动联网。错误立即结束测试。
	save := func(d *testDevice, slug, code string) {
		t.Helper()
		if err := d.st.PracticeStore().SavePracticeDraft(slug, code); err != nil {
			t.Fatal(err)
		}
	}
	// read 接收设备和题号，返回当前编辑器会显示的代码，缺失时失败。
	read := func(d *testDevice, slug string) string {
		t.Helper()
		row, err := d.st.PracticeStore().GetPracticeDraft(slug)
		if err != nil {
			t.Fatal(err)
		}
		return row.Code
	}
	const common = "开头\n中间\n结尾\n"
	save(a, "lines", common)
	save(a, "same", common)
	exchange(a, b, a)
	save(a, "lines", "甲\n中间\n结尾\n")
	save(b, "lines", "开头\n中间\n乙初稿\n")
	save(b, "lines", "开头\n中间\n乙\n")
	// 旧页面持有不匹配的版本。被拒绝的保存不能破坏上一行连续离线编辑形成的共同版本缓存。
	m := practice.Module{Store: b.st.PracticeStore()}
	router := chi.NewRouter()
	m.Mount(router)
	reply := httptest.NewRecorder()
	router.ServeHTTP(reply, httptest.NewRequest("PUT", "/practice/problems/lines/draft", strings.NewReader(`{"version":"new","code":"旧页"}`)))
	var response struct {
		Conflict bool
		Code     string
	}
	if reply.Code != 200 || json.Unmarshal(reply.Body.Bytes(), &response) != nil || !response.Conflict || response.Code != read(b, "lines") {
		t.Fatal("过期保存未被阻止", reply.Body.String())
	}
	save(a, "same", "甲版本")
	save(b, "same", "乙版本")
	exchange(a, b, a, b, a)
	for _, d := range []*testDevice{a, b} {
		if code := read(d, "lines"); code != "甲\n中间\n乙\n" {
			t.Fatal("非重叠的离线修改未合并", code)
		}
	}
	if read(a, "same") != read(b, "same") {
		t.Fatal("同一行修改未收敛")
	}
	// 同一对冲突仅应留下一份待处理记录，明确选择后再同步。拒绝凭告警数量推断两份正文都还在。
	conflicts, err := b.st.ListSyncConflictsFiltered(true, store.SyncModPractice)
	if err != nil || len(conflicts) != 1 {
		t.Fatal("冲突数量错误", len(conflicts), err)
	}
	c := conflicts[0]
	if c.EntityType != "draft" || c.EntityID != "same" || !strings.Contains(c.LocalPayload, "乙版本") || !strings.Contains(c.RemotePayload, "甲版本") {
		t.Fatal("冲突缺少原文", c.EntityID)
	}
	if _, err = b.eng.ResolveConflict(ctx, c.ID, "use_remote", false); err != nil {
		t.Fatal(err)
	}
	exchange(b, a, b, a)
	if read(a, "same") != "甲版本" || read(b, "same") != "甲版本" {
		t.Fatal("选择远端后未收敛")
	}
	remote.ResetStats()
	exchange(a, b)
	if remote.UploadedBytes != 0 {
		t.Fatal("重复同步不应上传", remote.UploadedBytes)
	}
	for _, d := range []*testDevice{a, b} {
		if left, err := d.st.ListSyncConflictsFiltered(true, store.SyncModPractice); err != nil || len(left) != 0 {
			t.Fatal("已处理冲突再次出现", len(left), err)
		}
	}
}

// TestPracticeSharedGoalArchive 接收测试上下文 t，无返回值。两个独立目标复用同一知识点，归档第一条不能让另一条失去入口。
func TestPracticeSharedGoalArchive(t *testing.T) {
	ctx := t.Context()
	remote := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "concept-a", remote), newPracticeDevice(t, "concept-b", remote)
	first, second := uuid.NewString(), uuid.NewString()
	// confirm 接收目标号、操作号、基线、标题和状态（string），无返回值。只按显式标识复用概念，保存失败即终止。
	confirm := func(id, op, version, title, status string) {
		t.Helper()
		goal := domain.Goal{Title: title, Subject: "Go", Criteria: "独立讲解", Minutes: 30, Status: status, Nodes: []domain.Node{{ID: "node", Title: "读写锁", Minutes: 5, ConceptID: "mutex", Concept: "互斥"}}}
		if err := application.ConfirmGoal(ctx, a.st.PracticeStore(), application.GoalEdit{ID: id, Operation: op, Version: version, Goal: goal}); err != nil {
			t.Fatal(err)
		}
	}
	confirm(first, first, "", "学习互斥", "active")
	confirm(second, second, "", "并发复习", "active")
	// check 接收设备与首个目标的预期状态，返回首个目标的实际版本号。引用丢失、串用或重复时失败。
	check := func(d *testDevice, status string) string {
		t.Helper()
		view, err := application.ReadKnowledge(d.st.PracticeStore(), time.Now())
		if err != nil || len(view.Points) != 1 || view.Points[0].ID != "mutex" {
			t.Fatal("共享知识点异常", view, err)
		}
		states := map[string]string{}
		var version string
		for _, use := range view.Points[0].Uses {
			states[use.Goal] = use.Status
			if use.Goal == first {
				version = use.Version
			}
		}
		if len(view.Points[0].Uses) != 2 || states[first] != status || states[second] != "active" || version == "" {
			t.Fatal("目标状态或引用错误", states)
		}
		return version
	}
	version := check(a, "active")
	confirm(first, uuid.NewString(), version, "学习互斥", "archived")
	for _, d := range []*testDevice{a, b, a, b} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
		check(d, "archived")
	}
}
