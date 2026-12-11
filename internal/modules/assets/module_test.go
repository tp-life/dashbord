package assets_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dashbord/internal/crypto"
	"dashbord/internal/modules/assets"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func newTestRouter(t *testing.T) (*chi.Mux, *store.Store, string) {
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
	t.Cleanup(func() { st.Close() })
	mod := assets.New(st, dir)
	mod.Start()
	r := chi.NewRouter()
	r.Route("/api", func(r chi.Router) { mod.Mount(r) })
	return r, st, dir
}

func makeSamplePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 30, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAssetsS3ScanUploadSafeDeleteAndPrefixGuard(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{
		"assets/existing.png": makeSamplePNG(t, 160, 90),
		"private/other.png":   []byte("do-not-touch"),
	}
	deletedKeys := []string{}

	s3Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2" {
			pref := r.URL.Query().Get("prefix")
			var sb strings.Builder
			sb.WriteString(`<ListBucketResult><IsTruncated>false</IsTruncated>`)
			for k, b := range objects {
				if strings.HasPrefix(k, pref) {
					sb.WriteString(`<Contents><Key>` + k + `</Key><LastModified>2026-12-11T00:00:00Z</LastModified><ETag>"et-1"</ETag><Size>` + itoa(len(b)) + `</Size></Contents>`)
				}
			}
			sb.WriteString(`</ListBucketResult>`)
			_, _ = io.WriteString(w, sb.String())
			return
		}
		key := strings.TrimPrefix(r.URL.Path, "/bucket/")
		switch r.Method {
		case http.MethodPut:
			data, _ := io.ReadAll(r.Body)
			objects[key] = data
			w.Header().Set("ETag", `"et-up"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			if b, ok := objects[key]; ok {
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(b)
			} else {
				w.WriteHeader(http.StatusNotFound)
			}
		case http.MethodDelete:
			delete(objects, key)
			deletedKeys = append(deletedKeys, key)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer s3Srv.Close()

	router, _, _ := newTestRouter(t)

	// 1. Create S3 source with prefix whitelist ["assets/"]
	body, _ := json.Marshal(map[string]any{
		"name":             "Mock OSS",
		"kind":             "s3",
		"provider":         "minio",
		"endpoint":         s3Srv.URL,
		"bucket":           "bucket",
		"access_key":       "ak",
		"secret_key":       "sk",
		"path_style":       true,
		"allowed_prefixes": []string{"assets/"},
		"upload_prefix":    "assets/",
		"is_default":       true,
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/assets/sources", bytes.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create source: %d %s", rec.Code, rec.Body.String())
	}
	var src store.AssetSource
	_ = json.Unmarshal(rec.Body.Bytes(), &src)

	// 2. Scan -> should only ingest assets/existing.png, NOT private/other.png
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/assets/sources/"+src.ID+"/scan", strings.NewReader(`{}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("scan: %d %s", rec.Code, rec.Body.String())
	}
	var scanRes map[string]int
	_ = json.Unmarshal(rec.Body.Bytes(), &scanRes)
	if scanRes["added"] != 1 {
		t.Fatalf("expected 1 scanned asset under whitelist, got %+v", scanRes)
	}

	// 3. Upload a PNG to disallowed prefix -> 403 Forbidden
	var mb bytes.Buffer
	mw := multipart.NewWriter(&mb)
	_ = mw.WriteField("source_id", src.ID)
	_ = mw.WriteField("prefix", "private/")
	fw, _ := mw.CreateFormFile("file", "cover.png")
	_, _ = fw.Write(makeSamplePNG(t, 320, 180))
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/assets/items/upload", &mb)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed prefix, got %d %s", rec.Code, rec.Body.String())
	}

	// 4. Upload a PNG to allowed prefix -> 200 OK with dimensions & dominant color extracted
	mb.Reset()
	mw = multipart.NewWriter(&mb)
	_ = mw.WriteField("source_id", src.ID)
	fw, _ = mw.CreateFormFile("file", "cover.png")
	_, _ = fw.Write(makeSamplePNG(t, 320, 180))
	_ = mw.Close()
	req = httptest.NewRequest(http.MethodPost, "/api/assets/items/upload", &mb)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}
	var uploaded assets.AssetView
	_ = json.Unmarshal(rec.Body.Bytes(), &uploaded)
	if uploaded.Width != 320 || uploaded.Height != 180 || uploaded.AspectRatio != "16:9" || uploaded.DominantColor == "" {
		t.Fatalf("expected extracted image info, got %+v", uploaded)
	}

	// 5. Default delete only trashes index, does NOT delete remote S3 object.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/assets/items/"+uploaded.ID, nil))
	if rec.Code != http.StatusOK || len(deletedKeys) != 0 {
		t.Fatalf("default delete must not delete remote S3 object: code=%d deleted=%v", rec.Code, deletedKeys)
	}

	// 6. Explicit permanent + delete_remote deletes remote S3 object.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/assets/items/"+uploaded.ID+"?permanent=1&delete_remote=1", nil))
	if rec.Code != http.StatusOK || len(deletedKeys) != 1 || deletedKeys[0] != uploaded.ObjectKey {
		t.Fatalf("explicit remote delete failed: code=%d deleted=%v body=%s", rec.Code, deletedKeys, rec.Body.String())
	}
}

