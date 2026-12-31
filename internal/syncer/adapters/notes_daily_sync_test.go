// 每日笔记的双设备同步测试覆盖离线创建、正文冲突与收敛后的零上传。
package adapters_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	"dashbord/modules/notes"
)

// TestNotesSync_DailyNoteDeterministic 使用 t（*testing.T）模拟双端离线追加同一天的闪记，无返回值。
// 同步失败、正文丢失、目录重复、图床配置被覆盖或收敛后继续上传时终止测试。
func TestNotesSync_DailyNoteDeterministic(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	// 每日追加现已与收件箱同事务写入，按真实工作台启动流程对两端执行模块迁移。
	applyNotesMigrationsToV3(t, devA.st)
	applyNotesMigrationsToV3(t, devB.st)
	ctx := context.Background()
	nmA := notes.NewWithStore(devA.st.NotesStore(), filepath.Join(t.TempDir(), "notesA"))
	nmB := notes.NewWithStore(devB.st.NotesStore(), filepath.Join(t.TempDir(), "notesB"))

	nsB, _ := devB.st.NotesStore().GetNotesSettings()
	nsB.ImageStore = notes.ImageStore{Type: notes.ImageStoreS3, Bucket: "b-images", Endpoint: "https://img.b.example", SecretKey: "b-secret"}
	_ = devB.st.NotesStore().SaveNotesSettings(nsB)
	nsA, _ := devA.st.NotesStore().GetNotesSettings()
	nsA.DailyFolderTitle, nsA.ClipTemplate = "日记", "- {{time}} {{note}}"
	_ = devA.st.NotesStore().SaveNotesSettings(nsA)

	if _, err := nmA.AppendFlashNote(nil, &notes.FlashNote{Date: "2026-12-14", Time: "09:00", Note: "来自 A"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	if _, err := nmB.AppendFlashNote(nil, &notes.FlashNote{Date: "2026-12-14", Time: "10:00", Note: "来自 B"}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*testDevice{devA, devB, devA} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}

	dayID, rootID := notes.DailyNoteID("2026-12-14"), notes.DailyNotesRootID()
	for label, st := range map[string]*store.Store{"A": devA.st, "B": devB.st} {
		list, _ := st.NotesStore().ListAllNotesForSync()
		roots, days, all := 0, 0, ""
		for _, n := range list {
			if n.ID == rootID {
				roots++
			}
			if n.ID == dayID {
				days++
			}
			full, _ := st.NotesStore().GetNote(n.ID)
			all += full.Content
		}
		if roots != 1 || days != 1 || len(list) > 3 {
			t.Fatalf("device %s: roots=%d days=%d notes=%d", label, roots, days, len(list))
		}
		if !strings.Contains(all, "来自 A") || !strings.Contains(all, "来自 B") {
			t.Fatalf("device %s lost a flash note: %q", label, all)
		}
	}
	got, _ := devB.st.NotesStore().GetNotesSettings()
	if got.DailyFolderTitle != "日记" || got.ClipTemplate != "- {{time}} {{note}}" || got.ImageStore.Bucket != "b-images" || got.ImageStore.SecretKey != "b-secret" {
		t.Fatalf("B settings after sync: %+v", got)
	}

	be.ResetStats()
	for _, d := range []*testDevice{devA, devB} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("second sync uploaded %d bytes", be.UploadedBytes)
	}
}

// TestNotesSync_DailyNoteCreatedAt 使用 t（*testing.T）验证跨秒创建的同一篇日记能收敛，无返回值。
// 写入或同步失败、创建时间未统一、再次同步产生上传时终止测试。
func TestNotesSync_DailyNoteCreatedAt(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	a := newTestDevice(t, be, "A", mods)
	b := newTestDevice(t, be, "B", mods)
	applyNotesMigrationsToV3(t, a.st)
	applyNotesMigrationsToV3(t, b.st)

	// 载荷时间精确到秒。固定两端创建时间，只让这个字段不同，避免依赖机器速度或碰巧跨秒。
	const day = "2026-12-14"
	id := notes.DailyNoteID(day)
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	for i, d := range []*testDevice{a, b} {
		_, err := d.st.NotesStore().CreateNoteWithID(notes.Note{
			ID: id, Title: day, CreatedAt: at.Add(time.Duration(i) * time.Second),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []*testDevice{a, b, a} {
		if _, err := d.eng.RunSync(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
	}

	// 先检查两端实际落库的时间，避免多跑一轮同步掩盖首次合入后的差异。
	left, err := a.st.NotesStore().GetNote(id)
	if err != nil {
		t.Fatal(err)
	}
	right, err := b.st.NotesStore().GetNote(id)
	if err != nil {
		t.Fatal(err)
	}
	if !left.CreatedAt.Equal(right.CreatedAt) {
		t.Fatalf("每日笔记创建时间未收敛：A=%v B=%v", left.CreatedAt, right.CreatedAt)
	}
	be.ResetStats()
	for _, d := range []*testDevice{a, b} {
		if _, err := d.eng.RunSync(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("跨秒创建后再次同步上传了 %d 字节", be.UploadedBytes)
	}
}
