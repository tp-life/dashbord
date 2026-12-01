package notes

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dashbord/internal/crypto"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func newTestModule(t *testing.T) (*Module, *store.Store, http.Handler) {
	dir := t.TempDir()
	cipher, _ := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	st, err := store.Open(filepath.Join(dir, "db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	m := New(st, filepath.Join(dir, "assets"))
	r := chi.NewRouter()
	r.Route("/api", m.Mount)
	return m, st, r
}

func upload(t *testing.T, h http.Handler, data []byte) (int, map[string]string) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	fw, _ := w.CreateFormFile("file", "x")
	fw.Write(data)
	w.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/notes/assets", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]string
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestLocalUploadServeAndPublishAssets(t *testing.T) {
	m, st, h := newTestModule(t)
	code, out := upload(t, h, probePNG)
	if code != 200 || !strings.HasPrefix(out["url"], localAssetPrefix) {
		t.Fatalf("upload: %d %v", code, out)
	}
	if code, _ := upload(t, h, []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)); code != 400 {
		t.Fatalf("svg must be refused, got %d", code)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, out["url"], nil))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" || !bytes.Equal(rec.Body.Bytes(), probePNG) {
		t.Fatalf("serve: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/notes/assets/..%2f..%2fdb", nil))
	if rec.Code != 404 {
		t.Fatalf("traversal must 404, got %d", rec.Code)
	}

	host, _ := st.CreateHost(store.HostInput{Name: "h", Host: "10.0.0.1", Port: 22, Username: "u", AuthType: "password", Password: "p"})
	files := map[string]string{}
	mu := &sync.Mutex{}
	m.dial = func(ctx context.Context, h *store.Host) (remoteWriter, error) {
		return fakeWriter{mu: mu, files: files}, nil
	}
	n, _ := st.CreateNote(store.Note{Title: "图", Content: "![a](" + out["url"] + ")\n\n```go\nfunc main() {}\n```\n"})
	st.AddNoteTarget(store.NotePublishTarget{NoteID: n.ID, HostID: host.ID, RemotePath: "~/site/", Format: "html"})
	st.AddNoteTarget(store.NotePublishTarget{NoteID: n.ID, HostID: host.ID, RemotePath: "/srv/n/x.md", Format: "md"})
	res, err := m.Publish(context.Background(), n.ID, nil)
	if err != nil || !res[0].OK || !res[1].OK {
		t.Fatalf("%v %+v", err, res)
	}
	name := strings.TrimPrefix(out["url"], localAssetPrefix)
	if files["~/site/assets/"+name] != string(probePNG) || files["/srv/n/assets/"+name] != string(probePNG) {
		t.Fatalf("assets not uploaded next to the note: %v", keys(files))
	}
	if !strings.Contains(files["/srv/n/x.md"], "](assets/"+name+")") {
		t.Fatalf("md link not rewritten: %s", files["/srv/n/x.md"])
	}
	page := files["~/site/图.html"]
	if !strings.Contains(page, `src="assets/`+name) || !strings.Contains(page, `style="color:`) || strings.Contains(page, "ZgotmplZ") {
		t.Fatalf("html: images relative, code highlighted, css intact:\n%s", page)
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestSettingsKeepSecret(t *testing.T) {
	_, st, h := newTestModule(t)
	put := func(body string) (int, string) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/notes/settings", strings.NewReader(body)))
		return rec.Code, rec.Body.String()
	}
	code, body := put(`{"theme":"paper","code_theme":"nord","width":"wide","image_store":{"type":"s3","provider":"cos","endpoint":"cos.ap-shanghai.myqcloud.com","region":"ap-shanghai","bucket":"b-1","access_key":"AK","secret_key":"SECRET"}}`)
	if code != 200 || strings.Contains(body, "SECRET") || !strings.Contains(body, `"has_secret":true`) {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := put(`{"theme":"paper","code_theme":"nord","image_store":{"type":"s3","endpoint":"cos.ap-shanghai.myqcloud.com","bucket":"b-1","access_key":"AK"}}`); code != 200 {
		t.Fatal(code)
	}
	ns, _ := st.GetNotesSettings()
	if ns.ImageStore.SecretKey != "SECRET" {
		t.Fatal("empty secret in the form must keep the saved one")
	}
	if code, _ := put(`{"theme":"nope","code_theme":"nord","image_store":{"type":"local"}}`); code != 400 {
		t.Fatal("unknown theme must fail")
	}
}

func TestExpandPrefix(t *testing.T) {
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	for in, want := range map[string]string{"notes/{yyyy}/{mm}/": "notes/2026/12/", "": "", "/../a b/": "ab/", "{yyyy}{mm}{dd}": "20261203/"} {
		if got := expandPrefix(in, now); got != want {
			t.Errorf("%q -> %q want %q", in, got, want)
		}
	}
}
