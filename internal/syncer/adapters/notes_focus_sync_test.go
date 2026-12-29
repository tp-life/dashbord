// 专注偏好使用现有笔记适配器，验证逐项离线合并、回环防护与两种恢复路径。
package adapters_test

import (
	"context"
	"testing"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	modnotes "dashbord/modules/notes"
)

// TestNotesFocusSync 以 t（*testing.T，测试上下文）模拟两台设备及空白恢复设备。
// 无返回值，任一同步、校验或恢复失败均终止测试。偏好由数值与按平台隔离的快捷键映射组成，无跨模块引用，重置写回默认值。
func TestNotesFocusSync(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	a := newTestDevice(t, be, "A", mods)
	b := newTestDevice(t, be, "B", mods)
	for _, d := range []*testDevice{a, b} {
		applyNotesMigrationsToV3(t, d.st)
	}

	// 对 d（*testDevice）原子更新 key、value（string，偏好名和整数文本），无需跨行锁。无返回值，写失败终止。
	set := func(d *testDevice, key, value string) {
		t.Helper()
		if err := d.st.NotesStore().SetNotePref("focus."+key, "all", value); err != nil {
			t.Fatal(err)
		}
	}
	// 顺序同步 devices（若干 *testDevice），用明确的同步边界模拟离线编辑。无返回值，失败终止。
	run := func(devices ...*testDevice) {
		t.Helper()
		for _, d := range devices {
			if _, err := d.eng.RunSync(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	// 同一平台映射必须作为整体写入，不同平台需要独立收敛。Linux 显式恢复默认并覆盖上次的自定义值。
	const mac = `{"create":"Mod+Alt+N","find":"Mod+F","help":"Mod+/","replace":"Mod+Alt+F","save":"Mod+Alt+S","search":"Mod+Shift+F","today":"Mod+Alt+D"}`
	const windows = `{"create":"Mod+Alt+N","find":"Mod+F","help":"Mod+/","replace":"Mod+Alt+F","save":"Mod+Alt+W","search":"Mod+Shift+F","today":"Mod+Alt+D"}`
	// 对 d（*testDevice）按平台 platform 写入映射 value（均为 string）。单行写入无需额外事务，失败终止，无返回值。
	setKeys := func(d *testDevice, platform, value string) {
		t.Helper()
		if err := d.st.NotesStore().SetNotePref("editor.shortcuts", platform, value); err != nil {
			t.Fatal(err)
		}
	}
	// 对 d（*testDevice）读回各独立字段，单线程只读无需事务。无返回值，缺项或值不一致终止。
	check := func(d *testDevice) {
		t.Helper()
		for platform, want := range map[string]string{"windows": windows, "mac": mac, "linux": "{}"} {
			row, err := d.st.NotesStore().GetNotePref("editor.shortcuts", platform)
			if err != nil || row == nil || row.ValueJSON != want {
				t.Fatalf("平台 %s 按键应为 %s，实际 %+v，错误 %v", platform, want, row, err)
			}
		}
		for k, want := range map[string]string{"width": "840", "size": "20", "paragraph": "0"} {
			row, err := d.st.NotesStore().GetNotePref("focus."+k, "all")
			if err != nil || row.ValueJSON != want {
				t.Fatalf("%s 应为 %s，实际 %+v，错误 %v", k, want, row, err)
			}
		}
	}
	setKeys(a, "mac", mac)
	setKeys(a, "linux", mac)
	set(a, "paragraph", "1")
	set(a, "size", "16")
	run(a, b)
	setKeys(a, "windows", windows)
	setKeys(b, "linux", "{}")
	set(a, "width", "840")
	set(b, "size", "20")
	set(b, "paragraph", "0")
	run(a, b, a, b)
	for _, d := range []*testDevice{a, b} {
		check(d)
		report, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if r := report.Modules[store.SyncModNotes]; r.Pushed != 0 || r.Pulled != 0 {
			t.Fatalf("偏好重复传输 %+v", r)
		}
	}
	adapter := newNotesAdapter(a.st)
	records, err := adapter.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	c := newTestDevice(t, syncer.NewMemoryBackend(), "C", mods)
	applyNotesMigrationsToV3(t, c.st)
	restore := newNotesAdapter(c.st)
	if _, err := restore.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	check(c)
	// 模拟基线之后的远端修改先到达，本机有更晚且还没推送的同项调整，必须保留本机值。
	id := modnotes.NotePrefEntityID("focus.size", "all")
	baseRecord, err := adapter.ExportEntity(ctx, "note_pref", id, syncer.ExportOpts{})
	if err != nil || baseRecord == nil {
		t.Fatalf("无法读取同步基线 %v", err)
	}
	set(b, "size", "22")
	remote, err := newNotesAdapter(b.st).ExportEntity(ctx, "note_pref", id, syncer.ExportOpts{})
	if err != nil || remote == nil {
		t.Fatalf("无法导出离线修改 %v", err)
	}
	set(c, "size", "24")
	base := &store.SyncState{
		BaseHash: baseRecord.Hash, BaseHLC: syncer.HLC{WallMS: 1000, DeviceID: "A"}.String(),
		LocalDirty: true, LocalHLC: syncer.HLC{WallMS: 3000, DeviceID: "C"}.String(),
	}
	remote.BaseHLC = base.BaseHLC
	remote.HLC = syncer.HLC{WallMS: 2000, DeviceID: "B"}.String()
	result, err := restore.ApplyRemote(ctx, *remote, base, syncer.ApplyOpts{LocalDeviceID: "C"})
	if err != nil || !result.NeedsPush || result.Applied {
		t.Fatalf("本机较新偏好未保留 %+v %v", result, err)
	}
	if row, err := c.st.NotesStore().GetNotePref("focus.size", "all"); err != nil || row.ValueJSON != "24" {
		t.Fatalf("本机字号被覆盖 %+v %v", row, err)
	}
	bundle, err := adapter.ExportBackup(ctx, modnotes.BackupExportOpts{Purpose: modnotes.PurposeFullBackup})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restore.RestoreBackup(ctx, bundle, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	check(c)
}
