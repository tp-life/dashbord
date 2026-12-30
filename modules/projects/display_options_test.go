// 显示偏好在项目库独立存储，和快捷键共用登记机制。使用真实模块迁移及隔离的内核账本。
package projects

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"testing"

	"dashbord/modules/projects/domain/presentation"
	"github.com/tp-life/workbench/syncer"
)

// TestDisplaySettings 接收 t（测试上下文），无返回值。若老用户入口丢失、重复出站或过期写入吞掉同步修改则失败。
func TestDisplaySettings(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	initial, err := st.displayOptions()
	if err != nil || len(initial.Revisions) != 0 || initial.Values["preset"] != "full" {
		t.Fatalf("初始配置错误 %v %v", initial, err)
	}
	for _, f := range initial.Features {
		if initial.Values[f.ID] != "inherit" {
			t.Fatalf("升级后存在意外覆盖 %s", f.ID)
		}
	}
	values := maps.Clone(initial.Values)
	values["preset"], values["deploy"] = "standard", "show"
	for range 2 {
		if err = st.saveDisplay(values, initial.Revisions); err != nil {
			t.Fatal(err)
		}
	}
	out, err := wb.ListSyncOutbox(SyncModPreferences)
	if err != nil || len(out) != 2 {
		t.Fatalf("重复保存错误 %v %v", out, err)
	}
	for _, item := range out {
		if item.EntityType != displayEntity || item.Deleted || item.EntityID != "preset" && item.EntityID != "deploy" {
			t.Fatal("错误出站身份")
		}
	}
	if err = st.saveDisplay(initial.Values, initial.Revisions); !errors.Is(err, presentation.ErrChanged) {
		t.Fatal("旧页面覆盖已保存配置")
	}
	live, err := st.displayOptions()
	if err != nil {
		t.Fatal(err)
	}
	values["preset"] = "light"
	if err = st.saveDisplay(values, live.Revisions); err != nil {
		t.Fatal(err)
	}
	changed, err := st.displayOptions()
	if err != nil || changed.Values["deploy"] != "show" || changed.Revisions["deploy"] != live.Revisions["deploy"] {
		t.Fatal("预设覆盖了显式显示项")
	}
	delete(values, "deploy")
	if !errors.Is(st.saveDisplay(values, changed.Revisions), presentation.ErrInvalid) {
		t.Fatal("缺项清除了已有覆盖")
	}
}

// TestDisplaySnapshot 接收 t（测试上下文），无返回值。拒绝未知标识与额外内容，验证单项、快照、删除重放以及无回环。
func TestDisplaySnapshot(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	for _, bad := range []string{
		`{"schema":1,"id":"deploy","value":"show"}`,
		`{"schema":1,"id":"scripts","value":"inherit"}`,
		`{"schema":1,"id":"scripts","value":"run"}`,
		`{"schema":1,"id":"scripts","value":"hide","command":"run"}`,
		`{"schema":2,"id":"scripts","value":"show"}`,
	} {
		if !errors.Is(st.applyDisplay("scripts", json.RawMessage(bad), syncer.ApplyOpts{}), presentation.ErrInvalid) {
			t.Fatalf("接收非法正文 %s", bad)
		}
	}
	if err := st.removeDisplay("unknown"); !errors.Is(err, presentation.ErrInvalid) {
		t.Fatal("未知身份写入了墓碑")
	}
	raw := json.RawMessage(`{"schema":1,"id":"scripts","value":"hide"}`)
	if err := st.applyDisplay("scripts", raw, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	ad := syncer.NewPreferencesAdapter(nil, NewWithStore(st).PrefSpecs()...)
	all, err := ad.ExportAll(t.Context(), syncer.ExportOpts{})
	if err != nil || len(all) != 1 || all[0].EntityID != "scripts" {
		t.Fatalf("导出范围错误 %v %v", all, err)
	}
	if err = st.removeDisplay("scripts"); err != nil {
		t.Fatal(err)
	}
	res, err := ad.RestoreSnapshot(t.Context(), all, syncer.ApplyOpts{})
	if err != nil || res.Restored != 1 {
		t.Fatalf("快照恢复错误 %v %v", res, err)
	}
	item, err := ad.ExportEntity(t.Context(), displayEntity, "scripts", syncer.ExportOpts{})
	if err != nil || item == nil || item.Hash != all[0].Hash {
		t.Fatal("单项导出与快照不一致")
	}
	if out, err := wb.ListSyncOutbox(SyncModPreferences); err != nil || len(out) != 0 {
		t.Fatalf("远端或快照恢复重发 %v %v", out, err)
	}
}

// TestDisplayRecovery 接收 t（测试上下文），无返回值。模拟业务提交和出站之间的中断，确认两个偏好集合不会互相代为登记。
func TestDisplayRecovery(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	// 临时库由用例独占，单条插入原子模拟崩溃时刻，无需跨表事务或并发锁。
	if _, err := st.db.Exec("INSERT INTO projects_display_options VALUES('preset','light','revision',CURRENT_TIMESTAMP)"); err != nil {
		t.Fatal(err)
	}
	if err := st.recoverShortcuts(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(st.removeDisplay("preset"), errDisplayPending) {
		t.Fatal("覆盖了待登记的预设")
	}
	if _, err := st.exportDisplay(syncer.ExportOpts{}); !errors.Is(err, errDisplayPending) {
		t.Fatal("导出了待登记的预设")
	}
	for range 2 {
		if err := st.recoverOptions(displayGroup); err != nil {
			t.Fatal(err)
		}
	}
	out, err := wb.ListSyncOutbox(SyncModPreferences)
	if err != nil || len(out) != 1 || out[0].EntityID != "preset" || out[0].EntityType != displayEntity {
		t.Fatalf("补登身份错误 %v %v", out, err)
	}
}

// TestOptionMessage 接收 t（*testing.T，独立模块与账本），无返回值。若重名字段能改变设置或生成出站，测试失败。
// 模拟两端先后提交同一预设。错误输入必须在 SQLite 写事务前拒绝，不能因本机版本未变化而接受重复声明。
func TestOptionMessage(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	for _, path := range []string{"display-options", "shortcuts"} {
		w := taskRequest(t, st, http.MethodPost, path, json.RawMessage(`{"retry":false,"Retry":true}`))
		if w.Code != http.StatusBadRequest {
			t.Fatal("接受了重复的偏好操作", path, w.Code)
		}
	}
	raw := json.RawMessage(`{"schema":1,"id":"preset","value":"standard","value":"light"}`)
	if err := st.applyDisplay("preset", raw, syncer.ApplyOpts{}); !errors.Is(err, presentation.ErrInvalid) {
		t.Fatal("重复预设进入本机", err)
	}
	set, err := st.displayOptions()
	if err != nil || set.Values["preset"] != presentation.Full || len(set.Revisions) != 0 {
		t.Fatal("无效消息改变了默认预设", err)
	}
	if rows, err := wb.ListSyncOutbox(SyncModPreferences); err != nil || len(rows) != 0 {
		t.Fatal("无效消息产生偏好出站", err)
	}
}
