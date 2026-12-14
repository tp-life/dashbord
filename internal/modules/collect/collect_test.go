package collect

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/crypto"
	"dashbord/internal/store"
	"dashbord/internal/syncer"

	"github.com/go-chi/chi/v5"
)

type fakeChannel struct {
	be  syncer.Backend
	key []byte
}

func (f fakeChannel) BlobChannel(context.Context) (syncer.Backend, []byte, error) {
	return f.be, f.key, nil
}

func newTestModule(t *testing.T, ch BlobChannel) (*Module, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	m := New(st, dir)
	m.Blobs = ch
	r := chi.NewRouter()
	m.Mount(r)
	return m, r
}

func upload(t *testing.T, h http.Handler, name, ctype string, body []byte) map[string]any {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := make(map[string][]string)
	hdr["Content-Disposition"] = []string{`form-data; name="file"; filename="` + name + `"`}
	hdr["Content-Type"] = []string{ctype}
	pw, _ := mw.CreatePart(hdr)
	_, _ = pw.Write(body)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/collect/blobs", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func TestDetectKindAndVideoRef(t *testing.T) {
	cases := map[string]string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ":      "video",
		"https://youtu.be/dQw4w9WgXcQ":                     "video",
		"https://www.bilibili.com/video/BV1GJ411x7h7/?p=1": "video",
		"https://cdn.example.com/ep1.mp3?x=1":              "audio",
		"https://example.com/blog/post":                    "link",
	}
	for in, want := range cases {
		if got := DetectKind(in); got != want {
			t.Errorf("DetectKind(%s)=%s want %s", in, got, want)
		}
	}
	if p, id := VideoRef("https://www.bilibili.com/video/BV1GJ411x7h7"); p != "bilibili" || id != "BV1GJ411x7h7" {
		t.Fatalf("bilibili ref: %s %s", p, id)
	}
}

func TestParsePageMeta(t *testing.T) {
	base, _ := url.Parse("https://example.com/a/b")
	page := `<html><head><title> Fallback </title>
<meta property="og:title" content="OG Title"><meta property="og:site_name" content="Example">
<meta name="description" content="Desc"><meta property="og:image" content="/img.png">
<link rel="icon" href="/fav.ico"></head><body>ignored</body></html>`
	var meta pageMeta
	parsePageMeta(strings.NewReader(page), base, &meta)
	if meta.Title != "OG Title" || meta.SiteName != "Example" || meta.Cover != "https://example.com/img.png" || meta.Favicon != "https://example.com/fav.ico" || meta.Description != "Desc" {
		t.Fatalf("meta: %+v", meta)
	}
}

func TestPublicOnlyRefusesPrivateTargets(t *testing.T) {
	m, _ := newTestModule(t, nil)
	m.PublicOnly = func() bool { return true }
	if err := m.checkFetchable(context.Background(), "http://127.0.0.1:8080/"); err == nil {
		t.Fatal("loopback must be refused in server mode")
	}
	if err := m.checkFetchable(context.Background(), "file:///etc/passwd"); err == nil {
		t.Fatal("non-http scheme must be refused")
	}
}

func TestNoteMarkdownTemplate(t *testing.T) {
	md := NoteMarkdown(&store.CollectItem{ID: "abcdefgh-1", Title: "T", URL: "https://x.dev", Content: "摘抄", Note: "备注"})
	for _, want := range []string{"> 摘抄", "来源：[T](https://x.dev)", `<div data-collect="abcdefgh-1"></div>`, "备注"} {
		if !strings.Contains(md, want) {
			t.Fatalf("missing %q in %s", want, md)
		}
	}
}

func TestUploadServeAndEncryptedFileSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	key := bytes.Repeat([]byte{7}, 32)
	ch := fakeChannel{be: be, key: key}
	a, ha := newTestModule(t, ch)
	b, hb := newTestModule(t, ch)

	content := []byte("hello collect file content — 中文")
	sum := sha256.Sum256(content)
	sha := hex.EncodeToString(sum[:])
	out := upload(t, ha, "note.txt", "text/plain", content)
	if out["kind"] != "file" {
		t.Fatalf("kind: %v", out["kind"])
	}
	if blob := out["blob"].(map[string]any); blob["sha256"] != sha {
		t.Fatalf("sha: %v", blob)
	}
	// Same content again → same blob, no duplicate file.
	upload(t, ha, "copy.txt", "text/plain", content)

	it, _, err := a.st.CreateCollectItem(store.CollectItemInput{Kind: "file", FileSHA256: sha, Meta: map[string]any{"origin_device": "A"}})
	if err != nil {
		t.Fatal(err)
	}
	// Serve with Range + sandbox CSP; text/html never served as html.
	req := httptest.NewRequest(http.MethodGet, "/collect/blobs/"+sha, nil)
	req.Header.Set("Range", "bytes=0-4")
	rec := httptest.NewRecorder()
	ha.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "hello" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("range serve: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}

	// Without file sync, B only has metadata: serving fails with metadata_only.
	_ = b.st.SyncUpsertCollectItem(it.ID, store.CollectItemSync{Kind: "file", Title: it.Title, Meta: map[string]any{"origin_device": "A"}, File: &store.CollectFileMeta{SHA256: sha, Name: "note.txt", MIME: "text/plain", Size: int64(len(content))}, CreatedAt: time.Now()})
	rec = httptest.NewRecorder()
	hb.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/collect/blobs/"+sha, nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "只在 A 上") {
		t.Fatalf("metadata-only: %d %s", rec.Code, rec.Body.String())
	}

	// A turns on file sync → upload sealed object.
	cfg := a.st.GetCollectLocalSettings()
	cfg.SyncFiles = true
	_, _ = a.st.SaveCollectLocalSettings(cfg)
	a.maintain(make(chan struct{}))
	sealed, err := be.Get(context.Background(), remoteBlobKey(sha))
	if err != nil {
		t.Fatalf("remote object: %v", err)
	}
	if bytes.Contains(sealed, content) || bytes.Contains(sealed, []byte("hello")) {
		t.Fatal("remote object must be encrypted")
	}
	if bl, _ := a.st.GetCollectBlob(sha); !bl.Remote {
		t.Fatal("blob should be marked remote")
	}

	// B pulls on demand and verifies the hash.
	rec = httptest.NewRecorder()
	hb.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/collect/blobs/"+sha, nil))
	if rec.Code != 200 || rec.Body.String() != string(content) {
		t.Fatalf("pull serve: %d %q", rec.Code, rec.Body.String())
	}
	if bl, _ := b.st.GetCollectBlob(sha); !bl.Local {
		t.Fatal("pulled blob should be local")
	}

	// Files over the size cap only sync metadata.
	big := bytes.Repeat([]byte("x"), 2<<20)
	bigSum := sha256.Sum256(big)
	bigSHA := hex.EncodeToString(bigSum[:])
	upload(t, ha, "big.bin", "application/octet-stream", big)
	_, _, _ = a.st.CreateCollectItem(store.CollectItemInput{Kind: "file", FileSHA256: bigSHA})
	cfg.SyncFileMaxMB = 1
	_, _ = a.st.SaveCollectLocalSettings(cfg)
	a.maintain(make(chan struct{}))
	if _, err := be.Head(context.Background(), remoteBlobKey(bigSHA)); err == nil {
		t.Fatal("file above the cap must not be uploaded")
	}

	// Tampered remote object is rejected.
	tamperSHA := strings.Repeat("e", 64)
	sealedOther, _ := syncer.Seal(key, remoteBlobKey(tamperSHA), []byte("not matching"))
	_ = be.Put(context.Background(), remoteBlobKey(tamperSHA), sealedOther, "")
	_ = b.st.SyncUpsertCollectItem("tamper-item-1", store.CollectItemSync{Kind: "file", File: &store.CollectFileMeta{SHA256: tamperSHA, Size: 12}, CreatedAt: time.Now()})
	if err := b.pull(context.Background(), tamperSHA); err == nil || !strings.Contains(err.Error(), "校验") {
		t.Fatalf("expected hash mismatch, got %v", err)
	}

	// Remote GC keeps referenced objects and recent orphans; deletes old orphans.
	orphanSHA := strings.Repeat("f", 64)
	be.PutAt(remoteBlobKey(orphanSHA), []byte("x"), time.Now().Add(-40*24*time.Hour))
	be.PutAt(remoteBlobKey(sha), sealed, time.Now().Add(-40*24*time.Hour))
	_ = a.st.ClearSyncOutboxUpTo(store.SyncModCollect, 1<<62)
	n := a.remoteGC(context.Background(), be, a.st.ReferencedCollectBlobs())
	if n != 1 {
		t.Fatalf("remote GC deleted %d objects, want 1", n)
	}
	if _, err := be.Head(context.Background(), remoteBlobKey(sha)); err != nil {
		t.Fatal("referenced blob must survive remote GC")
	}
	_ = io.Discard
}

