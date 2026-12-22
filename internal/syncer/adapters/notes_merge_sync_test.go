package adapters_test

import (
	"context"
	"reflect"
	"testing"

	"dashbord/internal/store"

	modnotes "github.com/tp-life/dashbord/modules/notes"
	"github.com/tp-life/workbench/syncer"
)

func syncNotes(t *testing.T, devs ...*testDevice) {
	t.Helper()
	for _, d := range devs {
		if _, err := d.eng.RunSync(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
	}
}

// sameNote fails unless both devices hold the same version, and nothing is left to send.
func sameNote(t *testing.T, a, b *testDevice, id string) *modnotes.Note {
	t.Helper()
	na, errA := a.st.NotesStore().GetNote(id)
	nb, errB := b.st.NotesStore().GetNote(id)
	if errA != nil || errB != nil {
		t.Fatal(errA, errB)
	}
	if na.Title != nb.Title || na.Content != nb.Content || na.SortOrder != nb.SortOrder || na.ParentID != nb.ParentID ||
		na.Pinned != nb.Pinned || !reflect.DeepEqual(na.Tags, nb.Tags) {
		t.Fatalf("diverged:\nA %+v\nB %+v", na, nb)
	}
	for _, d := range []*testDevice{a, b} {
		res, err := d.eng.RunSync(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if m := res.Modules[store.SyncModNotes]; m.Pushed != 0 {
			t.Fatalf("second sync pushed %d records", m.Pushed)
		}
	}
	return na
}

func patchNote(t *testing.T, d *testDevice, id string, p modnotes.NotePatch) {
	t.Helper()
	if _, err := d.st.NotesStore().UpdateNote(id, p); err != nil {
		t.Fatal(err)
	}
}

func TestNotesFieldMergeSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	a, b := newTestDevice(t, be, "A", mods), newTestDevice(t, be, "B", mods)
	n, _ := a.st.NotesStore().CreateNote(modnotes.Note{Title: "甲", Content: "正文", Tags: []string{"共同", "旧"}})
	other, _ := a.st.NotesStore().CreateNote(modnotes.Note{Title: "乙"})
	syncNotes(t, a, b, a)
	count := func(want int) {
		t.Helper()
		for _, d := range []*testDevice{a, b} {
			if l, _ := d.st.NotesStore().ListAllNotesForSync(); len(l) != want {
				t.Fatalf("%d notes, want %d", len(l), want)
			}
		}
	}

	// Reordering and tagging on A while B writes: both kept, no conflict copy.
	if _, err := a.st.NotesStore().MoveNote(n.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	moved, _ := a.st.NotesStore().GetNote(n.ID)
	tagsA, tagsB := []string{"共同", "来自A"}, []string{"共同", "旧", "来自B"}
	body := "B 写的正文"
	patchNote(t, a, n.ID, modnotes.NotePatch{Tags: &tagsA})
	patchNote(t, b, n.ID, modnotes.NotePatch{Content: &body, Tags: &tagsB})
	syncNotes(t, a, b, a, b)
	got := sameNote(t, a, b, n.ID)
	if got.Content != body || got.SortOrder != moved.SortOrder || !reflect.DeepEqual(got.Tags, modnotes.NormalizeNoteTags([]string{"共同", "来自A", "来自B"})) {
		t.Fatalf("merged = %+v", got)
	}
	count(2)
	if c, _ := b.st.ListSyncConflicts(true); len(c) != 0 {
		t.Fatalf("unexpected conflicts: %+v", c)
	}

	// B pushes several times before A syncs: A's pending title survives older titles in B's records.
	title, icon, body2 := "甲改名", "🌱", "B 再写"
	patchNote(t, a, n.ID, modnotes.NotePatch{Title: &title})
	patchNote(t, b, n.ID, modnotes.NotePatch{Icon: &icon})
	syncNotes(t, b)
	patchNote(t, b, n.ID, modnotes.NotePatch{Content: &body2})
	syncNotes(t, b, a, b, a)
	if got = sameNote(t, a, b, n.ID); got.Title != title || got.Icon != icon || got.Content != body2 {
		t.Fatalf("merged = %+v", got)
	}

	// Trash on A, text on B.
	body3 := "B 第三版"
	if _, _, err := a.st.NotesStore().TrashNote(n.ID, "A"); err != nil {
		t.Fatal(err)
	}
	patchNote(t, b, n.ID, modnotes.NotePatch{Content: &body3})
	syncNotes(t, a, b, a, b)
	if got = sameNote(t, a, b, n.ID); got.DeletedAt == nil || got.Content != body3 || !got.UpdatedAt.After(*got.DeletedAt) {
		t.Fatalf("merged = %+v", got)
	}
	if _, err := a.st.NotesStore().RestoreTrashBatch(got.TrashBatch); err != nil {
		t.Fatal(err)
	}
	syncNotes(t, a, b, a)

	// Both write: the later text wins, the other becomes a tagged copy, A's pin is kept either way.
	count(2)
	bodyA, bodyB, pin := "A 同时写", "B 同时写", true
	patchNote(t, a, n.ID, modnotes.NotePatch{Content: &bodyA, Pinned: &pin})
	patchNote(t, b, n.ID, modnotes.NotePatch{Content: &bodyB})
	syncNotes(t, a, b, a, b)
	got = sameNote(t, a, b, n.ID)
	count(3)
	if !got.Pinned || (got.Content != bodyA && got.Content != bodyB) {
		t.Fatalf("main = %+v", got)
	}
	conf, _ := b.st.ListSyncConflicts(true)
	if len(conf) == 0 {
		t.Fatal("no conflict recorded")
	}
	cp := sameNote(t, a, b, conf[0].CopyID)
	if cp.Content == got.Content || !reflect.DeepEqual(cp.Tags, got.Tags) {
		t.Fatalf("copy = %+v", cp)
	}
	_ = other
}

// Two devices that pushed at the same moment, neither having seen the other's record.
func TestNotesFieldMergeBothPushed(t *testing.T) {
	ctx := context.Background()
	st := func(name string) (*testDevice, *modnotes.NotesAdapter) {
		d := newTestDevice(t, syncer.NewMemoryBackend(), name, map[string]bool{store.SyncModNotes: true})
		return d, newNotesAdapter(d.st)
	}
	a, na := st("A")
	b, nb := st("B")
	hlc := func(ms int64, dev string) string { return syncer.HLC{WallMS: ms, DeviceID: dev}.String() }
	setBase := func(d *testDevice, r syncer.ChangeRecord) {
		_ = d.st.UpsertSyncState(store.SyncState{Module: "notes", EntityType: "note", EntityID: r.EntityID, BaseHash: r.Hash, BaseHLC: r.HLC, FieldHLCs: r.FieldHLCs})
	}
	n, _ := a.st.NotesStore().CreateNote(modnotes.Note{Title: "甲", Content: "正文", Tags: []string{"x"}})
	common, _ := na.ExportEntity(ctx, "note", n.ID, syncer.ExportOpts{})
	common.HLC = hlc(1000, "a")
	res, err := nb.ApplyRemote(ctx, *common, nil, syncer.ApplyOpts{})
	if err != nil || !res.Applied {
		t.Fatal(err)
	}
	setBase(a, *common)
	setBase(b, *common)
	push := func(d *testDevice, ad *modnotes.NotesAdapter, ms int64, dev string) syncer.ChangeRecord {
		r, _ := ad.ExportEntity(ctx, "note", n.ID, syncer.ExportOpts{})
		r.HLC, r.BaseHLC = hlc(ms, dev), common.HLC
		setBase(d, *r)
		return *r
	}
	title, body := "A 的标题", "B 的正文"
	tagsA, tagsB := []string{"x", "a"}, []string{"x", "b"}
	patchNote(t, a, n.ID, modnotes.NotePatch{Title: &title, Tags: &tagsA})
	patchNote(t, b, n.ID, modnotes.NotePatch{Content: &body, Tags: &tagsB})
	ra, rb := push(a, na, 2000, "a"), push(b, nb, 3000, "b")
	apply := func(d *testDevice, ad *modnotes.NotesAdapter, r syncer.ChangeRecord) {
		base, _ := d.st.GetSyncState("notes", "note", n.ID)
		res, err := ad.ApplyRemote(ctx, r, base, syncer.ApplyOpts{})
		if err != nil || !res.NeedsPush || res.Conflict != nil {
			t.Fatalf("apply: %+v %v", res, err)
		}
	}
	apply(a, na, rb)
	apply(b, nb, ra)
	for _, d := range []*testDevice{a, b} {
		got, _ := d.st.NotesStore().GetNote(n.ID)
		if got.Title != title || got.Content != body || !reflect.DeepEqual(got.Tags, []string{"a", "b", "x"}) {
			t.Fatalf("merged = %+v", got)
		}
	}
}

// Baselines written by an older version are completed on the next sync, without uploading anything.
func TestNotesFieldBaselineBackfill(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a := newTestDevice(t, be, "A", map[string]bool{store.SyncModNotes: true})
	n, _ := a.st.NotesStore().CreateNote(modnotes.Note{Title: "甲"})
	syncNotes(t, a)
	base, _ := a.st.GetSyncState("notes", "note", n.ID)
	base.FieldHLCs = map[string]string{"body_hash": base.FieldHLCs["body_hash"]}
	_ = a.st.UpsertSyncState(*base)
	res, err := a.eng.RunSync(context.Background(), nil)
	if err != nil || res.Modules["notes"].Pushed != 0 {
		t.Fatalf("pushed %d, %v", res.Modules["notes"].Pushed, err)
	}
	if base, _ = a.st.GetSyncState("notes", "note", n.ID); base.FieldHLCs["h:title"] == "" {
		t.Fatal("baseline not completed")
	}
}

func TestNotesTagsAndOrderSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	a := newTestDevice(t, syncer.NewMemoryBackend(), "A", map[string]bool{store.SyncModNotes: true})
	x, _ := a.st.NotesStore().CreateNote(modnotes.Note{Title: "一", Tags: []string{"b", "a"}})
	y, _ := a.st.NotesStore().CreateNote(modnotes.Note{Title: "二"})
	if _, err := a.st.NotesStore().MoveNote(y.ID, "", x.ID); err != nil {
		t.Fatal(err)
	}
	ad := newNotesAdapter(a.st)
	snap, err := ad.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	none := []string{}
	patchNote(t, a, x.ID, modnotes.NotePatch{Tags: &none})
	if _, err := a.st.NotesStore().MoveNote(x.ID, "", y.ID); err != nil {
		t.Fatal(err)
	}
	fresh := newTestDevice(t, syncer.NewMemoryBackend(), "C", map[string]bool{store.SyncModNotes: true})
	for _, d := range []*testDevice{a, fresh} {
		if _, err := newNotesAdapter(d.st).RestoreSnapshot(ctx, snap, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		gx, _ := d.st.NotesStore().GetNote(x.ID)
		gy, _ := d.st.NotesStore().GetNote(y.ID)
		if !reflect.DeepEqual(gx.Tags, []string{"a", "b"}) || gy.SortOrder >= gx.SortOrder {
			t.Fatalf("restored x=%+v y=%+v", gx, gy)
		}
	}
}
