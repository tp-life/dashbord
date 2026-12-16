package assets_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dashbord/internal/modules/assets"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func batchDelete(t *testing.T, router *chi.Mux, body map[string]any) (affected, remote, kept int, failed []any) {
	t.Helper()
	body["action"] = "delete"
	code, out, rec := call(router, "POST", "/api/assets/items/batch", body)
	if code != 200 {
		t.Fatalf("batch delete: %d %s", code, rec.Body.String())
	}
	failed, _ = out["failed"].([]any)
	return int(out["affected"].(float64)), int(out["remote_deleted"].(float64)), int(out["kept_files"].(float64)), failed
}

func exists(st *store.Store, id string) bool {
	_, err := st.GetAsset(id)
	return err == nil
}

// Emptying the trash deletes what it can and says what it could not; nothing outside the trash goes.
func TestEmptyTrashWithRemoteFiles(t *testing.T) {
	_, router, st, dir := newTestModule(t)
	b := newMockS3(t)
	s3 := b.source(t, st, "media", "ak")
	ro := b.source(t, st, "archive", "ak")
	locked := b.addAsset(t, st, ro, "in/ro.png", "ro", "")
	ro.ReadOnly = true
	if _, err := st.UpdateAssetSource(ro.ID, ro); err != nil {
		t.Fatal(err)
	}
	gone := b.addAsset(t, st, s3, "in/gone.png", "gone", "")
	refused := b.addAsset(t, st, s3, "in/refused.png", "refused", "")
	restored := b.addAsset(t, st, s3, "in/restored.png", "restored", "")
	root := filepath.Join(dir, "vol")
	writeFile(t, filepath.Join(root, "clip.txt"), "clip")
	vol := newLocalSource(t, st, root)
	mustScan(t, router, vol.ID)
	clip := store.AssetSyncID(vol.ID, "clip.txt")
	b.failDelete["media/in/refused.png"] = true

	for _, id := range []string{locked.ID, gone.ID, refused.ID, clip} { // restored was taken out of the trash meanwhile
		if err := st.TrashAsset(id); err != nil {
			t.Fatal(err)
		}
	}
	ids := []string{locked.ID, gone.ID, refused.ID, restored.ID, clip, "no-such-asset"}
	affected, remote, kept, failed := batchDelete(t, router, map[string]any{"ids": ids, "only": "trashed", "delete_remote": true})
	if affected != 3 || remote != 1 || kept != 2 || len(failed) != 2 {
		t.Fatalf("affected=%d remote=%d kept=%d failed=%v", affected, remote, kept, failed)
	}
	if exists(st, gone.ID) || exists(st, locked.ID) || exists(st, clip) || !exists(st, refused.ID) || !exists(st, restored.ID) {
		t.Fatal("wrong assets left in the index")
	}
	if _, ok := b.get("media/in/gone.png"); ok {
		t.Error("remote file of a deleted asset is still there")
	}
	for _, k := range []string{"archive/in/ro.png", "media/in/restored.png"} {
		if _, ok := b.get(k); !ok {
			t.Errorf("%s was deleted", k)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "clip.txt")); err != nil {
		t.Error("local file was deleted")
	}
	// Kept files stay out of the library.
	if sum := mustScan(t, router, vol.ID); sum["added"] != 0 || sum["ignored"] != 1 {
		t.Fatalf("rescan: %v", sum)
	}
}

// Two sources can cover one bucket. Deleting the trashed entry of one must not take the file from the other.
func TestRemoteDeleteKeepsFileUsedByAnotherSource(t *testing.T) {
	_, router, st, _ := newTestModule(t)
	b := newMockS3(t)
	one, two := b.source(t, st, "media", "ak"), b.source(t, st, "media", "ak2")
	a := b.addAsset(t, st, one, "in/shared.png", "shared", "")
	other := b.addAsset(t, st, two, "in/shared.png", "shared", "")
	if err := st.TrashAsset(a.ID); err != nil {
		t.Fatal(err)
	}
	if affected, _, _, failed := batchDelete(t, router, map[string]any{"ids": []string{a.ID}, "only": "trashed", "delete_remote": true}); affected != 0 || len(failed) != 1 {
		t.Fatalf("batch: affected=%d failed=%v", affected, failed)
	}
	code, _, _ := call(router, "DELETE", "/api/assets/items/"+a.ID+"?permanent=1&delete_remote=1", nil)
	if _, ok := b.get("media/in/shared.png"); !ok || code != 409 {
		t.Fatalf("single delete: code=%d, file kept=%v", code, ok)
	}
	// Once nothing else needs it, it can go.
	if err := st.TrashAsset(other.ID); err != nil {
		t.Fatal(err)
	}
	if _, remote, _, failed := batchDelete(t, router, map[string]any{"ids": []string{a.ID, other.ID}, "only": "trashed", "delete_remote": true}); remote != 2 || len(failed) != 0 {
		t.Fatalf("remote=%d failed=%v", remote, failed)
	}
}