func TestCreateDuplicateRules(t *testing.T) {
	_, h := newTestModule(t, nil)
	post := func(body string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/collect/items", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := post(`{"kind":"link","url":"https://www.example.com/a?utm_source=x"}`); c != http.StatusOK {
		t.Fatalf("first link: %d", c)
	}
	// Same page after normalization: duplicate unless allowed.
	if c := post(`{"kind":"link","url":"https://example.com/a","source":"manual"}`); c != http.StatusConflict {
		t.Fatalf("duplicate link should be 409, got %d", c)
	}
	if c := post(`{"kind":"link","url":"https://example.com/a","allow_dup":true}`); c != http.StatusOK {
		t.Fatalf("allow_dup: %d", c)
	}
	// Excerpts may quote the same page many times.
	for i := 0; i < 2; i++ {
		if c := post(`{"kind":"text","url":"https://example.com/a","content":"一段话"}`); c != http.StatusOK {
			t.Fatalf("excerpt %d: %d", i, c)
		}
	}
	// Only excerpts exist for another page: a link to it is not a duplicate.
	if c := post(`{"kind":"text","url":"https://example.com/b","content":"另一段"}`); c != http.StatusOK {
		t.Fatalf("excerpt b: %d", c)
	}
	if c := post(`{"kind":"link","url":"https://example.com/b"}`); c != http.StatusOK {
		t.Fatalf("link after excerpt should not be a duplicate, got %d", c)
	}
	// A shared file keeps its source link without being a duplicate of the link item.
	sha := strings.Repeat("a", 64)
	if c := post(`{"kind":"file","url":"https://example.com/b","file_sha256":"` + sha + `","source":"share"}`); c != http.StatusOK {
		t.Fatalf("file with link: %d", c)
	}
}

