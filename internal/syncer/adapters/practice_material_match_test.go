// 验证同一组资料在不同设备离线整理、相反选择、撤销及归档恢复时不丢原始资料、定位和并发分支。
package adapters_test

import (
	"reflect"
	"slices"
	"testing"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeMaterialMatch 接收测试上下文，无返回值。身份越界、相反决策吞掉资料、恢复丢操作或重复上传时终止。
func TestPracticeMaterialMatch(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "compare-a", be), newPracticeDevice(t, "compare-b", be)
	call, run := sourceHarness(t)
	// shelf 接收设备，返回其同步后的资料及核对历史。读取故障直接报告。
	shelf := func(d *testDevice) application.MaterialShelf {
		t.Helper()
		view, err := application.ReadMaterials(d.st.PracticeStore())
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	// send 接收设备、操作以及期望状态，复用本机访问范围提交。请求不符由测试助手中止。
	send := func(d *testDevice, cmd application.MatchRequest, status int) {
		t.Helper()
		scope := call(d, "goals?protect=1", "", nil, 200).Access.Scope
		call(d, "materials/match", scope, cmd, status)
	}
	for i, title := range []string{"原文", "订阅"} {
		id := uuid.NewString()
		source := []domain.MaterialSource{{Format: "web", URL: "https://Example.org:443/doc?id=9#page=1"}, {Format: "rss", URL: "https://example.org/doc?id=9#page=2"}}[i]
		cmd := domain.MaterialCommand{ID: id, Material: id, Value: domain.MaterialValue{Title: title, Source: source, Tags: []string{title}, Progress: domain.MaterialProgress{State: "new"}}}
		call(a, "materials", "", cmd, 200)
	}
	run(a, b, a)
	original := shelf(a)
	if len(original.Candidates) != 1 {
		t.Fatal("没有归集同一资料的不同定位")
	}
	// pair 接收目录和主资料下标，返回明确保留标签并移除另一项的确认命令。两条书目均无卡片和进度，不需要额外授权。
	pair := func(view application.MaterialShelf, i int) application.MatchRequest {
		keep, other := view.Items[i], view.Items[1-i]
		return application.MatchRequest{Confirm: true, Keep: keep.Material, Heads: keep.Heads, Choice: domain.MaterialMatch{Source: other.Material, Heads: other.Heads, Tags: true, Remove: true}}
	}
	req := pair(original, 0)
	call(a, "materials/match", "wrong", req, 403)
	send(a, req, 200)
	send(a, req, 200)
	send(b, req, 200)
	if run(b, a, b, a, b) != 0 {
		t.Fatal("重复同步仍然产生变化")
	}
	merged := shelf(a)
	if !reflect.DeepEqual(merged, shelf(b)) || len(merged.Comparisons) != 1 || merged.Missing || merged.Items[1].Status != "removed" || len(merged.Items[0].Value.Tags) != 2 || merged.Items[0].Value.Source != original.Items[0].Value.Source {
		t.Fatal("整理字段或修订没有收敛", merged)
	}
	// 双端都确认撤销时只能追加同一对反向事实。重复旧的正向请求不能再次移除已恢复项。
	reverse := application.MatchRequest{Confirm: true, Undo: merged.Comparisons[0].ID}
	send(a, reverse, 200)
	send(b, reverse, 200)
	send(b, req, 200)
	if run(a, b, a, b, a) != 0 {
		t.Fatal("撤销后持续产生变更")
	}
	restored := shelf(a)
	if !restored.Comparisons[0].Undone || !reflect.DeepEqual(restored, shelf(b)) {
		t.Fatal("撤销记录未收敛")
	}
	for i, item := range original.Items {
		if !domain.SameMaterial(item.Value, restored.Items[i].Value) || restored.Items[i].Status != "active" {
			t.Fatal("恢复原书目失败")
		}
	}
	send(a, pair(restored, 0), 200)
	send(b, pair(restored, 1), 200)
	if run(a, b, a, b, a) != 0 {
		t.Fatal("相反选择未收敛")
	}
	conflicts := shelf(a)
	if conflicts.Missing || conflicts.Items[0].Status != "conflict" || conflicts.Items[1].Status != "conflict" || !reflect.DeepEqual(conflicts, shelf(b)) {
		t.Fatal("相反选择必须留下分支")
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
		slices.Reverse(records)
		d := newPracticeDevice(t, "matched-"+purpose, be)
		if _, err = newPracticeAdapter(t, d.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(conflicts, shelf(d)) {
			t.Fatal("归档丢失核对历史或冲突分支", purpose)
		}
	}
}
