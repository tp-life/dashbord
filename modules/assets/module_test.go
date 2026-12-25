package assets_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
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

	"dashbord/modules/assets"
	collectcontract "dashbord/modules/collect/contract"
	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"

	"github.com/go-chi/chi/v5"
	"golang.org/x/image/tiff"
)

func newTestRouter(t *testing.T) (*chi.Mux, *assets.Store, string) {
	t.Helper()
	_, r, st, dir := newTestModule(t)
	return r, st, dir
}

func newTestModule(t *testing.T) (*assets.Module, *chi.Mux, *assets.Store, string) {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "dashbord.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("assets", assets.Migrations()); err != nil {
		t.Fatal(err)
	}
	st := assets.NewStore(wb)
	mod := assets.NewWithStore(st, dir)
	mod.Start()
	t.Cleanup(func() { mod.Stop() })
	r := chi.NewRouter()
	r.Route("/api", func(r chi.Router) { mod.Mount(r) })
	return mod, r, st, dir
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
	var src assets.AssetSource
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
	var src assets.AssetSource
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

	s3Src, err := st.CreateAssetSource(assets.AssetSource{
		Name:      "云端音效桶",
		Kind:      assets.AssetSourceS3,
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
	audioAsset, _, err := st.UpsertAsset(assets.Asset{
		SourceID:        s3Src.ID,
		ObjectKey:       "audio/bgm.mp3",
		Kind:            assets.AssetKindAudio,
		Title:           "片头节奏 BGM",
		Filename:        "bgm.mp3",
		MimeType:        "audio/mpeg",
		SizeBytes:       int64(len(audioBytes)),
		DurationMs:      42000,
		LicenseType:     assets.AssetLicenseAttribution,
		AttributionText: "Music by SynthWave CC-BY",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateAssetMarker(assets.AssetMarker{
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
	localSrc, err := st.CreateAssetSource(assets.AssetSource{
		Name:          "本机原片盘",
		Kind:          assets.AssetSourceLocal,
		LocalRootPath: volDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	imgAsset, _, err := st.UpsertAsset(assets.Asset{
		SourceID:    localSrc.ID,
		ObjectKey:   "cover.png",
		Kind:        assets.AssetKindImage,
		Title:       "封面底图",
		Filename:    "cover.png",
		MimeType:    "image/png",
		SizeBytes:   int64(len(pngBytes)),
		Width:       160,
		Height:      90,
		LicenseType: assets.AssetLicenseOwned,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 3. Collection linked to a project_id
	coll, err := st.CreateAssetCollection(assets.AssetCollection{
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

type fakeLLMStreamer struct {
	fn func(ctx context.Context, req ai.Request, onDelta func(string)) (ai.Result, error)
}

func (f fakeLLMStreamer) Configured() bool { return true }
func (f fakeLLMStreamer) Stream(ctx context.Context, req ai.Request, onDelta func(string)) (ai.Result, error) {
	return f.fn(ctx, req, onDelta)
}

func TestAssetsImportFromCollect(t *testing.T) {
	mod, router, st, dir := newTestModule(t)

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

	const collectID = "collect-item-1"
	brk := broker.New(func(string) bool { return true }, func() bool { return false })
	collectcontract.GetItemV1.Provide(brk, "collect", module.CapabilitySpec{ID: collectcontract.GetItemV1.ID}, func(_ context.Context, _ broker.Caller, req collectcontract.GetItemReq) (collectcontract.GetItemRes, error) {
		if req.ID != collectID {
			return collectcontract.GetItemRes{}, nil
		}
		return collectcontract.GetItemRes{
			Found: true,
			Item: &collectcontract.Item{
				ID:         collectID,
				Kind:       "file",
				Title:      "配色参考图",
				Note:       "赛博霓虹配色",
				FileSHA256: shaHex,
				FileName:   "inspo.png",
				FileMIME:   "image/png",
			},
		}, nil
	})
	collectcontract.LocalFileV1.Provide(brk, "collect", module.CapabilitySpec{ID: collectcontract.LocalFileV1.ID}, func(_ context.Context, _ broker.Caller, req collectcontract.LocalFileReq) (collectcontract.LocalFileRes, error) {
		if req.SHA != shaHex {
			return collectcontract.LocalFileRes{}, nil
		}
		return collectcontract.LocalFileRes{
			Found: true,
			Path:  blobPath,
		}, nil
	})
	mod.Broker = brk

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

	src, err := st.CreateAssetSource(assets.AssetSource{
		Name:         "素材库",
		Kind:         assets.AssetSourceS3,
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
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/assets/from-collect/"+collectID, bytes.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("from-collect failed: %d %s", rec.Code, rec.Body.String())
	}
	var saved assets.AssetView
	_ = json.Unmarshal(rec.Body.Bytes(), &saved)
	if saved.Origin != "collect:"+collectID || saved.Width != 200 || saved.Height != 200 || putKey == "" {
		t.Fatalf("unexpected imported asset: %+v putKey=%q", saved, putKey)
	}
}

func TestAssetsAIVisionTagging(t *testing.T) {
	mod, router, st, dir := newTestModule(t)

	var gotImagePart bool
	mod.AI = fakeLLMStreamer{fn: func(_ context.Context, req ai.Request, onDelta func(string)) (ai.Result, error) {
		for _, m := range req.Messages {
			if len(m.Images) > 0 && m.Images[0].MediaType == "image/jpeg" && m.Images[0].Base64Data != "" {
				gotImagePart = true
			}
		}
		payload := `{"existing_tags":["封面"],"new_tags":["赛博朋克","霓虹夜景"],"summary":"蓝色霓虹赛博科技感背景图","ocr_text":"SUBSCRIBE","mood":"科技","scene":"城市夜景"}`
		if onDelta != nil {
			onDelta(payload)
		}
		return ai.Result{Text: payload, Model: "gpt-4o-test"}, nil
	}}

	// Pre-create an existing tag "封面" and a local PNG asset
	existingTag, err := st.CreateAssetTag("封面", "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	volDir := filepath.Join(dir, "img-vol")
	_ = os.MkdirAll(volDir, 0o755)
	pngBytes := makeSamplePNG(t, 240, 135)
	_ = os.WriteFile(filepath.Join(volDir, "cyber.png"), pngBytes, 0o644)
	src, err := st.CreateAssetSource(assets.AssetSource{
		Name:          "本地图库",
		Kind:          assets.AssetSourceLocal,
		LocalRootPath: volDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	item, _, err := st.UpsertAsset(assets.Asset{
		SourceID:  src.ID,
		ObjectKey: "cyber.png",
		Kind:      assets.AssetKindImage,
		Title:     "cyber",
		Filename:  "cyber.png",
		MimeType:  "image/png",
		SizeBytes: int64(len(pngBytes)),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Capabilities should report ai_configured=true
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/assets/capabilities", nil))
	if !strings.Contains(rec.Body.String(), `"ai_configured":true`) {
		t.Fatalf("expected ai_configured=true, got %s", rec.Body.String())
	}

	// 2. Call ai-tag with apply=true; must send base64 image block, reconcile existing/new tags, and update FTS.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/assets/items/"+item.ID+"/ai-tag", strings.NewReader(`{"apply":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("ai-tag failed: %d %s", rec.Code, rec.Body.String())
	}
	if !gotImagePart {
		t.Fatalf("expected multimodal image_url base64 data URI in vision request")
	}

	updated, err := st.GetAsset(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(updated.AISummary, "赛博科技") || updated.AIOCR != "SUBSCRIBE" || len(updated.TagIDs) != 3 {
		t.Fatalf("unexpected AI-tagged asset: summary=%q ocr=%q tags=%v", updated.AISummary, updated.AIOCR, updated.TagIDs)
	}
	hasExisting := false
	for _, tid := range updated.TagIDs {
		if tid == existingTag.ID {
			hasExisting = true
		}
	}
	if !hasExisting {
		t.Fatalf("expected existing tag %s to be matched, got %v", existingTag.ID, updated.TagIDs)
	}

	// 3. Natural-language FTS search should find the asset via ai_summary and ai_ocr!
	found, total, err := st.ListAssets(assets.AssetQuery{Q: "SUBSCRIBE", Limit: 10})
	if err != nil || total != 1 || found[0].ID != item.ID {
		t.Fatalf("FTS search on ai_ocr failed: total=%d err=%v", total, err)
	}
}

func TestAssetsAnalyticsDuplicatesAndSafeMerge(t *testing.T) {
	router, st, dir := newTestRouter(t)

	s1, err := st.CreateAssetSource(assets.AssetSource{Name: "桶 A", Kind: assets.AssetSourceS3, Endpoint: "https://a.example", Bucket: "b1", AccessKey: "k", SecretKey: "s"})
	if err != nil {
		t.Fatal(err)
	}
	volDir := filepath.Join(dir, "vol")
	_ = os.MkdirAll(volDir, 0o755)
	s2, err := st.CreateAssetSource(assets.AssetSource{Name: "本地卷 B", Kind: assets.AssetSourceLocal, LocalRootPath: volDir})
	if err != nil {
		t.Fatal(err)
	}

	t1, _ := st.CreateAssetTag("片头", "", "", 0)
	t2, _ := st.CreateAssetTag("4K", "", "", 0)

	dupHash := strings.Repeat("a", 64)
	a1, _, _ := st.UpsertAsset(assets.Asset{
		SourceID: s1.ID, ObjectKey: "v/clip.mp4", Kind: assets.AssetKindVideo,
		Title: "航拍主片", Filename: "clip.mp4", SizeBytes: 10000, SHA256: dupHash,
	}, []string{t1.ID})
	a2, _, _ := st.UpsertAsset(assets.Asset{
		SourceID: s2.ID, ObjectKey: "raw/clip.mp4", Kind: assets.AssetKindVideo,
		Title: "航拍副本", Filename: "clip.mp4", SizeBytes: 10000, SHA256: dupHash, Note: "来自本地副本备注",
	}, []string{t2.ID})

	coll, _ := st.CreateAssetCollection(assets.AssetCollection{Name: "剪辑包"})
	_ = st.AddAssetsToCollection(coll.ID, []string{a2.ID})
	mk, _ := st.CreateAssetMarker(assets.AssetMarker{AssetID: a2.ID, StartMs: 3000, Label: "转场点"})

	// 1. Storage analytics & duplicate detection
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/assets/analytics/storage", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("storage analytics: %d %s", rec.Code, rec.Body.String())
	}
	var stats assets.AssetStorageAnalytics
	_ = json.Unmarshal(rec.Body.Bytes(), &stats)
	if stats.TotalAssets != 2 || stats.DuplicateGroups != 1 || stats.ReclaimableBytes != 10000 {
		t.Fatalf("unexpected analytics: %+v", stats)
	}

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/assets/analytics/duplicates", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cross_source":true`) {
		t.Fatalf("duplicates response: %d %s", rec.Code, rec.Body.String())
	}

	// 2. delete_remote=true against a local-volume duplicate must be strictly rejected (403).
	badBody, _ := json.Marshal(map[string]any{"keep_id": a1.ID, "remove_ids": []string{a2.ID}, "delete_remote": true})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/assets/analytics/duplicates/merge", bytes.NewReader(badBody)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for delete_remote on local source duplicate, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. Safe merge (delete_remote=false) migrates tags, collections, markers & note to a1 and soft-trashes a2.
	okBody, _ := json.Marshal(map[string]any{"keep_id": a1.ID, "remove_ids": []string{a2.ID}, "delete_remote": false})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/assets/analytics/duplicates/merge", bytes.NewReader(okBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("merge failed: %d %s", rec.Code, rec.Body.String())
	}

	kept, _ := st.GetAsset(a1.ID)
	if len(kept.TagIDs) != 2 || kept.Note != "来自本地副本备注" {
		t.Fatalf("expected unioned tags & migrated note on kept asset, got %+v", kept)
	}
	markers, _ := st.ListAssetMarkers(a1.ID)
	if len(markers) != 1 || markers[0].ID != mk.ID {
		t.Fatalf("expected marker migrated to kept asset, got %+v", markers)
	}
	collItems, _ := st.ListAssetCollectionItems(coll.ID)
	if len(collItems) != 1 || collItems[0].AssetID != a1.ID {
		t.Fatalf("expected collection item migrated to kept asset, got %+v", collItems)
	}
	dupAfter, _ := st.GetAsset(a2.ID)
	if dupAfter.TrashedAt == nil {
		t.Fatalf("expected merged duplicate to be soft-trashed")
	}
}

func TestAssetsRatingFilterHTTP(t *testing.T) {
	router, st, dir := newTestRouter(t)
	src, err := st.CreateAssetSource(assets.AssetSource{
		Name:          "本地素材",
		Kind:          assets.AssetSourceLocal,
		LocalRootPath: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	a0, _, _ := st.UpsertAsset(assets.Asset{SourceID: src.ID, ObjectKey: "r0.png", Kind: assets.AssetKindImage}, nil)
	a3, _, _ := st.UpsertAsset(assets.Asset{SourceID: src.ID, ObjectKey: "r3.png", Kind: assets.AssetKindImage}, nil)
	a5, _, _ := st.UpsertAsset(assets.Asset{SourceID: src.ID, ObjectKey: "r5.png", Kind: assets.AssetKindImage}, nil)

	// Patch ratings via HTTP
	for id, score := range map[string]int{a3.ID: 3, a5.ID: 5} {
		body, _ := json.Marshal(map[string]int{"rating": score})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/api/assets/items/"+id, bytes.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("patch rating %d: %d %s", score, rec.Code, rec.Body.String())
		}
	}

	queryIDs := func(qs string) []string {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/assets/items?"+qs, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", qs, rec.Code, rec.Body.String())
		}
		var out struct {
			Items []assets.AssetView `json:"items"`
			Total int                `json:"total"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		ids := make([]string, len(out.Items))
		for i, it := range out.Items {
			ids[i] = it.ID
		}
		return ids
	}

	if got := queryIDs("rating=0"); len(got) != 1 || got[0] != a0.ID {
		t.Fatalf("rating=0 got %v, want [%s]", got, a0.ID)
	}
	if got := queryIDs("rating=5"); len(got) != 1 || got[0] != a5.ID {
		t.Fatalf("rating=5 got %v, want [%s]", got, a5.ID)
	}
	if got := queryIDs("min_rating=3"); len(got) != 2 {
		t.Fatalf("min_rating=3 got %v, want 2 items", got)
	}
	if got := queryIDs("min_rating=4"); len(got) != 1 || got[0] != a5.ID {
		t.Fatalf("min_rating=4 got %v, want [%s]", got, a5.ID)
	}
}

func makeSampleTIFF(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 210, G: 90, B: 45, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := tiff.Encode(&buf, img, &tiff.Options{Compression: tiff.Deflate}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAssetsTIFFThumbAndPreviewTranscode(t *testing.T) {
	tiffBytes := makeSampleTIFF(t, 640, 360)

	s3Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/photo.tif") {
			w.Header().Set("Content-Type", "image/tiff")
			_, _ = w.Write(tiffBytes)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer s3Srv.Close()

	router, st, dir := newTestRouter(t)

	// 1. Local volume TIFF
	volDir := filepath.Join(dir, "tiff-vol")
	if err := os.MkdirAll(volDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(volDir, "scan.tiff"), tiffBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	localSrc, err := st.CreateAssetSource(assets.AssetSource{
		Name:          "本地 TIFF 卷",
		Kind:          assets.AssetSourceLocal,
		LocalRootPath: volDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	localAsset, _, err := st.UpsertAsset(assets.Asset{
		SourceID:  localSrc.ID,
		ObjectKey: "scan.tiff",
		Filename:  "scan.tiff",
		Kind:      assets.AssetKindImage,
		MimeType:  "image/tiff",
		SizeBytes: int64(len(tiffBytes)),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 2. S3 TIFF even with a CDN thumb preset (must still use /thumb and /preview transcode)
	s3Src, err := st.CreateAssetSource(assets.AssetSource{
		Name:       "OSS TIFF 桶",
		Kind:       assets.AssetSourceS3,
		Provider:   "minio",
		Endpoint:   s3Srv.URL,
		Bucket:     "bucket",
		AccessKey:  "ak",
		SecretKey:  "sk",
		PathStyle:  true,
		PublicACL:  true,
		PublicBase: s3Srv.URL + "/bucket",
		CDNPresets: []assets.AssetCDNPreset{
			{ID: "p1", Name: "缩略图", Suffix: "?w=480", IsThumb: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	s3Asset, _, err := st.UpsertAsset(assets.Asset{
		SourceID:  s3Src.ID,
		ObjectKey: "photos/photo.tif",
		Filename:  "photo.tif",
		Kind:      assets.AssetKindImage,
		MimeType:  "image/tiff",
		SizeBytes: int64(len(tiffBytes)),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{localAsset.ID, s3Asset.ID} {
		// GetItem must expose preview_url and /thumb (not raw .tif URL)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/assets/items/"+id, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("get item %s: %d %s", id, rec.Code, rec.Body.String())
		}
		var detail struct {
			Item assets.AssetView `json:"item"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &detail)
		if !strings.HasPrefix(detail.Item.PreviewURL, "/api/assets/items/"+id+"/preview?v=") {
			t.Fatalf("expected preview_url for TIFF, got %q", detail.Item.PreviewURL)
		}
		if !strings.HasPrefix(detail.Item.ThumbURL, "/api/assets/items/"+id+"/thumb?v=") {
			t.Fatalf("expected transcoded thumb_url for TIFF, got %q", detail.Item.ThumbURL)
		}

		// GET /preview must return valid JPEG bytes (640x360)
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, detail.Item.PreviewURL, nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatalf("preview %s: code=%d ct=%q", id, rec.Code, rec.Header().Get("Content-Type"))
		}
		decodedPrev, err := jpeg.Decode(bytes.NewReader(rec.Body.Bytes()))
		if err != nil || decodedPrev.Bounds().Dx() != 640 || decodedPrev.Bounds().Dy() != 360 {
			t.Fatalf("preview jpeg decode %s: err=%v bounds=%v", id, err, decodedPrev)
		}

		// GET /thumb must return valid downscaled JPEG bytes (480x270)
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, detail.Item.ThumbURL, nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatalf("thumb %s: code=%d ct=%q", id, rec.Code, rec.Header().Get("Content-Type"))
		}
		decodedThumb, err := jpeg.Decode(bytes.NewReader(rec.Body.Bytes()))
		if err != nil || decodedThumb.Bounds().Dx() != 480 || decodedThumb.Bounds().Dy() != 270 {
			t.Fatalf("thumb jpeg decode %s: err=%v bounds=%v", id, err, decodedThumb)
		}
	}
}

func itoa(n int) string {
	return string(bytes.TrimSpace([]byte(func() string {
		b, _ := json.Marshal(n)
		return string(b)
	}())))
}