func TestFromRSSExcerptHTTP(t *testing.T) {
	m, h := newTestModule(t, nil)
	f, err := m.st.CreateRSSFeed(store.RSSFeed{URL: "https://example.com/rss.xml", Title: "Tech"})
	if err != nil {
		t.Fatal(err)
	}
	added, err := m.st.UpsertRSSArticles(f.ID, []store.RSSArticle{
		{GUID: "g-1", URL: "https://example.com/post-1", Title: "Post 1"},
	})
	if err != nil || len(added) != 1 {
		t.Fatalf("upsert: %v %d", err, len(added))
	}
	aid := added[0].ID

	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, req)
		return rec
	}

	// Empty content -> 400; missing article -> 404.
	if rec := do(http.MethodPost, "/collect/from-rss/"+aid+"/excerpt", `{"content":"   "}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("blank excerpt: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/collect/from-rss/no-such-article/excerpt", `{"content":"hello"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("missing article: %d %s", rec.Code, rec.Body.String())
	}

	// Create two excerpts from the same article.
	var ids []string
	for _, txt := range []string{"第一句好词", "第二句摘抄"} {
		rec := do(http.MethodPost, "/collect/from-rss/"+aid+"/excerpt", `{"content":"`+txt+`"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("excerpt %q: %d %s", txt, rec.Code, rec.Body.String())
		}
		var out struct {
			Item    store.CollectItem `json:"item"`
			Existed bool              `json:"existed"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Existed || out.Item.Kind != "text" || out.Item.Content != txt {
			t.Fatalf("bad response: %+v err=%v", out, err)
		}
		ids = append(ids, out.Item.ID)
	}
	if ids[0] == ids[1] {
		t.Fatalf("expected distinct excerpt IDs, got %s", ids[0])
	}

	// Excerpt resolves back to local article.
	rec := do(http.MethodGet, "/collect/items/"+ids[0]+"/rss-article", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), aid) {
		t.Fatalf("rss-article: %d %s", rec.Code, rec.Body.String())
	}

	// Lookup RSS must NOT treat excerpts as whole-article collection.
	rec = do(http.MethodPost, "/collect/lookup/rss", `{"article_ids":["`+aid+`"]}`)
	var lookup struct {
		Found map[string]string `json:"found"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &lookup)
	if len(lookup.Found) != 0 {
		t.Fatalf("expected uncollected before from-rss, got %+v", lookup.Found)
	}

	// Whole-article collect works afterwards and is returned by lookup.
	rec = do(http.MethodPost, "/collect/from-rss/"+aid, `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("from-rss: %d %s", rec.Code, rec.Body.String())
	}
	var artResp struct {
		Item    store.CollectItem `json:"item"`
		Existed bool              `json:"existed"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &artResp)
	if artResp.Existed || artResp.Item.ID == ids[0] || artResp.Item.ID == ids[1] {
		t.Fatalf("whole article collect collided: %+v", artResp)
	}
	rec = do(http.MethodPost, "/collect/lookup/rss", `{"article_ids":["`+aid+`"]}`)
	lookup.Found = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &lookup)
	if lookup.Found[aid] != artResp.Item.ID {
		t.Fatalf("lookup after from-rss: %+v want %s", lookup.Found, artResp.Item.ID)
	}
}

// fakePages records how snapshots were produced.
type fakePages struct{ fetched, fromHTML int }

func (f *fakePages) ExtractPage(context.Context, string) (string, error) {
	f.fetched++
	return "<p>downloaded</p>", nil
}
func (f *fakePages) ExtractHTML(h, _ string) (string, error) {
	f.fromHTML++
	return "<p>captured:" + h + "</p>", nil
}
func (f *fakePages) ClientFor(context.Context, string) *http.Client { return http.DefaultClient }
func (f *fakePages) HTMLToMarkdown(h, _ string) string              { return "md:" + h }
func (f *fakePages) SanitizeHTML(h, _ string) string                { return h }

// The browser extension sends the page it sees: snapshots use it instead of downloading the URL.
func TestSnapshotFromCapturedHTML(t *testing.T) {
	m, h := newTestModule(t, nil)
	pages := &fakePages{}
	m.Pages = pages
	call := func(method, path, body string) map[string]any {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	out := call(http.MethodPost, "/collect/items", `{"kind":"link","url":"https://example.com/private","source":"extension","snapshot":true,"page_html":"<html>secret</html>"}`)
	id := out["item"].(map[string]any)["id"].(string)
	if pages.fromHTML != 1 || pages.fetched != 0 {
		t.Fatalf("create: fromHTML=%d fetched=%d", pages.fromHTML, pages.fetched)
	}
	if body, err := m.st.GetCollectSnapshot(id); err != nil || !strings.Contains(body, "captured:<html>secret</html>") {
		t.Fatalf("snapshot = %q, %v", body, err)
	}
	call(http.MethodPost, "/collect/items/"+id+"/snapshot", `{"page_html":"<html>v2</html>"}`)
	if pages.fromHTML != 2 || pages.fetched != 0 {
		t.Fatalf("re-snapshot: fromHTML=%d fetched=%d", pages.fromHTML, pages.fetched)
	}
}

// A tiny valid PNG (1×1).
var pngPixel, _ = hex.DecodeString("89504e470d0a1a0a0000000d4948445200000001000000010806000000" +
	"1f15c4890000000d49444154789c6360000002000100e221bc330000000049454e44ae426082")

func TestSnapshotImagesLocalized(t *testing.T) {
	m, h := newTestModule(t, nil)
	m.Pages = &fakePages{}
	const page = "https://blog.example.com/post"
	var referers []string
	img := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		referers = append(referers, r.Header.Get("Referer"))
		switch r.URL.Path {
		case "/a.png", "/b.png":
			if r.Header.Get("Referer") != page {
				http.Error(w, "hotlink", http.StatusForbidden) // hotlink protection
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngPixel)
		case "/x.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer img.Close()
	snap := `<p>正文</p><picture><source srcset="` + img.URL + `/b.png 2x"><img src="` + img.URL + `/b.png" srcset="` + img.URL + `/b.png 2x"></picture>` +
		`<img src="` + img.URL + `/a.png"><img src="` + img.URL + `/a.png"><img src="` + img.URL + `/x.svg"><img src="` + img.URL + `/gone.png">`
	out, n, err := m.LocalizeImages(context.Background(), snap, page)
	if err != nil || n != 2 {
		t.Fatalf("localized %d, err %v\n%s", n, err, out)
	}
	sum := sha256.Sum256(pngPixel)
	sha := hex.EncodeToString(sum[:])
	if strings.Count(out, "/api/collect/blobs/"+sha) != 3 || !strings.Contains(out, `data-orig-src="`+img.URL+`/a.png"`) {
		t.Fatalf("images not rewritten:\n%s", out)
	}
	if strings.Contains(out, "srcset") || strings.Contains(out, "<source") {
		t.Fatalf("remote candidates left:\n%s", out)
	}
	if !strings.Contains(out, `src="`+img.URL+`/x.svg"`) || !strings.Contains(out, `src="`+img.URL+`/gone.png"`) {
		t.Fatalf("failed images must keep their original address:\n%s", out)
	}

	// The snapshot references keep the blob alive and are visible to GC.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/collect/items", strings.NewReader(`{"kind":"link","url":"`+page+`"}`)))
	var created struct {
		Item store.CollectItem `json:"item"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if err := m.st.SaveCollectSnapshot(created.Item.ID, out); err != nil {
		t.Fatal(err)
	}
	if !m.st.ReferencedCollectBlobs()[sha] {
		t.Fatal("snapshot image not counted as a reference")
	}

	// Viewing on a device without the file (and no file sync) falls back to the original address.
	_ = os.Remove(m.blobPath(sha))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/collect/items/"+created.Item.ID+"/snapshot", nil))
	var view struct {
		HTML string `json:"html"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &view)
	if strings.Contains(view.HTML, "/api/collect/blobs/") || !strings.Contains(view.HTML, `src="`+img.URL+`/a.png"`) {
		t.Fatalf("missing local image should fall back:\n%s", view.HTML)
	}

	// Removing the snapshot drops the reference; a note using the image keeps it.
	_ = m.st.SaveCollectSnapshot(created.Item.ID, "<p>无图</p>")
	if m.st.ReferencedCollectBlobs()[sha] {
		t.Fatal("stale snapshot reference")
	}
	if _, err := m.st.CreateNote(store.Note{Title: "转来的", Content: "![](/api/collect/blobs/" + sha + ")"}); err != nil {
		t.Fatal(err)
	}
	if !m.st.ReferencedCollectBlobs()[sha] {
		t.Fatal("image used by a note must stay referenced")
	}
}

// Formatted selections are stored as Markdown with meta.format.
func TestFormattedExcerpt(t *testing.T) {
	m, h := newTestModule(t, nil)
	m.Pages = &fakePages{}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/collect/items", strings.NewReader(
		`{"kind":"text","url":"https://e.com/p","content":"plain","content_html":"<b>bold</b>","source":"extension"}`)))
	var out struct {
		Item store.CollectItem `json:"item"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Item.Content != "md:<b>bold</b>" || out.Item.Meta["format"] != "markdown" {
		t.Fatalf("excerpt = %q meta=%v", out.Item.Content, out.Item.Meta)
	}
}
