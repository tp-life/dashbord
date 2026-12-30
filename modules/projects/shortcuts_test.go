// 快捷键的版本、非法输入、待办恢复及偏好快照回归。每个用例使用独占的临时项目库。
package projects

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/tp-life/workbench/syncer"

	"dashbord/modules/projects/domain/shortcuts"
)

// TestShortcutEdits 接收 t（测试上下文），无返回值。缺项、冲突、非原子交换、过期覆盖和错误出站身份均导致失败。
func TestShortcutEdits(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	keys := map[string]string{}
	for _, a := range shortcuts.Actions() {
		keys[a.ID] = a.Default
	}
	delete(keys, "next")
	if !errors.Is(st.saveShortcuts(keys, nil), shortcuts.ErrInvalid) {
		t.Fatal("接受了不完整的表单")
	}
	keys["next"] = "k"
	if !errors.Is(st.saveShortcuts(keys, nil), shortcuts.ErrConflict) {
		t.Fatal("接受了重复按键")
	}
	keys["previous"] = "j"
	if err := st.saveShortcuts(keys, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.saveShortcuts(keys, nil); err != nil {
		t.Fatalf("同值重试失败 %v", err)
	}
	out, err := wb.ListSyncOutbox(SyncModPreferences)
	if err != nil || len(out) != 2 {
		t.Fatalf("交换应只登记两项 %v %v", out, err)
	}
	for _, row := range out {
		if row.EntityType != shortcutEntity || row.EntityID != "next" && row.EntityID != "previous" || row.Deleted {
			t.Fatal("键位身份错误")
		}
	}
	keys["next"], keys["previous"] = "j", "k"
	if !errors.Is(st.saveShortcuts(keys, nil), shortcuts.ErrChanged) {
		t.Fatal("过期页面覆盖了新键位")
	}
	current, err := shortcutRows(st.db)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.saveShortcuts(keys, current.Revisions); err != nil {
		t.Fatal(err)
	}
	exported, err := st.exportShortcuts(syncer.ExportOpts{})
	if err != nil || len(exported) != 0 {
		t.Fatalf("恢复默认后仍导出覆盖 %v %v", exported, err)
	}
}

// TestShortcutSnapshot 接收 t（测试上下文），无返回值。无效动作、空值冒充停用、合入回环或备份丢失均导致失败。
func TestShortcutSnapshot(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	for _, raw := range []string{
		`{"schema":1,"action":"help"}`, `{"schema":1,"action":"help","key":null}`,
		`{"schema":1,"action":"task","key":"x"}`, `{"schema":1,"action":"help","key":"Ctrl+k"}`,
		`{"schema":1,"action":"help","key":"m","command":"run"}`,
	} {
		if err := st.applyShortcut("help", json.RawMessage(raw), syncer.ApplyOpts{}); err == nil {
			t.Fatalf("接受非法键位 %s", raw)
		}
	}
	if err := st.applyShortcut("help", json.RawMessage(`{"schema":1,"action":"help","key":""}`), syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	ad := syncer.NewPreferencesAdapter(nil, NewWithStore(st).PrefSpecs()...)
	all, err := ad.ExportAll(t.Context(), syncer.ExportOpts{})
	if err != nil || len(all) != 1 || all[0].EntityID != "help" {
		t.Fatalf("停用未导出 %v %v", all, err)
	}
	if err = st.removeShortcut("help"); err != nil {
		t.Fatal(err)
	}
	result, err := ad.RestoreSnapshot(t.Context(), all, syncer.ApplyOpts{})
	if err != nil || result.Restored != 1 {
		t.Fatalf("恢复失败 %v %v", result, err)
	}
	rec, err := ad.ExportEntity(t.Context(), shortcutEntity, "help", syncer.ExportOpts{})
	if err != nil || rec == nil || rec.Hash != all[0].Hash {
		t.Fatal("单条与快照不一致")
	}
	out, err := wb.ListSyncOutbox(SyncModPreferences)
	if err != nil || len(out) != 0 {
		t.Fatalf("合入或恢复重发 %v %v", out, err)
	}
}

// TestShortcutPending 接收 t（测试上下文），无返回值。模拟提交后进程中断，未确认修改被覆盖、丢失或重复登记时失败。
func TestShortcutPending(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	// 临时库由本用例独占，单条插入原子构造中断点，无需额外锁或跨表事务。
	if _, err := st.db.Exec("INSERT INTO projects_shortcuts VALUES('task','x','first',CURRENT_TIMESTAMP)"); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(st.removeShortcut("task"), errShortcutPending) {
		t.Fatal("待办被远端删除")
	}
	if _, err := st.exportShortcuts(syncer.ExportOpts{}); !errors.Is(err, errShortcutPending) {
		t.Fatal("待办生成不完整快照")
	}
	for range 2 {
		if err := st.recoverShortcuts(); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := wb.ListSyncOutbox(SyncModPreferences); err != nil || len(out) != 1 || out[0].EntityID != "task" {
		t.Fatalf("补登记异常 %v %v", out, err)
	}
}
