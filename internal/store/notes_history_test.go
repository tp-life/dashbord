package store_test

import (
	"path/filepath"
	"testing"
	"time"

	"dashbord/internal/crypto"
	"dashbord/internal/store"
)

func openNotesHistoryStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("crypto: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), c)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestNoteTrashBatchRestorePurgeAndScheduleRefs(t *testing.T) {
	st := openNotesHistoryStore(t)

	parent, err := st.CreateNote(store.Note{Title: "Parent", Content: "parent body"})
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	child, err := st.CreateNote(store.Note{ParentID: parent.ID, Title: "Child", Content: "child body"})
	if err != nil {
		t.Fatalf("create child: %v", err)
	}
	ev, err := st.CreateScheduleEvent(store.ScheduleEvent{
		Title:   "Linked Event",
		StartAt: time.Now().UTC(),
		EndAt:   time.Now().UTC().Add(time.Hour),
		NoteID:  parent.ID,
	})
	if err != nil {
		t.Fatalf("create event: %v", err)
	}

	batchID, count, err := st.TrashNote(parent.ID, "MacBook")
	if err != nil || count != 2 || batchID == "" {
		t.Fatalf("trash failed: batch=%s count=%d err=%v", batchID, count, err)
	}

	// Trashed notes must not appear in ListNotes or search.
	if list, err := st.ListNotes(""); err != nil || len(list) != 0 {
		t.Fatalf("expected 0 active notes, got %d err=%v", len(list), err)
	}
	if list, err := st.ListNotes("parent"); err != nil || len(list) != 0 {
		t.Fatalf("expected 0 search results for trashed note, got %d", len(list))
	}

	// Schedule reference must still exist while note is in trash.
	gotEv, err := st.GetScheduleEvent(ev.ID)
	if err != nil || gotEv.NoteID != parent.ID {
		t.Fatalf("expected schedule ref preserved while trashed, got %q err=%v", gotEv.NoteID, err)
	}

	batches, err := st.ListTrashBatches()
	if err != nil || len(batches) != 1 || batches[0].Count != 2 || batches[0].Device != "MacBook" {
		t.Fatalf("unexpected trash batches: %+v err=%v", batches, err)
	}

	// Restore entire batch.
	restored, err := st.RestoreTrashBatch(batchID)
	if err != nil || restored != 2 {
		t.Fatalf("restore batch failed: n=%d err=%v", restored, err)
	}
	if list, _ := st.ListNotes(""); len(list) != 2 {
		t.Fatalf("expected 2 restored notes, got %d", len(list))
	}

	// Trash child, purge parent, then restore child -> child must restore to root!
	childBatch, _, err := st.TrashNote(child.ID, "MacBook")
	if err != nil {
		t.Fatalf("trash child: %v", err)
	}
	if _, _, err := st.PurgeNote(parent.ID); err != nil {
		t.Fatalf("purge parent: %v", err)
	}
	// Schedule ref MUST be cleared on permanent purge.
	gotEv, _ = st.GetScheduleEvent(ev.ID)
	if gotEv.NoteID != "" {
		t.Fatalf("expected schedule ref cleared after permanent purge, got %q", gotEv.NoteID)
	}
	if _, err := st.RestoreTrashBatch(childBatch); err != nil {
		t.Fatalf("restore orphan child: %v", err)
	}
	restoredChild, err := st.GetNote(child.ID)
	if err != nil || restoredChild.ParentID != "" || restoredChild.DeletedAt != nil {
		t.Fatalf("expected child restored to root, got parent=%q deleted=%v err=%v", restoredChild.ParentID, restoredChild.DeletedAt, err)
	}
}

func TestNoteRevisionsDedupeRetentionAndLockedCiphertext(t *testing.T) {
	st := openNotesHistoryStore(t)
	n, err := st.CreateNote(store.Note{Title: "RevNote", Content: "v1"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	// Deduplication: identical content skips second save.
	rev1, ok1, err := st.SaveNoteRevision(n.ID, "RevNote", "", "hello world", nil, "session", "")
	if err != nil || !ok1 || rev1 == nil {
		t.Fatalf("first rev failed: %v", err)
	}
	_, ok2, err := st.SaveNoteRevision(n.ID, "RevNote", "", "hello world", nil, "session", "")
	if err != nil || ok2 {
		t.Fatalf("expected dedupe on identical content")
	}

	// Retention policy across time buckets + manual permanence.
	now := time.Now().UTC()
	_, _, _ = st.SaveNoteRevisionAt(n.ID, "RevNote", "", "old manual", nil, "manual", "重要里程碑", now.AddDate(0, 0, -400))
	_, _, _ = st.SaveNoteRevisionAt(n.ID, "RevNote", "", "ancient auto", nil, "session", "", now.AddDate(0, 0, -250))
	day1 := now.AddDate(0, 0, -10).Truncate(24 * time.Hour).Add(2 * time.Hour)
	_, _, _ = st.SaveNoteRevisionAt(n.ID, "RevNote", "", "d10-a", nil, "session", "", day1)
	_, _, _ = st.SaveNoteRevisionAt(n.ID, "RevNote", "", "d10-b", nil, "session", "", day1.Add(3*time.Hour))

	if _, err := st.PruneNoteRevisions(now); err != nil {
		t.Fatalf("prune: %v", err)
	}
	list, err := st.ListNoteRevisions(n.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	hasManual := false
	hasAncient := false
	d10Count := 0
	for _, r := range list {
		if r.Kind == "manual" {
			hasManual = true
		}
		if r.CreatedAt.Before(now.AddDate(0, 0, -200)) && r.Kind != "manual" {
			hasAncient = true
		}
		if r.CreatedAt.Format("2006-01-02") == day1.Format("2006-01-02") {
			d10Count++
		}
	}
	if !hasManual {
		t.Fatalf("manual revision must be kept forever")
	}
	if hasAncient {
		t.Fatalf("auto revision >180d must be pruned")
	}
	if d10Count != 1 {
		t.Fatalf("expected 1 revision kept for 10-day-old day, got %d", d10Count)
	}

	// Encrypted revision stores only ciphertext, never plaintext.
	cipherBlob := []byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02}
	srev, ok, err := st.SaveNoteRevision(n.ID, "Secret", "", "", cipherBlob, "manual", "密文快照")
	if err != nil || !ok || !srev.Locked {
		t.Fatalf("sealed revision failed: ok=%v err=%v", ok, err)
	}
	det, rawSealed, err := st.GetNoteRevision(n.ID, srev.ID)
	if err != nil || det.Content != "" || len(rawSealed) != len(cipherBlob) {
		t.Fatalf("expected ciphertext only, got content=%q sealed=%d err=%v", det.Content, len(rawSealed), err)
	}
}
