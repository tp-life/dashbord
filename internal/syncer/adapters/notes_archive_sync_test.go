// 用正式宿主装配和内存对象存储区分实时同步、设备归档与恢复前保护，不连接用户云端。
package adapters_test

import (
	"bytes"
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"dashbord/internal/store"
	"dashbord/modules/notes"
	"github.com/tp-life/workbench/syncer"
)

// TestNotesDeviceArchiveWithoutLiveBlobs 以 t（测试上下文）模拟三设备，无返回值。
// 实时同步默认不得传修订和原件，独立归档必须在空白设备恢复两者及所属页面，失败终止测试。
func TestNotesDeviceArchiveWithoutLiveBlobs(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	// 设备名 name（字符串）隔离各端主库。注册实际附件目录，让导出和恢复经过宿主完整调用链。
	device := func(name string) *testDevice {
		d := newTestDevice(t, be, name, map[string]bool{store.SyncModNotes: true})
		applyNotesMigrationsToV3(t, d.st)
		d.eng.UseDatasetBackend(be)
		d.eng.Register(newNotesAdapter(d.st).WithAssetsDir(filepath.Join(d.dir, "notes-assets")))
		return d
	}
	a, b, c := device("source"), device("live"), device("restore")
	st := a.st.NotesStore()
	n, err := st.CreateNote(notes.Note{Title: "同步与归档", Content: "当前版本"})
	if err != nil {
		t.Fatal(err)
	}
	rev, _, err := st.SaveNoteRevision(n.ID, n.Title, "", "旧正文", nil, "manual", "原稿")
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("完整归档必须包含这个文件")
	name := notes.SHA256Hex(data)[:24] + ".pdf"
	hash, err := notes.WriteAttachmentAtomically(filepath.Join(a.dir, "notes-assets"), name, data, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.RegisterAttachment(notes.NoteAttachment{NoteID: n.ID, Filename: name, Kind: "file", SHA256: hash, SizeBytes: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	syncNotes(t, a, b, a)
	if rows, err := b.st.NotesStore().ListNoteRevisions(n.ID); err != nil || len(rows) != 0 {
		t.Fatalf("修订不应进入实时同步 %v %v", rows, err)
	}
	if _, err = os.Stat(filepath.Join(b.dir, "notes-assets", name)); !os.IsNotExist(err) {
		t.Fatalf("实时同步意外下载原件 %v", err)
	}
	// 直接观察旧客户端能够列举的路径。新版实体、墓碑和带原件的快照都不能落入旧前缀。
	if legacy, err := be.List(ctx, "sync/notes/"); err != nil || len(legacy) != 0 {
		t.Fatalf("旧客户端可见新版日志 %v %v", legacy, err)
	}
	points, err := b.eng.ListSnapshots(ctx, store.SyncModNotes)
	if err != nil || len(points) == 0 {
		t.Fatalf("未创建隔离快照 %v %v", points, err)
	}
	point := device("point")
	if _, err := point.eng.RestoreModuleSnapshot(ctx, store.SyncModNotes, points[0].Key); err != nil {
		t.Fatal(err)
	}
	if r, _, err := point.st.NotesStore().GetNoteRevision(n.ID, rev.ID); err != nil || r.Content != "旧正文" {
		t.Fatalf("时间点未还原关闭同步的历史 %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(point.dir, "notes-assets", name)); err != nil || !bytes.Equal(raw, data) {
		t.Fatalf("时间点未还原原件 %v", err)
	}
	backup, err := a.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	result, err := c.eng.RestoreDeviceBackup(ctx, backup["key"].(string), []string{store.SyncModNotes})
	if err != nil || result[store.SyncModNotes].Restored == 0 {
		t.Fatalf("恢复失败 %v %v", result, err)
	}
	got, err := c.st.NotesStore().GetNote(n.ID)
	if err != nil || got.Content != n.Content {
		t.Fatalf("正文不符 %v %v", got, err)
	}
	history, _, err := c.st.NotesStore().GetNoteRevision(n.ID, rev.ID)
	if err != nil || history.Content != "旧正文" {
		t.Fatalf("历史不符 %v %v", history, err)
	}
	raw, err := os.ReadFile(filepath.Join(c.dir, "notes-assets", name))
	if err != nil || !bytes.Equal(data, raw) {
		t.Fatalf("原件不符 %v", err)
	}
}

// TestNotesDatasetLegacyReadOnly 使用 t（测试上下文）在同一内存桶并存旧、新对象路径，无返回值。
// 旧端使用原始后端，无法发现新端日志。新端必须能读取旧快照，且编辑、永久删除都不能覆盖旧对象。
func TestNotesDatasetLegacyReadOnly(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	enabled := map[string]bool{store.SyncModNotes: true}
	legacy := newTestDevice(t, be, "legacy", enabled)
	modern := newTestDevice(t, be, "modern", enabled)
	peer := newTestDevice(t, be, "peer", enabled)
	for _, d := range []*testDevice{legacy, modern, peer} {
		applyNotesMigrationsToV3(t, d.st)
		if d != legacy {
			d.eng.UseDatasetBackend(be)
		}
	}
	original, err := legacy.st.NotesStore().CreateNote(notes.Note{Title: "旧库基线", Content: "不可回写旧端"})
	if err != nil {
		t.Fatal(err)
	}
	syncNotes(t, legacy)
	// 逐一比较字节，不能只核对文件数量。快照若在同一秒被覆盖，文件数量仍会相同。
	legacyObjects := func() map[string]string {
		objects, err := be.List(ctx, "sync/notes/")
		if err != nil {
			t.Fatal(err)
		}
		result := map[string]string{}
		for _, obj := range objects {
			data, err := be.Get(ctx, obj.Key)
			if err != nil {
				t.Fatal(err)
			}
			result[obj.Key] = notes.SHA256Hex(data)
		}
		return result
	}
	old := legacyObjects()
	if len(old) == 0 {
		t.Fatal("旧端未产生同步对象")
	}
	syncNotes(t, modern, peer)
	body := "仅新版读取"
	if _, err := modern.st.NotesStore().UpdateNote(original.ID, notes.NotePatch{Content: &body}); err != nil {
		t.Fatal(err)
	}
	syncNotes(t, modern, peer)
	if n, err := peer.st.NotesStore().GetNote(original.ID); err != nil || n.Content != body {
		t.Fatalf("新端未读到修改 %v %v", n, err)
	}
	if _, _, err := modern.st.NotesStore().TrashNote(original.ID, "modern"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := modern.st.NotesStore().PurgeNote(original.ID); err != nil {
		t.Fatal(err)
	}
	syncNotes(t, modern, peer)
	if n, err := peer.st.NotesStore().GetNote(original.ID); err == nil || n != nil {
		t.Fatalf("未同步永久删除 %v", n)
	}
	if !maps.Equal(old, legacyObjects()) {
		t.Fatal("新端污染了旧协议对象")
	}
	syncNotes(t, legacy)
	if n, err := legacy.st.NotesStore().GetNote(original.ID); err != nil || n.Content != original.Content {
		t.Fatalf("旧端误读新版修改或墓碑 %v %v", n, err)
	}
}
