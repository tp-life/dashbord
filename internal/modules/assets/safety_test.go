package assets_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"dashbord/internal/modules/assets"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// mockS3 is a path-style object store with several buckets. Objects are keyed "bucket/key".
type mockS3 struct {
	mu         sync.Mutex
	objects    map[string]string
	uploads    map[string]map[string]string // upload id -> part number -> body
	failDelete map[string]bool
	url        string
}

func etagOf(body string) string { return fmt.Sprintf("et-%d-%.12s", len(body), body) }

func newMockS3(t *testing.T) *mockS3 {
	t.Helper()
	b := &mockS3{objects: map[string]string{}, uploads: map[string]map[string]string{}, failDelete: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(b.handle))
	t.Cleanup(srv.Close)
	b.url = srv.URL
	return b
}

func (b *mockS3) handle(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	k := strings.TrimPrefix(r.URL.Path, "/")
	q := r.URL.Query()
	body, _ := io.ReadAll(r.Body)
	switch r.Method {
	case http.MethodHead, http.MethodGet:
		v, ok := b.objects[k]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("ETag", `"`+etagOf(v)+`"`)
		w.Header().Set("Content-Length", fmt.Sprint(len(v)))
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, v)
		}
	case http.MethodPost:
		if q.Has("uploads") {
			id := fmt.Sprintf("up%d", len(b.uploads)+1)
			b.uploads[id] = map[string]string{}
			fmt.Fprintf(w, `<InitiateMultipartUploadResult><UploadId>%s</UploadId></InitiateMultipartUploadResult>`, id)
			return
		}
		parts := b.uploads[q.Get("uploadId")]
		var sb strings.Builder
		for i := 1; i <= len(parts); i++ {
			sb.WriteString(parts[fmt.Sprint(i)])
		}
		b.objects[k] = sb.String()
		delete(b.uploads, q.Get("uploadId"))
		fmt.Fprintf(w, `<CompleteMultipartUploadResult><ETag>"%s"</ETag></CompleteMultipartUploadResult>`, etagOf(sb.String()))
	case http.MethodPut:
		if id := q.Get("uploadId"); id != "" {
			b.uploads[id][q.Get("partNumber")] = string(body)
			w.Header().Set("ETag", `"p`+q.Get("partNumber")+`"`)
			return
		}
		if from := r.Header.Get("x-amz-copy-source"); from != "" {
			from, _ = url.PathUnescape(strings.TrimPrefix(from, "/"))
			body = []byte(b.objects[from])
		}
		b.objects[k] = string(body)
		w.Header().Set("ETag", `"`+etagOf(string(body))+`"`)
	case http.MethodDelete:
		if b.failDelete[k] {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if id := q.Get("uploadId"); id != "" {
			delete(b.uploads, id)
		} else {
			delete(b.objects, k)
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (b *mockS3) get(k string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.objects[k]
	return v, ok
}

func (b *mockS3) set(k, v string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.objects[k] = v
}

func (b *mockS3) source(t *testing.T, st *store.Store, bucket, accessKey string) store.AssetSource {
	t.Helper()
	src, err := st.CreateAssetSource(store.AssetSource{
		Name: "桶 " + bucket, Kind: store.AssetSourceS3, Endpoint: b.url, Bucket: bucket,
		AccessKey: accessKey, SecretKey: "s", PathStyle: true, UploadPrefix: "in/",
	})
	if err != nil {
		t.Fatal(err)
	}
	return src
}

// addAsset stores an object and indexes it the way an upload would.
func (b *mockS3) addAsset(t *testing.T, st *store.Store, src store.AssetSource, key, body, sha string) store.Asset {
	t.Helper()
	b.set(src.Bucket+"/"+key, body)
	a, _, err := st.UpsertAsset(store.Asset{
		SourceID: src.ID, ObjectKey: key, SizeBytes: int64(len(body)), SHA256: sha, ETag: etagOf(body),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func call(router *chi.Mux, method, path string, body any) (int, map[string]any, *httptest.ResponseRecorder) {
	raw, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(string(raw))))
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out, rec
}

func failures(out map[string]any) int {
	list, _ := out["failed"].([]any)
	return len(list)
}

func TestMergeDeleteRemoteOnlyAfterVerification(t *testing.T) {
	router, st, _ := newTestRouter(t)
	b := newMockS3(t)
	s1, s2 := b.source(t, st, "b1", "k"), b.source(t, st, "b2", "k")
	const mergePath = "/api/assets/analytics/duplicates/merge"
	n := 0
	// pair indexes the same content in both buckets.
	pair := func() (store.Asset, store.Asset) {
		n++
		body := fmt.Sprintf("body-%02d", n)
		sha := strings.Repeat(fmt.Sprintf("%02d", n), 32)
		key := fmt.Sprintf("k%02d.bin", n)
		return b.addAsset(t, st, s1, key, body, sha), b.addAsset(t, st, s2, "dup-"+key, body, sha)
	}
	merge := func(keep store.Asset, dups ...store.Asset) (int, map[string]any) {
		ids := []string{}
		for _, d := range dups {
			ids = append(ids, d.ID)
		}
		code, out, _ := call(router, http.MethodPost, mergePath, map[string]any{"keep_id": keep.ID, "remove_ids": ids, "delete_remote": true})
		return code, out
	}

	t.Run("deletes verified copies", func(t *testing.T) {
		keep, dup := pair()
		code, out := merge(keep, dup)
		if code != http.StatusOK || out["remote_deleted"] != 1.0 || failures(out) != 0 {
			t.Fatalf("merge: %d %v", code, out)
		}
		if _, ok := b.get("b2/" + dup.ObjectKey); ok {
			t.Fatal("remote duplicate must be gone")
		}
		if _, err := st.GetAsset(dup.ID); err == nil {
			t.Fatal("index entry must be gone")
		}
	})
	t.Run("kept file missing", func(t *testing.T) {
		keep, dup := pair()
		b.mu.Lock()
		delete(b.objects, "b1/"+keep.ObjectKey)
		b.mu.Unlock()
		if code, out := merge(keep, dup); code != http.StatusConflict {
			t.Fatalf("want 409: %d %v", code, out)
		}
		if _, ok := b.get("b2/" + dup.ObjectKey); !ok {
			t.Fatal("the only copy left was deleted")
		}
		if getAsset(t, st, dup.ID).TrashedAt != nil {
			t.Fatal("index must be unchanged")
		}
	})
	t.Run("duplicate changed since the last scan", func(t *testing.T) {
		keep, dup := pair()
		_, dup2 := pair()
		_ = st.SetAssetETag(dup2.ID, dup2.ETag)
		b.set("b2/"+dup.ObjectKey, "EDITED!")
		if code, out := merge(keep, dup, dup2); code != http.StatusConflict {
			t.Fatalf("want 409: %d %v", code, out)
		}
		for _, d := range []store.Asset{dup, dup2} { // dup2 has another hash: not a duplicate at all
			if _, ok := b.get("b2/" + d.ObjectKey); !ok {
				t.Fatalf("%s was deleted", d.ObjectKey)
			}
		}
	})
	t.Run("remote delete fails", func(t *testing.T) {
		keep, dup := pair()
		b.mu.Lock()
		b.failDelete["b2/"+dup.ObjectKey] = true
		b.mu.Unlock()
		code, out := merge(keep, dup)
		if code != http.StatusOK || out["remote_deleted"] != 0.0 || failures(out) != 1 {
			t.Fatalf("failure must be reported: %d %v", code, out)
		}
		if a, err := st.GetAsset(dup.ID); err != nil || a.TrashedAt == nil {
			t.Fatalf("a file that still exists must stay in the trash: %v", err)
		}
	})
	t.Run("two sources on one bucket", func(t *testing.T) {
		alias := b.source(t, st, "b1", "k2")
		keep, _ := pair()
		body, _ := b.get("b1/" + keep.ObjectKey)
		same := b.addAsset(t, st, alias, keep.ObjectKey, body, keep.SHA256)
		if code, out := merge(keep, same); code != http.StatusConflict {
			t.Fatalf("want 409: %d %v", code, out)
		}
		if _, ok := b.get("b1/" + keep.ObjectKey); !ok {
			t.Fatal("the kept file itself was deleted")
		}
	})
}

func TestCopyToSourceNeverOverwrites(t *testing.T) {
	for name, dstKey := range map[string]string{"same account": "k", "another account": "other"} {
		t.Run(name, func(t *testing.T) {
			router, st, dir := newTestRouter(t)
			b := newMockS3(t)
			src, dst := b.source(t, st, "b1", "k"), b.source(t, st, "b2", dstKey)
			one := b.addAsset(t, st, src, "a/clip.txt", "first", "")
			two := b.addAsset(t, st, src, "b/clip.txt", "second!", "")
			gone := b.addAsset(t, st, src, "c/gone.txt", "x", "")
			b.mu.Lock()
			delete(b.objects, "b1/c/gone.txt")
			b.mu.Unlock()
			root := filepath.Join(dir, "vol")
			writeFile(t, filepath.Join(root, "clip.txt"), "from disk")
			local := newLocalSource(t, st, root)
			mustScan(t, router, local.ID)
			b.set("b2/in/clip.txt", "already there")

			// The missing one comes first: it must not stop the rest.
			code, out, _ := call(router, http.MethodPost, "/api/assets/items/batch", map[string]any{
				"action": "copy_to_source", "target_source_id": dst.ID,
				"ids": []string{gone.ID, one.ID, two.ID, store.AssetSyncID(local.ID, "clip.txt")},
			})
			if code != http.StatusOK || out["affected"] != 3.0 || failures(out) != 1 {
				t.Fatalf("copy: %d %v", code, out)
			}
			if v, _ := b.get("b2/in/clip.txt"); v != "already there" {
				t.Fatalf("existing object overwritten: %q", v)
			}
			got := map[string]bool{}
			list, _, _ := st.ListAssets(store.AssetQuery{SourceID: dst.ID})
			for _, a := range list {
				v, ok := b.get("b2/" + a.ObjectKey)
				if !ok || a.ETag != etagOf(v) || a.SizeBytes != int64(len(v)) {
					t.Fatalf("index does not describe the copy: %+v %q", a, v)
				}
				got[v] = true
			}
			if len(got) != 3 || !got["first"] || !got["second!"] || !got["from disk"] {
				t.Fatalf("copies: %v", got)
			}
		})
	}
}

func TestCopyLargeObjectInParts(t *testing.T) {
	defer assets.SetCopyPartSize(4)()
	router, st, _ := newTestRouter(t)
	b := newMockS3(t)
	src, dst := b.source(t, st, "b1", "k"), b.source(t, st, "b2", "other")
	body := "0123456789abcdefghijklmnopqrstuvwxyz!"
	a := b.addAsset(t, st, src, "big.bin", body, "")
	code, out, _ := call(router, http.MethodPost, "/api/assets/items/batch", map[string]any{
		"action": "copy_to_source", "target_source_id": dst.ID, "ids": []string{a.ID},
	})
	if code != http.StatusOK || out["affected"] != 1.0 {
		t.Fatalf("copy: %d %v", code, out)
	}
	list, _, _ := st.ListAssets(store.AssetQuery{SourceID: dst.ID})
	if len(list) != 1 {
		t.Fatalf("copies: %d", len(list))
	}
	if v, _ := b.get("b2/" + list[0].ObjectKey); v != body {
		t.Fatalf("copied content: %q", v)
	}
	if len(b.uploads) != 0 {
		t.Fatal("unfinished multipart upload left behind")
	}
}

func TestPublicURLOnlyForPublicBuckets(t *testing.T) {
	router, st, _ := newTestRouter(t)
	preset := []store.AssetCDNPreset{{ID: "w", Name: "w", Suffix: "?w=1"}, {ID: "t", Name: "t", Suffix: "https://img.example/{key}"}}
	for _, tc := range []struct {
		name    string
		acl     bool
		base    string
		public  bool
		presets int
	}{{"private", false, "", false, 1}, {"acl", true, "", true, 2}, {"cdn", false, "https://cdn.example", true, 2}} {
		src, err := st.CreateAssetSource(store.AssetSource{
			Name: tc.name, Kind: store.AssetSourceS3, Endpoint: "https://oss.example", Bucket: "b", AccessKey: "k", SecretKey: "s",
			PublicACL: tc.acl, PublicBase: tc.base, CDNPresets: preset,
		})
		if err != nil {
			t.Fatal(err)
		}
		a, _, _ := st.UpsertAsset(store.Asset{SourceID: src.ID, ObjectKey: tc.name + ".png"}, nil)
		_, out, _ := call(router, http.MethodGet, "/api/assets/items/"+a.ID, nil)
		item := out["item"].(map[string]any)
		u, _ := item["public_url"].(string)
		presets, _ := item["preset_urls"].(map[string]any)
		if (u != "") != tc.public || len(presets) != tc.presets {
			t.Errorf("%s: public_url=%q presets=%v", tc.name, u, presets)
		}
		_, out, _ = call(router, http.MethodPost, "/api/assets/items/"+a.ID+"/play-url", map[string]any{})
		if u, _ := out["public_url"].(string); (u != "") != tc.public || out["url"] == "" {
			t.Errorf("%s: play-url %v", tc.name, out)
		}
	}
}

func TestStreamSandboxesActiveContent(t *testing.T) {
	router, st, dir := newTestRouter(t)
	root := filepath.Join(dir, "vol")
	for _, f := range []string{"a.svg", "a.html", "a.txt", "a.mp3"} {
		writeFile(t, filepath.Join(root, f), "<svg/>")
	}
	src := newLocalSource(t, st, root)
	mustScan(t, router, src.ID)
	for f, want := range map[string]bool{"a.svg": true, "a.html": true, "a.txt": true, "a.mp3": false} {
		_, _, rec := call(router, http.MethodGet, "/api/assets/items/"+store.AssetSyncID(src.ID, f)+"/stream", nil)
		if got := strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox"); rec.Code != 200 || got != want {
			t.Errorf("%s: %d sandboxed=%v", f, rec.Code, got)
		}
	}
}

func TestUpdateSourceRespectsLocalBindingRules(t *testing.T) {
	m, router, st, _ := newTestModule(t)
	allowed := true
	m.LocalAllowed = func() bool { return allowed }
	src, err := st.CreateAssetSource(store.AssetSource{Name: "盘", Kind: store.AssetSourceLocal, LocalRootPath: "/a", DefaultExportDir: "/out"})
	if err != nil {
		t.Fatal(err)
	}
	p := "/api/assets/sources/" + src.ID
	if code, out, _ := call(router, http.MethodPatch, p, map[string]any{"name": "盘", "kind": "local", "local_root_path": "/b"}); code != 200 {
		t.Fatalf("update: %d %v", code, out)
	}
	if bd, _ := st.GetAssetLocalBinding(src.ID); bd.LocalRootPath != "/b" || bd.DefaultExportDir != "/out" {
		t.Fatalf("export dir must survive: %+v", bd)
	}
	allowed = false
	if code, _, _ := call(router, http.MethodPatch, p, map[string]any{"name": "改名", "kind": "local", "local_root_path": "/etc"}); code != http.StatusForbidden {
		t.Fatalf("want 403, got %d", code)
	}
	if code, _, _ := call(router, http.MethodPatch, p, map[string]any{"name": "改名", "kind": "local", "local_root_path": "/b"}); code != 200 {
		t.Fatalf("an unchanged path must not block other edits: %d", code)
	}
	if bd, _ := st.GetAssetLocalBinding(src.ID); bd.LocalRootPath != "/b" {
		t.Fatalf("path changed: %+v", bd)
	}
}

func TestSanitizeUploadFilenameKeepsRunesWhole(t *testing.T) {
	for _, in := range []string{strings.Repeat("素材", 60) + ".MP4", strings.Repeat("🎬", 90) + ".mp4", "a" + strings.Repeat("图", 79) + ".png"} {
		out := assets.SanitizeUploadFilename(in)
		if !utf8.ValidString(out) || len(out) > 240 || !strings.Contains(out, ".") {
			t.Errorf("%d bytes, valid=%v: %q", len(out), utf8.ValidString(out), out)
		}
	}
}
