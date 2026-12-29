// 批量管理沿用 notes 页面实体，验证双端合并、回收与模块快照、独立备份及宿主整机恢复。
package adapters_test

import (
	"slices"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	modnotes "dashbord/modules/notes"
)

// TestNotesBatchSync 使用 t（*testing.T，测试上下文）模拟两台离线设备和三台空白恢复设备。
// 无返回值；同步回环、批次号变化、弱引用丢失或恢复内容不一致均终止测试。
func TestNotesBatchSync(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	a, b := newTestDevice(t, be, "A", mods), newTestDevice(t, be, "B", mods)
	applyNotesMigrationsToV3(t, a.st)
	applyNotesMigrationsToV3(t, b.st)
	one, err := a.st.NotesStore().CreateNote(modnotes.Note{Title: "资料", Tags: []string{"原有"}})
	if err != nil {
		t.Fatal(err)
	}
	two, err := a.st.NotesStore().CreateNote(modnotes.Note{Title: "草稿", Content: "[引用](#schedule/unavailable)"})
	if err != nil {
		t.Fatal(err)
	}
	syncNotes(t, a, b, a)
	// 在 d（*testDevice）获取两个页面的同一轮版本并执行 action（string），返回回收批次号，失败终止。
	// 测试串行执行，两次同步之间隔离设备，以便复现另一端同时修改正文的场景。
	apply := func(d *testDevice, action string) string {
		t.Helper()
		cmd := modnotes.NoteBatch{Action: action, Versions: map[string]time.Time{}, Tags: []string{"整理"}}
		for _, id := range []string{one.ID, two.ID} {
			n, err := d.st.NotesStore().GetNote(id)
			if err != nil {
				t.Fatal(err)
			}
			cmd.Versions[id] = n.UpdatedAt
		}
		r, err := d.st.NotesStore().ManageNotes(ctx, cmd, "测试端")
		if err != nil || r.Changed != 2 || r.SyncFailures != 0 {
			t.Fatal(r, err)
		}
		return r.BatchID
	}
	apply(a, "add_tags")
	body := "另一端的正文"
	patchNote(t, b, one.ID, modnotes.NotePatch{Content: &body})
	syncNotes(t, a, b, a, b)
	n := sameNote(t, a, b, one.ID)
	if !slices.Contains(n.Tags, "原有") || !slices.Contains(n.Tags, "整理") || n.Content != body {
		t.Fatal(n)
	}
	apply(b, "pin")
	syncNotes(t, b, a, b)
	if !sameNote(t, a, b, two.ID).Pinned {
		t.Fatal("置顶未同步")
	}
	batch := apply(a, "trash")
	syncNotes(t, a, b, a, b)
	// 验证 d（*testDevice，目标设备）的批次与内容。无返回值，任一缺失即失败。
	check := func(d *testDevice) {
		t.Helper()
		for _, id := range []string{one.ID, two.ID} {
			n, err := d.st.NotesStore().GetNote(id)
			if err != nil || !n.Pinned || !slices.Contains(n.Tags, "整理") || n.DeletedAt == nil || n.TrashBatch != batch || batch == "" {
				t.Fatal(n, err)
			}
			if id == two.ID && n.Content != two.Content {
				t.Fatal("悬空引用发生变化")
			}
		}
	}
	check(b)
	ad := newNotesAdapter(a.st)
	records, err := ad.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := ad.ExportBackup(ctx, modnotes.BackupExportOpts{Purpose: modnotes.PurposeFullBackup})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"快照", "独立包"} {
		d := newTestDevice(t, syncer.NewMemoryBackend(), mode, mods)
		applyNotesMigrationsToV3(t, d.st)
		restore := newNotesAdapter(d.st)
		if mode == "快照" {
			_, err = restore.RestoreSnapshot(ctx, records, syncer.ApplyOpts{})
		} else {
			_, err = restore.RestoreBackup(ctx, bundle, syncer.ApplyOpts{})
		}
		if err != nil {
			t.Fatal(mode, err)
		}
		check(d)
	}
	// 宿主整机备份走内核的 ExportAll，与独立知识库包分开验证，确保批次完整且未影响其他模块。
	deviceBackup, err := a.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	fresh := newTestDevice(t, be, "整机恢复", mods)
	applyNotesMigrationsToV3(t, fresh.st)
	if _, err = fresh.eng.RestoreDeviceBackup(ctx, deviceBackup["key"].(string), []string{store.SyncModNotes}); err != nil {
		t.Fatal(err)
	}
	check(fresh)
	if count, err := b.st.NotesStore().RestoreTrashBatch(batch); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	syncNotes(t, b, a, b, a)
	for _, id := range []string{one.ID, two.ID} {
		if n := sameNote(t, a, b, id); n.DeletedAt != nil || n.TrashBatch != "" {
			t.Fatal(n)
		}
	}
}