func TestAssetsLocalVolumeScanAndStream(t *testing.T) {
	router, _, dir := newTestRouter(t)
	volDir := filepath.Join(dir, "footage")
	if err := os.MkdirAll(filepath.Join(volDir, "broll"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(volDir, "broll", "frame.png"), makeSamplePNG(t, 100, 100), 0o644); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{
		"name":            "本机剪辑盘",
		"kind":            "local",
		"local_root_path": volDir,
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/assets/sources", bytes.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create local source: %d %s", rec.Code, rec.Body.String())
	}
	var src store.AssetSource
	_ = json.Unmarshal(rec.Body.Bytes(), &src)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/assets/sources/"+src.ID+"/scan", strings.NewReader(`{}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("scan local: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/assets/items?source_id="+src.ID, nil))
	var listResp struct {
		Items []assets.AssetView `json:"items"`
		Total int                `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if listResp.Total != 1 || listResp.Items[0].AspectRatio != "1:1" {
		t.Fatalf("local list: %+v", listResp)
	}

	// Stream local file works, and delete_remote on local source is strictly forbidden (403).
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/assets/items/"+listResp.Items[0].ID+"/stream", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
		t.Fatalf("local stream: %d len=%d", rec.Code, rec.Body.Len())
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/assets/items/"+listResp.Items[0].ID+"?permanent=1&delete_remote=1", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("delete_remote on local source should be 403, got %d", rec.Code)
	}
}

func TestAssetsCollectionExportLocalAndManifest(t *testing.T) {
	router, st, dir := newTestRouter(t)

	// 1. Mock S3 server with one audio file
	audioBytes := []byte("ID3-fake-bgm-data-1234567890")
	s3srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "bgm.mp3") {
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(audioBytes)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer s3srv.Close()

	s3Src, err := st.CreateAssetSource(store.AssetSource{
		Name:      "云端音效桶",
		Kind:      store.AssetSourceS3,
		Endpoint:  s3srv.URL,
		Region:    "auto",
		Bucket:    "media",
		AccessKey: "AK",
		SecretKey: "SK",
		PathStyle: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	audioAsset, _, err := st.UpsertAsset(store.Asset{
		SourceID:        s3Src.ID,
		ObjectKey:       "audio/bgm.mp3",
		Kind:            store.AssetKindAudio,
		Title:           "片头节奏 BGM",
		Filename:        "bgm.mp3",
		MimeType:        "audio/mpeg",
		SizeBytes:       int64(len(audioBytes)),
		DurationMs:      42000,
		LicenseType:     store.AssetLicenseAttribution,
		AttributionText: "Music by SynthWave CC-BY",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateAssetMarker(store.AssetMarker{
		AssetID: audioAsset.ID,
		StartMs: 5000,
		EndMs:   12000,
		Label:   "鼓点高潮卡点",
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Local volume with one PNG image
	volDir := filepath.Join(dir, "local-vol")
	_ = os.MkdirAll(volDir, 0o755)
	pngBytes := makeSamplePNG(t, 160, 90)
	if err := os.WriteFile(filepath.Join(volDir, "cover.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	localSrc, err := st.CreateAssetSource(store.AssetSource{
		Name:          "本机原片盘",
		Kind:          store.AssetSourceLocal,
		LocalRootPath: volDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	imgAsset, _, err := st.UpsertAsset(store.Asset{
		SourceID:    localSrc.ID,
		ObjectKey:   "cover.png",
		Kind:        store.AssetKindImage,
		Title:       "封面底图",
		Filename:    "cover.png",
		MimeType:    "image/png",
		SizeBytes:   int64(len(pngBytes)),
		Width:       160,
		Height:      90,
		LicenseType: store.AssetLicenseOwned,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 3. Collection linked to a project_id
	coll, err := st.CreateAssetCollection(store.AssetCollection{
		Name:        "EP01 剪辑包",
		Description: "AI 测评视频首期",
		ProjectID:   "proj-ep01",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddAssetsToCollection(coll.ID, []string{audioAsset.ID, imgAsset.ID}); err != nil {
		t.Fatal(err)
	}

	// Filter collections by project_id
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/assets/collections?project_id=proj-ep01", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), coll.ID) {
		t.Fatalf("project_id filter failed: %d %s", rec.Code, rec.Body.String())
	}

	// Reject forbidden system directory
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/assets/collections/"+coll.ID+"/export-local",
		strings.NewReader(`{"target_dir":"/etc/dashbord-test"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for /etc target dir, got %d", rec.Code)
	}

	// Export to valid local directory
	outDir := filepath.Join(dir, "edit-pack")
	reqBody, _ := json.Marshal(map[string]any{
		"target_dir":       outDir,
		"layout":           "by_kind",
		"local_mode":       "symlink",
		"include_manifest": true,
	})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/assets/collections/"+coll.ID+"/export-local", bytes.NewReader(reqBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("export-local failed: %d %s", rec.Code, rec.Body.String())
	}
	var res struct {
		Exported     int    `json:"exported"`
		Linked       int    `json:"linked"`
		Skipped      int    `json:"skipped"`
		Failed       int    `json:"failed"`
		ManifestPath string `json:"manifest_path"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Failed != 0 || res.Exported != 1 || res.Linked != 1 || res.ManifestPath == "" {
		t.Fatalf("unexpected export summary: %+v", res)
	}

	// Verify exported files & MANIFEST.md contents
	gotAudio, err := os.ReadFile(filepath.Join(outDir, "02_audio", "bgm.mp3"))
	if err != nil || !bytes.Equal(gotAudio, audioBytes) {
		t.Fatalf("exported S3 audio mismatch: err=%v len=%d", err, len(gotAudio))
	}
	if _, err := os.Lstat(filepath.Join(outDir, "03_image", "cover.png")); err != nil {
		t.Fatalf("expected symlinked local cover.png: %v", err)
	}
	manifestBytes, err := os.ReadFile(res.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	manifest := string(manifestBytes)
	if !strings.Contains(manifest, "鼓点高潮卡点") || !strings.Contains(manifest, "Music by SynthWave CC-BY") {
		t.Fatalf("MANIFEST.md missing markers or credits:\n%s", manifest)
	}

	// Re-running export skips unchanged files cleanly
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/assets/collections/"+coll.ID+"/export-local", bytes.NewReader(reqBody)))
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Skipped != 2 || res.Exported != 0 || res.Failed != 0 {
		t.Fatalf("expected 2 skipped on repeat export, got %+v", res)
	}
}

func TestAssetsImportFromCollect(t *testing.T) {
	router, st, dir := newTestRouter(t)

	// Stage a local collect blob under <dataDir>/collect/blobs/<sha[:2]>/<sha>
	pngBytes := makeSamplePNG(t, 200, 200)
	sum := sha256.Sum256(pngBytes)
	shaHex := hex.EncodeToString(sum[:])
	blobPath := filepath.Join(dir, "collect", "blobs", shaHex[:2], shaHex)
	if err := os.MkdirAll(filepath.Dir(blobPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blobPath, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterCollectBlob(store.CollectBlob{
		SHA256: shaHex,
		Name:   "inspo.png",
		MIME:   "image/png",
		Size:   int64(len(pngBytes)),
		Local:  true,
	}); err != nil {
		t.Fatal(err)
	}
	cItem, _, err := st.CreateCollectItem(store.CollectItemInput{
		Kind:       store.CollectKindFile,
		Title:      "配色参考图",
		Note:       "赛博霓虹配色",
		FileSHA256: shaHex,
	})
	if err != nil {
		t.Fatal(err)
	}

	var putKey string
	s3srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			putKey = r.URL.Path
			w.Header().Set("ETag", `"etag-collect"`)
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer s3srv.Close()

	src, err := st.CreateAssetSource(store.AssetSource{
		Name:         "素材库",
		Kind:         store.AssetSourceS3,
		Endpoint:     s3srv.URL,
		Region:       "auto",
		Bucket:       "assets",
		AccessKey:    "AK",
		SecretKey:    "SK",
		PathStyle:    true,
		UploadPrefix: "collect/",
	})
	if err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{
		"source_id":    src.ID,
		"license_type": "owned",
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/assets/from-collect/"+cItem.ID, bytes.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("from-collect failed: %d %s", rec.Code, rec.Body.String())
	}
	var saved assets.AssetView
	_ = json.Unmarshal(rec.Body.Bytes(), &saved)
	if saved.Origin != "collect:"+cItem.ID || saved.Width != 200 || saved.Height != 200 || putKey == "" {
		t.Fatalf("unexpected imported asset: %+v putKey=%q", saved, putKey)
	}
}

func itoa(n int) string {
	return string(bytes.TrimSpace([]byte(func() string {
		b, _ := json.Marshal(n)
		return string(b)
	}())))
}