func TestMissingViewAndRemoval(t *testing.T) {
	_, router, st, dir := newTestModule(t)
	root := filepath.Join(dir, "vol")
	for i := 0; i < 4; i++ {
		writeFile(t, filepath.Join(root, fmt.Sprintf("%d.txt", i)), fmt.Sprint("body", i))
	}
	src := newLocalSource(t, st, root)
	mustScan(t, router, src.ID)
	id := func(i int) string { return store.AssetSyncID(src.ID, fmt.Sprintf("%d.txt", i)) }
	for _, i := range []int{0, 1} {
		if err := os.Remove(filepath.Join(root, fmt.Sprintf("%d.txt", i))); err != nil {
			t.Fatal(err)
		}
	}
	mustScan(t, router, src.ID)

	if keys, total := listKeys(t, router, "missing=1&sort=title_asc"); total != 2 || len(keys) != 2 || keys[0] != "0.txt" {
		t.Fatalf("missing view: %v (%d)", keys, total)
	}
	_, counts, _ := call(router, "GET", "/api/assets/counts", nil)
	if counts["missing"].(float64) != 2 {
		t.Fatalf("counts: %v", counts)
	}
	remove := map[string]any{"ids": []string{id(0), id(1), id(2)}, "only": "missing"}

	// Disk not mounted: the folder is gone, or only its empty mount point is left.
	if err := os.Rename(root, root+".away"); err != nil {
		t.Fatal(err)
	}
	for _, mountPoint := range []bool{false, true} {
		if mountPoint {
			if err := os.Mkdir(root, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if affected, _, _, failed := batchDelete(t, router, remove); affected != 0 || len(failed) != 3 {
			t.Fatalf("unmounted (mount point %v): affected=%d failed=%v", mountPoint, affected, failed)
		}
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root+".away", root); err != nil {
		t.Fatal(err)
	}

	writeFile(t, filepath.Join(root, "1.txt"), "body1") // came back after the last scan
	affected, _, _, failed := batchDelete(t, router, remove)
	if affected != 1 || len(failed) != 2 || exists(st, id(0)) || !exists(st, id(1)) || !exists(st, id(2)) {
		t.Fatalf("affected=%d failed=%v", affected, failed)
	}
	if getAsset(t, st, id(1)).RemoteMissing {
		t.Error("a file that came back is still flagged as missing")
	}
}

func TestMissingRemovalChecksBucket(t *testing.T) {
	_, router, st, _ := newTestModule(t)
	b := newMockS3(t)
	src := b.source(t, st, "media", "ak")
	back := b.addAsset(t, st, src, "in/back.png", "back", "")
	lost := b.addAsset(t, st, src, "in/lost.png", "lost", "")
	b.mu.Lock()
	delete(b.objects, "media/in/lost.png")
	b.mu.Unlock()
	for _, id := range []string{back.ID, lost.ID} {
		if err := st.SetAssetRemoteMissing(id, true); err != nil {
			t.Fatal(err)
		}
	}
	affected, _, _, failed := batchDelete(t, router, map[string]any{"ids": []string{back.ID, lost.ID}, "only": "missing"})
	if affected != 1 || len(failed) != 1 || !exists(st, back.ID) || exists(st, lost.ID) {
		t.Fatalf("affected=%d failed=%v", affected, failed)
	}
}

// Files must land in the folder the user is looking at, also if its name is not plain ASCII.
func TestUploadPrefixKeepsFolderNames(t *testing.T) {
	now := time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)
	for in, want := range map[string]string{
		"素材 包/第1期（终版）/":       "素材 包/第1期（终版）/",
		"in/{yyyy}/{mm}/{dd}": "in/2026/03/04/",
		"../../etc/x":         "etc/x/",
		`a\..\..\b`:           "b/",
		"a\x00b\n/c":          "ab/c/",
		"  /":                 "",
	} {
		if got := assets.ExpandUploadPrefix(in, now); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}
