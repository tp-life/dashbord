package assets

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

func TestMultipartUploadLocalSourceWithMissingPartRetryAndValidation(t *testing.T) {
	wb, st := openTestAssetsStore(t)
	mod := New(wb, t.TempDir())
	vol := t.TempDir()
	src, err := st.CreateAssetSource(AssetSource{
		Name:          "本地大文件盘",
		Kind:          AssetSourceLocal,
		LocalRootPath: vol,
		UploadPrefix:  "videos/",
	})
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	mod.Mount(r)

	p1 := bytes.Repeat([]byte("A"), 1024)
	p2 := bytes.Repeat([]byte("B"), 2048)
	p3 := bytes.Repeat([]byte("C"), 512)
	full := append(append(append([]byte{}, p1...), p2...), p3...)
	wantSum := sha256.Sum256(full)
	wantSHA := hex.EncodeToString(wantSum[:])

	// 1. Init local multipart session
	initBody, _ := json.Marshal(map[string]any{
		"source_id":    src.ID,
		"filename":     "big-clip.mp4",
		"content_type": "video/mp4",
		"size_bytes":   len(full),
	})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/assets/uploads/multipart/init", bytes.NewReader(initBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("init local multipart failed: %d %s", rec.Code, rec.Body.String())
	}
	var initRes struct {
		UploadID  string `json:"upload_id"`
		ObjectKey string `json:"object_key"`
		PartSize  int64  `json:"part_size"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &initRes)
	if initRes.UploadID == "" || initRes.PartSize <= 0 {
		t.Fatalf("unexpected init res: %+v", initRes)
	}

	// 2. Upload part 1 and part 3 (skipping part 2)
	for num, data := range map[int][]byte{1: p1, 3: p3} {
		rec = httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/assets/uploads/multipart/"+initRes.UploadID+"/part/"+string(rune('0'+num)), bytes.NewReader(data))
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("upload part %d: %d %s", num, rec.Code, rec.Body.String())
		}
	}

	// 3. Complete must reject missing part 2 AND keep session alive!
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/assets/uploads/multipart/"+initRes.UploadID+"/complete", nil))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "缺少第 2 片") {
		t.Fatalf("expected missing part 2 error, got %d %s", rec.Code, rec.Body.String())
	}

	// 4. Upload wrong-sized part 2 first: complete must reject size mismatch AND keep session alive!
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/assets/uploads/multipart/"+initRes.UploadID+"/part/2", bytes.NewReader([]byte("short"))))
	if rec.Code != http.StatusOK {
		t.Fatalf("upload short part 2: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/assets/uploads/multipart/"+initRes.UploadID+"/complete", nil))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "大小") {
		t.Fatalf("expected size mismatch error, got %d %s", rec.Code, rec.Body.String())
	}

	// 5. Re-upload correct part 2 (retry overwrite) and complete!
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/assets/uploads/multipart/"+initRes.UploadID+"/part/2", bytes.NewReader(p2)))
	if rec.Code != http.StatusOK {
		t.Fatalf("retry part 2: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/assets/uploads/multipart/"+initRes.UploadID+"/complete", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("complete local multipart failed: %d %s", rec.Code, rec.Body.String())
	}
	var view AssetView
	_ = json.Unmarshal(rec.Body.Bytes(), &view)
	if view.SHA256 != wantSHA || view.SizeBytes != int64(len(full)) {
		t.Fatalf("unexpected completed asset: sha=%q want=%q size=%d", view.SHA256, wantSHA, view.SizeBytes)
	}
	diskBytes, err := os.ReadFile(filepath.Join(vol, filepath.FromSlash(view.ObjectKey)))
	if err != nil || !bytes.Equal(diskBytes, full) {
		t.Fatalf("merged disk file mismatch: err=%v len=%d", err, len(diskBytes))
	}
	// Staging dir must be cleaned up.
	if _, err := os.Stat(filepath.Join(mod.multipartUploadRoot(), initRes.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("staging dir should be removed after complete")
	}
}

func TestMultipartSessionCleanupAfter24Hours(t *testing.T) {
	wb, st := openTestAssetsStore(t)
	mod := New(wb, t.TempDir())
	vol := t.TempDir()
	localSrc, _ := st.CreateAssetSource(AssetSource{Name: "盘", Kind: AssetSourceLocal, LocalRootPath: vol})

	var aborted atomic.Int32
	s3srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.Contains(r.URL.RawQuery, "uploads") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<InitiateMultipartUploadResult><UploadId>u-123</UploadId></InitiateMultipartUploadResult>`))
			return
		}
		if r.Method == http.MethodDelete && strings.Contains(r.URL.RawQuery, "uploadId=u-123") {
			aborted.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer s3srv.Close()
	s3Src, _ := st.CreateAssetSource(AssetSource{
		Name: "桶", Kind: AssetSourceS3, Endpoint: s3srv.URL, Region: "auto", Bucket: "b",
		AccessKey: "ak", SecretKey: "sk", PathStyle: true,
	})

	r := chi.NewRouter()
	mod.Mount(r)

	// Start both a local and an S3 multipart session
	for _, sid := range []string{localSrc.ID, s3Src.ID} {
		body, _ := json.Marshal(map[string]any{"source_id": sid, "filename": "f.bin", "size_bytes": 100})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/assets/uploads/multipart/init", bytes.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("init %s: %d %s", sid, rec.Code, rec.Body.String())
		}
	}

	// Also plant an orphaned >24h staging directory on disk.
	orphanDir := filepath.Join(mod.multipartUploadRoot(), "orphan-session")
	_ = os.MkdirAll(orphanDir, 0o700)
	oldTime := time.Now().Add(-26 * time.Hour)
	_ = os.Chtimes(orphanDir, oldTime, oldTime)

	// Backdate both sessions past 24h TTL.
	mod.mpMu.Lock()
	var localDir string
	for _, s := range mod.mpSessions {
		s.UpdatedAt = oldTime
		if s.LocalDir != "" {
			localDir = s.LocalDir
		}
	}
	mod.mpMu.Unlock()

	cleaned := mod.cleanupExpiredMultipartSessions(time.Now())
	if cleaned != 3 {
		t.Fatalf("expected 3 cleaned items (2 sessions + 1 orphan), got %d", cleaned)
	}
	if aborted.Load() != 1 {
		t.Fatalf("expected S3 AbortMultipartUpload to be called once, got %d", aborted.Load())
	}
	if _, err := os.Stat(localDir); !os.IsNotExist(err) {
		t.Fatal("expired local staging dir should be removed")
	}
	if _, err := os.Stat(orphanDir); !os.IsNotExist(err) {
		t.Fatal("expired orphan dir should be removed")
	}
}
