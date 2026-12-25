package assets_test

import (
	"dashbord/modules/assets"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// mockBucket is a listable in-memory bucket whose ETags follow the object content.
type mockBucket struct {
	mu      sync.Mutex
	objects map[string]string
}

func (b *mockBucket) put(key, body string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.objects[key] = body
}

func (b *mockBucket) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if r.URL.Query().Get("list-type") == "2" {
			var sb strings.Builder
			sb.WriteString(`<ListBucketResult><IsTruncated>false</IsTruncated>`)
			for k, v := range b.objects {
				fmt.Fprintf(&sb, `<Contents><Key>%s</Key><LastModified>2026-12-11T00:00:00Z</LastModified><ETag>"et-%s"</ETag><Size>%d</Size></Contents>`, k, v, len(v))
			}
			sb.WriteString(`</ListBucketResult>`)
			_, _ = w.Write([]byte(sb.String()))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func scan(t *testing.T, router *chi.Mux, sourceID string) (int, map[string]int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/assets/sources/"+sourceID+"/scan", strings.NewReader(`{}`)))
	var sum map[string]int
	_ = json.Unmarshal(rec.Body.Bytes(), &sum)
	return rec.Code, sum, rec.Body.String()
}

func mustScan(t *testing.T, router *chi.Mux, sourceID string) map[string]int {
	t.Helper()
	code, sum, body := scan(t, router, sourceID)
	if code != http.StatusOK {
		t.Fatalf("scan: %d %s", code, body)
	}
	return sum
}

func newLocalSource(t *testing.T, st *assets.Store, root string) assets.AssetSource {
	t.Helper()
	src, err := st.CreateAssetSource(assets.AssetSource{Name: "盘", Kind: assets.AssetSourceLocal, LocalRootPath: root})
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func writeFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func getAsset(t *testing.T, st *assets.Store, id string) assets.Asset {
	t.Helper()
	a, err := st.GetAsset(id)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestScanKeepsTrashedAssetsInTrash(t *testing.T) {
	router, st, dir := newTestRouter(t)
	root := filepath.Join(dir, "vol")
	p := filepath.Join(root, "a.txt")
	writeFile(t, p, "one")
	src := newLocalSource(t, st, root)
	mustScan(t, router, src.ID)
	id := assets.AssetSyncID(src.ID, "a.txt")
	if err := st.TrashAsset(id); err != nil {
		t.Fatal(err)
	}

	mustScan(t, router, src.ID)
	if getAsset(t, st, id).TrashedAt == nil {
		t.Fatal("rescan must not restore a trashed asset")
	}
	// Even when the file changed on disk meanwhile.
	writeFile(t, p, "one more")
	sum := mustScan(t, router, src.ID)
	if getAsset(t, st, id).TrashedAt == nil || sum["added"] != 0 || sum["updated"] != 0 {
		t.Fatalf("rescan of a changed trashed file must leave it in the trash: %+v", sum)
	}
}

func TestScanContentChangeDropsStaleFingerprint(t *testing.T) {
	b := &mockBucket{objects: map[string]string{"a.bin": "v1"}}
	srv := b.serve(t)
	router, st, dir := newTestRouter(t)
	s3src, err := st.CreateAssetSource(assets.AssetSource{Name: "桶", Kind: assets.AssetSourceS3, Endpoint: srv.URL, Bucket: "bucket", AccessKey: "a", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "vol")
	writeFile(t, filepath.Join(root, "a.bin"), "v1")
	local := newLocalSource(t, st, root)

	for _, src := range []assets.AssetSource{s3src, local} {
		mustScan(t, router, src.ID)
		id := assets.AssetSyncID(src.ID, "a.bin")
		if _, err := st.UpdateAssetProbe(id, assets.AssetProbeUpdate{SHA256: "old-sha", Width: 10, Height: 20, DurationMs: 5, DominantColor: "#112233", MetaStatus: assets.AssetMetaReady}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertAssetMediaCache(assets.AssetMediaCache{AssetID: id, Fingerprint: "x", ThumbRel: "thumbs/x.jpg"}); err != nil {
			t.Fatal(err)
		}
		note := "保留我"
		if _, err := st.UpdateAsset(id, assets.AssetPatch{Note: &note}); err != nil {
			t.Fatal(err)
		}
	}
	b.put("a.bin", "version two")
	writeFile(t, filepath.Join(root, "a.bin"), "version two")

	for _, src := range []assets.AssetSource{s3src, local} {
		sum := mustScan(t, router, src.ID)
		a := getAsset(t, st, assets.AssetSyncID(src.ID, "a.bin"))
		if sum["updated"] != 1 || a.SHA256 != "" || a.Width != 0 || a.DurationMs != 0 || a.DominantColor != "" || a.HasThumb {
			t.Fatalf("%s: stale content metadata must be dropped: %+v %+v", src.Name, sum, a)
		}
		if a.MetaStatus != assets.AssetMetaPending || a.SizeBytes != int64(len("version two")) || a.Note != "保留我" {
			t.Fatalf("%s: unexpected asset after content change: %+v", src.Name, a)
		}
		if sum = mustScan(t, router, src.ID); sum["updated"] != 0 || sum["skipped"] != 1 {
			t.Fatalf("%s: second scan should be a no-op: %+v", src.Name, sum)
		}
	}
}

func TestScanLocalTouchKeepsMetadata(t *testing.T) {
	router, st, dir := newTestRouter(t)
	root := filepath.Join(dir, "vol")
	p := filepath.Join(root, "a.bin")
	writeFile(t, p, "same")
	src := newLocalSource(t, st, root)
	mustScan(t, router, src.ID)
	id := assets.AssetSyncID(src.ID, "a.bin")
	if a := getAsset(t, st, id); strings.HasPrefix(a.ETag, "local:") {
		t.Fatalf("the machine-local fingerprint must not land in the synced etag: %q", a.ETag)
	}
	const shaSame = "0967115f2813a3541eaef77de9d9d5773f1c0c04314b0bbfe4ff3b3b1c55b5d5" // sha256("same")
	if _, err := st.UpdateAssetProbe(id, assets.AssetProbeUpdate{SHA256: shaSame}); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	if sum := mustScan(t, router, src.ID); sum["updated"] != 0 || getAsset(t, st, id).SHA256 != shaSame {
		t.Fatalf("a touched but identical file must keep its fingerprint: %+v", sum)
	}
	// Same size, different content: only the hash can tell.
	writeFile(t, p, "diff")
	later = later.Add(time.Hour)
	_ = os.Chtimes(p, later, later)
	if sum := mustScan(t, router, src.ID); sum["updated"] != 1 || getAsset(t, st, id).SHA256 != "" {
		t.Fatalf("same-size content change must be detected: %+v", sum)
	}
}

func TestScanUnavailableRootDoesNotMarkMissing(t *testing.T) {
	router, st, dir := newTestRouter(t)
	real := filepath.Join(dir, "disk")
	writeFile(t, filepath.Join(real, "a.txt"), "one")
	writeFile(t, filepath.Join(real, "sub", "b.txt"), "two")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	src := newLocalSource(t, st, link)
	if sum := mustScan(t, router, src.ID); sum["added"] != 2 {
		t.Fatalf("a symlinked root must be scanned: %+v", sum)
	}
	ids := []string{assets.AssetSyncID(src.ID, "a.txt"), assets.AssetSyncID(src.ID, "sub/b.txt")}
	assertPresent := func(when string) {
		t.Helper()
		for _, id := range ids {
			if getAsset(t, st, id).RemoteMissing {
				t.Fatalf("%s: asset wrongly marked missing", when)
			}
		}
	}

	if err := os.Chmod(filepath.Join(real, "sub"), 0); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		mustScan(t, router, src.ID)
		assertPresent("unreadable subdirectory")
	}
	_ = os.Chmod(filepath.Join(real, "sub"), 0o755)

	// Unplugged disk: the mount point is gone, or left behind empty.
	if err := os.Rename(real, real+".off"); err != nil {
		t.Fatal(err)
	}
	if code, _, body := scan(t, router, src.ID); code == http.StatusOK {
		t.Fatalf("scan of a vanished root must fail: %s", body)
	}
	assertPresent("vanished root")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _, body := scan(t, router, src.ID); code == http.StatusOK {
		t.Fatalf("scan of an empty mount point must fail: %s", body)
	}
	assertPresent("empty mount point")

	// A really deleted file is still reported.
	_ = os.Remove(real)
	_ = os.Rename(real+".off", real)
	_ = os.Remove(filepath.Join(real, "a.txt"))
	if sum := mustScan(t, router, src.ID); sum["missing"] != 1 || !getAsset(t, st, ids[0]).RemoteMissing {
		t.Fatalf("deleted file must be reported missing: %+v", sum)
	}
}

func TestRemovedAssetsStayIgnoredUntilRestored(t *testing.T) {
	router, st, dir := newTestRouter(t)
	root := filepath.Join(dir, "vol")
	writeFile(t, filepath.Join(root, "a.txt"), "one")
	writeFile(t, filepath.Join(root, "b.txt"), "two")
	src := newLocalSource(t, st, root)
	mustScan(t, router, src.ID)
	idA, idB := assets.AssetSyncID(src.ID, "a.txt"), assets.AssetSyncID(src.ID, "b.txt")
	do := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
		}
		return rec
	}

	do(http.MethodDelete, "/api/assets/items/"+idA+"?permanent=1", "")
	// b vanished from disk before it was removed: a new file at that path is welcome.
	_ = os.Remove(filepath.Join(root, "b.txt"))
	mustScan(t, router, src.ID)
	do(http.MethodDelete, "/api/assets/items/"+idB+"?permanent=1", "")
	writeFile(t, filepath.Join(root, "b.txt"), "new b")

	sum := mustScan(t, router, src.ID)
	if sum["added"] != 1 || sum["ignored"] != 1 {
		t.Fatalf("only b may come back: %+v", sum)
	}
	if _, err := st.GetAsset(idA); err == nil {
		t.Fatal("ignored asset was indexed again")
	}
	var list []assets.AssetIgnoredKey
	_ = json.Unmarshal(do(http.MethodGet, "/api/assets/sources/"+src.ID+"/ignored", "").Body.Bytes(), &list)
	if len(list) != 1 || list[0].ID != idA || list[0].ObjectKey != "a.txt" {
		t.Fatalf("ignore list: %+v", list)
	}

	do(http.MethodPost, "/api/assets/sources/"+src.ID+"/ignored/restore", `{"ids":["`+idA+`"]}`)
	if sum = mustScan(t, router, src.ID); sum["added"] != 1 || sum["ignored"] != 0 {
		t.Fatalf("a restored path must be indexed again: %+v", sum)
	}

	// Uploading to an ignored path also takes it back.
	do(http.MethodDelete, "/api/assets/items/"+idA+"?permanent=1", "")
	if _, _, err := st.UpsertAsset(assets.Asset{SourceID: src.ID, ObjectKey: "a.txt", Origin: "upload"}, nil); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.ListAssetIgnoredKeys(src.ID); len(list) != 0 {
		t.Fatalf("upload must clear the ignore entry: %+v", list)
	}
}
