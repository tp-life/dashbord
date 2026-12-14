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

func TestNotesImageStoreAssetSource(t *testing.T) {
	_, st, h := newTestModule(t)

	var uploadedPath string
	s3srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			uploadedPath = r.URL.Path
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer s3srv.Close()

	src, err := st.CreateAssetSource(store.AssetSource{
		Name:            "公共图床桶",
		Kind:            store.AssetSourceS3,
		Endpoint:        s3srv.URL,
		Region:          "auto",
		Bucket:          "blog-img",
		AccessKey:       "AK",
		SecretKey:       "SK",
		PathStyle:       true,
		PublicBase:      "https://cdn.example.com",
		AllowedPrefixes: []string{"notes/"},
		UploadPrefix:    "notes/{yyyy}/",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Save notes settings pointing to this asset_source.
	payload := `{"theme":"default","code_theme":"github","width":"normal","image_store":{"type":"asset_source","asset_source_id":"` + src.ID + `","prefix":"notes/{yyyy}/"}}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/notes/settings", strings.NewReader(payload)))
	if rec.Code != http.StatusOK {
		t.Fatalf("save asset_source image_store: %d %s", rec.Code, rec.Body.String())
	}

	// Upload a PNG via notes image endpoint; must upload to OSS AND register in assets with origin="notes".
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "shot.png")
	_, _ = fw.Write(probePNG)
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/notes/assets", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload via asset_source failed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "https://cdn.example.com/notes/") || uploadedPath == "" {
		t.Fatalf("expected CDN URL & S3 PUT, body=%s uploadedPath=%q", rec.Body.String(), uploadedPath)
	}

	list, total, err := st.ListAssets(store.AssetQuery{SourceID: src.ID, Limit: 10})
	if err != nil || total != 1 || list[0].Origin != "notes" || list[0].Width != 1 || list[0].Height != 1 {
		t.Fatalf("expected asset registered with origin=notes and 1x1 dims, got total=%d list=%+v err=%v", total, list, err)
	}

	// Weak reference tolerance (AGENTS.md 1.2-3): deleting the asset source must not block later typography edits.
	if err := st.DeleteAssetSource(src.ID, false); err != nil {
		t.Fatal(err)
	}
	payload2 := `{"theme":"serif","code_theme":"github","width":"wide","image_store":{"type":"asset_source","asset_source_id":"` + src.ID + `","prefix":"notes/{yyyy}/"}}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/notes/settings", strings.NewReader(payload2)))
	if rec.Code != http.StatusOK {
		t.Fatalf("updating typography with dangling weak asset_source_id must succeed, got %d %s", rec.Code, rec.Body.String())
	}
}

func uploadFile(t *testing.T, h http.Handler, filename, contentType, kind string, data []byte) (int, UploadedAttachment) {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	partHeader := make(map[string][]string)
	partHeader["Content-Disposition"] = []string{`form-data; name="file"; filename="` + filename + `"`}
	if contentType != "" {
		partHeader["Content-Type"] = []string{contentType}
	}
	fw, err := w.CreatePart(partHeader)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(data)
	if filename != "" {
		_ = w.WriteField("filename", filename)
	}
	if kind != "" {
		_ = w.WriteField("kind", kind)
	}
	_ = w.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/notes/files", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out UploadedAttachment
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestUploadVoiceAndFileAttachments(t *testing.T) {
	m, st, h := newTestModule(t)

	// 1. Upload browser voice recording (audio/webm)
	voiceBytes := []byte("OggS-fake-voice-payload-0123456789")
	code, voice := uploadFile(t, h, "语音 2026-12-14.webm", "audio/webm;codecs=opus", "audio", voiceBytes)
	if code != http.StatusOK || voice.Kind != "audio" || !strings.HasPrefix(voice.URL, localAssetPrefix) || !strings.HasSuffix(voice.URL, ".webm") {
		t.Fatalf("voice upload failed: %d %+v", code, voice)
	}

	// 2. Safari MediaRecorder audio/mp4 should normalize extension to .m4a so handleAsset serves audio/mp4
	safariCode, safariVoice := uploadFile(t, h, "voice.mp4", "audio/mp4", "audio", []byte("ftypM4A-safari-voice"))
	if safariCode != http.StatusOK || safariVoice.Kind != "audio" || !strings.HasSuffix(safariVoice.URL, ".m4a") {
		t.Fatalf("safari audio upload failed: %d %+v", safariCode, safariVoice)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, safariVoice.URL, nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/mp4" {
		t.Fatalf("expected audio/mp4 for .m4a voice, got %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// 3. Range request on audio asset (essential for browser audio seeking)
	rangeReq := httptest.NewRequest(http.MethodGet, voice.URL, nil)
	rangeReq.Header.Set("Range", "bytes=0-9")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, rangeReq)
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 10 {
		t.Fatalf("expected 206 Partial Content (10 bytes), got %d (%d bytes)", rec.Code, rec.Body.Len())
	}

	// 4. Upload a PDF document and test download=1&filename=...
	pdfBytes := []byte("%PDF-1.4\n%test-pdf-content")
	code, pdf := uploadFile(t, h, "架构设计.pdf", "application/pdf", "file", pdfBytes)
	if code != http.StatusOK || pdf.Kind != "file" || pdf.Size != int64(len(pdfBytes)) || !strings.HasSuffix(pdf.URL, ".pdf") {
		t.Fatalf("pdf upload failed: %d %+v", code, pdf)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, pdf.URL+"?download=1&filename=report.pdf", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") || !strings.Contains(rec.Header().Get("Content-Disposition"), "report.pdf") {
		t.Fatalf("expected attachment download disposition, got %d %q", rec.Code, rec.Header().Get("Content-Disposition"))
	}

	// 5. Unsafe HTML attachment must be sandboxed and forced to download as application/octet-stream
	code, htmlAtt := uploadFile(t, h, "evil.html", "text/html", "file", []byte("<html><script>alert(1)</script></html>"))
	if code != http.StatusOK || htmlAtt.Kind != "file" {
		t.Fatalf("html upload failed: %d %+v", code, htmlAtt)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, htmlAtt.URL, nil))
	if rec.Code != http.StatusOK ||
		rec.Header().Get("Content-Type") != "application/octet-stream" ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("unsafe html must be sandboxed attachment, got ct=%q cd=%q csp=%q",
			rec.Header().Get("Content-Type"), rec.Header().Get("Content-Disposition"), rec.Header().Get("Content-Security-Policy"))
	}

	// 6. Publishing a note containing audio & file blocks must ship both assets into assets/ and render HTML cleanly
	host, _ := st.CreateHost(store.HostInput{Name: "h", Host: "10.0.0.1", Port: 22, Username: "u", AuthType: "password", Password: "p"})
	files := map[string]string{}
	mu := &sync.Mutex{}
	m.dial = func(ctx context.Context, h *store.Host) (remoteWriter, error) {
		return fakeWriter{mu: mu, files: files}, nil
	}
	md := `<div data-audio="` + voice.URL + `" data-name="周会录音" data-size="34" data-duration="12"></div>` + "\n\n" +
		`<div data-file="` + pdf.URL + `" data-name="架构设计.pdf" data-size="25" data-mime="application/pdf"></div>` + "\n"
	n, _ := st.CreateNote(store.Note{Title: "语音与附件", Content: md})
	st.AddNoteTarget(store.NotePublishTarget{NoteID: n.ID, HostID: host.ID, RemotePath: "~/site/", Format: "html"})
	res, err := m.Publish(context.Background(), n.ID, nil)
	if err != nil || !res[0].OK {
		t.Fatalf("publish with attachments failed: %v %+v", err, res)
	}
	voiceName := strings.TrimPrefix(voice.URL, localAssetPrefix)
	pdfName := strings.TrimPrefix(pdf.URL, localAssetPrefix)
	if files["~/site/assets/"+voiceName] != string(voiceBytes) || files["~/site/assets/"+pdfName] != string(pdfBytes) {
		t.Fatalf("expected voice & pdf uploaded to assets/, got keys=%v", keys(files))
	}
	page := files["~/site/语音与附件.html"]
	for _, want := range []string{
		`class="note-audio"`,
		`<audio controls preload="metadata" src="assets/` + voiceName + `"></audio>`,
		`周会录音`,
		`00:12`,
		`class="note-file"`,
		`href="assets/` + pdfName + `"`,
		`架构设计.pdf`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("published html missing %q:\n%s", want, page)
		}
	}
}
