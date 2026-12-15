package books

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/internal/crypto"
	"dashbord/internal/store"
	"dashbord/internal/syncer"

	"github.com/go-chi/chi/v5"
)

type fakeChannel struct {
	be  syncer.Backend
	key []byte
}

func (f fakeChannel) ModuleBlobChannel(context.Context, string) (syncer.Backend, []byte, error) {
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

// makeEPUB builds a minimal valid EPUB container.
func makeEPUB(t *testing.T, title, author string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	_, _ = io.WriteString(w, "application/epub+zip")
	w, _ = zw.Create("META-INF/container.xml")
	_, _ = io.WriteString(w, `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
	w, _ = zw.Create("OEBPS/content.opf")
	_, _ = io.WriteString(w, `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>`+title+`</dc:title><dc:creator>`+author+`</dc:creator><dc:language>zh</dc:language></metadata></package>`)
	_ = zw.Close()
	return buf.Bytes()
}

func uploadFiles(t *testing.T, h http.Handler, files map[string][]byte) []map[string]any {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for name, body := range files {
		pw, _ := mw.CreateFormFile("file", name)
		_, _ = pw.Write(body)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/books/import", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Results []map[string]any `json:"results"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out.Results
}

func do(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestImportAnnotateExport(t *testing.T) {
	m, h := newTestModule(t, nil)
	epub := makeEPUB(t, "沙丘", "弗兰克·赫伯特")
	res := uploadFiles(t, h, map[string][]byte{"dune.epub": epub, "notes.txt": []byte("hello")})
	var bookID string
	for _, r := range res {
		switch r["name"] {
		case "dune.epub":
			b := r["book"].(map[string]any)
			if b["title"] != "沙丘" || b["author"] != "弗兰克·赫伯特" || b["format"] != "epub" || b["file_state"] != "local" {
				t.Fatalf("epub meta not read: %+v", b)
			}
			bookID = b["id"].(string)
		case "notes.txt":
			if r["error"] == nil {
				t.Fatalf("non-book file should be rejected: %+v", r)
			}
		}
	}
	// Same bytes again (any name) → the same book, not a duplicate.
	again := uploadFiles(t, h, map[string][]byte{"copy.epub": epub})
	if again[0]["created"] != false || again[0]["book"].(map[string]any)["id"] != bookID {
		t.Fatalf("duplicate import created a new book: %+v", again)
	}
	// The file is served with a sandbox CSP.
	rec := do(t, h, http.MethodGet, "/books/"+bookID+"/file", "")
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), epub) || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("file: %d csp=%q", rec.Code, rec.Header().Get("Content-Security-Policy"))
	}

	// Annotations: highlight with note, underline, bookmark; invalid color falls back to yellow.
	for _, body := range []string{
		`{"color":"green","style":"underline","locator":"epubcfi(/6/4!/4/2,/1:0,/1:10)","pos":0.1,"exact":"我绝不能恐惧","note":"恐惧是思维杀手","chapter":"第一章"}`,
		`{"color":"nope","locator":"epubcfi(/6/8!/4/2,/1:0,/1:5)","pos":0.3,"exact":"香料必须流动","chapter":"第二章"}`,
		`{"kind":"bookmark","locator":"epubcfi(/6/8!/4/2)","pos":0.3,"chapter":"第二章"}`,
	} {
		if rec := do(t, h, http.MethodPost, "/books/"+bookID+"/annotations", body); rec.Code != 200 {
			t.Fatalf("annotate: %d %s", rec.Code, rec.Body.String())
		}
	}
	rec = do(t, h, http.MethodGet, "/books/"+bookID+"/annotations", "")
	var anns struct {
		Annotations []store.BookAnnotation `json:"annotations"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &anns)
	if len(anns.Annotations) != 3 || anns.Annotations[1].Color != "yellow" {
		t.Fatalf("annotations: %+v", anns.Annotations)
	}
	if rec := do(t, h, http.MethodPatch, "/books/annotations/"+anns.Annotations[1].ID, `{"color":"red","note":"关键句"}`); rec.Code != 200 {
		t.Fatalf("patch annotation: %d %s", rec.Code, rec.Body.String())
	}

	// Progress moves 想读 → 在读 and is reported per device.
	if rec := do(t, h, http.MethodPut, "/books/"+bookID+"/progress", `{"locator":"epubcfi(/6/8!/4/2)","percent":0.31,"chapter":"第二章"}`); rec.Code != 200 {
		t.Fatalf("progress: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, h, http.MethodPost, "/books/"+bookID+"/reading", `{"date":"2026-12-15","seconds":120,"pages":3}`); rec.Code != 204 {
		t.Fatalf("reading: %d %s", rec.Code, rec.Body.String())
	}
	b, _ := m.st.GetBook(bookID)
	if b.Status != store.BookStatusReading || len(b.Progress) != 1 || b.Progress[0].Percent != 0.31 {
		t.Fatalf("progress not saved: %+v", b)
	}
	rec = do(t, h, http.MethodGet, "/books/stats?today=2026-12-15&days=7", "")
	if !strings.Contains(rec.Body.String(), `"today_seconds":120`) || !strings.Contains(rec.Body.String(), `"streak":1`) {
		t.Fatalf("stats: %s", rec.Body.String())
	}

	// Markdown export groups by chapter, keeps notes, lists bookmarks, filters by color.
	rec = do(t, h, http.MethodGet, "/books/"+bookID+"/export.md", "")
	md := rec.Body.String()
	for _, want := range []string{"# 《沙丘》读书笔记", "## 第一章", "> 我绝不能恐惧", "恐惧是思维杀手", "🔴", "关键句", "## 书签"} {
		if !strings.Contains(md, want) {
			t.Fatalf("export missing %q:\n%s", want, md)
		}
	}
	rec = do(t, h, http.MethodGet, "/books/"+bookID+"/export.md?colors=red", "")
	if strings.Contains(rec.Body.String(), "我绝不能恐惧") || !strings.Contains(rec.Body.String(), "香料必须流动") {
		t.Fatalf("color filter: %s", rec.Body.String())
	}

	// Deleting the book removes annotations; the local copy goes after the orphan TTL.
	if rec := do(t, h, http.MethodDelete, "/books/"+bookID, ""); rec.Code != 204 {
		t.Fatalf("delete: %d", rec.Code)
	}
	if list, _ := m.st.ListBookAnnotations(bookID); len(list) != 0 {
		t.Fatalf("annotations left after delete: %+v", list)
	}
}

func TestFileChannelUploadAndManualDownload(t *testing.T) {
	be := syncer.NewMemoryBackend()
	key := bytes.Repeat([]byte{7}, 32)
	ch := fakeChannel{be: be, key: key}
	a, ha := newTestModule(t, ch)
	pdf := []byte("%PDF-1.4\n1 0 obj << /Type /Pages /Count 12 >> endobj\n2 0 obj << /Title (Attention Is All You Need) >> endobj\n%%EOF")
	res := uploadFiles(t, ha, map[string][]byte{"paper.pdf": pdf})
	book := res[0]["book"].(map[string]any)
	if book["pages"].(float64) != 12 || book["title"] != "Attention Is All You Need" {
		t.Fatalf("pdf meta: %+v", book)
	}
	sha := book["file_sha256"].(string)

	a.maintain(make(chan struct{}))
	obj, err := be.Get(context.Background(), remoteKey(sha))
	if err != nil {
		t.Fatalf("not uploaded: %v", err)
	}
	if bytes.Contains(obj, []byte("Attention")) {
		t.Fatal("remote object is not encrypted")
	}

	// Device B learns the book through sync (metadata only) and sees it as downloadable — but the
	// worker never downloads it by itself.
	b, hb := newTestModule(t, ch)
	p, _ := a.st.GetBookForSync(book["id"].(string))
	if err := b.st.SyncUpsertBook(book["id"].(string), *p); err != nil {
		t.Fatal(err)
	}
	b.maintain(make(chan struct{}))
	got, _ := b.st.GetBook(book["id"].(string))
	if st := b.fileState(got); st != "remote" {
		t.Fatalf("B file state = %s, want remote", st)
	}
	if _, ok := b.localPath(sha); ok {
		t.Fatal("worker downloaded a book file automatically")
	}
	rec := do(t, hb, http.MethodGet, "/books/"+got.ID+"/file", "")
	if rec.Code != 404 {
		t.Fatalf("file before download: %d", rec.Code)
	}
	rec = do(t, hb, http.MethodPost, "/books/"+got.ID+"/download", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"file_state":"local"`) {
		t.Fatalf("download: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, hb, http.MethodGet, "/books/"+got.ID+"/file", "")
	if !bytes.Equal(rec.Body.Bytes(), pdf) {
		t.Fatal("downloaded content differs")
	}
	// Overview lists it as local + uploaded.
	rec = do(t, hb, http.MethodGet, "/books/files", "")
	if !strings.Contains(rec.Body.String(), `"local":1`) || !strings.Contains(rec.Body.String(), `"uploaded":1`) {
		t.Fatalf("overview: %s", rec.Body.String())
	}
}

func TestWatchDirIndexesInPlace(t *testing.T) {
	m, _ := newTestModule(t, nil)
	lib := t.TempDir()
	p := filepath.Join(lib, "sub", "book.epub")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, makeEPUB(t, "三体", "刘慈欣"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(lib, "readme.txt"), []byte("x"), 0o644)
	if _, err := m.st.SaveBooksLocalSettings(store.BooksLocalSettings{WatchDir: lib}); err != nil {
		t.Fatal(err)
	}
	if n := m.scanWatchDir(context.Background()); n != 1 {
		t.Fatalf("added %d, want 1", n)
	}
	if n := m.scanWatchDir(context.Background()); n != 0 {
		t.Fatalf("rescan added %d", n)
	}
	books, _ := m.st.ListBooks(store.BookFilter{})
	if len(books) != 1 || books[0].Title != "三体" {
		t.Fatalf("books: %+v", books)
	}
	// Indexed in place: no managed copy.
	if isRegular(m.storedPath(books[0].FileSHA256)) {
		t.Fatal("watched file was copied into the store")
	}
	if lp, ok := m.localPath(books[0].FileSHA256); !ok || lp != p {
		t.Fatalf("local path = %q %v", lp, ok)
	}
	// File removed from the folder: book stays, the path is forgotten.
	_ = os.Remove(p)
	m.scanWatchDir(context.Background())
	if _, ok := m.localPath(books[0].FileSHA256); ok {
		t.Fatal("removed file still reported local")
	}
	if _, err := m.st.GetBook(books[0].ID); err != nil {
		t.Fatal("book removed with its file")
	}
}
