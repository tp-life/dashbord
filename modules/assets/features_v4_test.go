// 素材使用记录和导入行为的集成测试，外部能力仅模拟公开消息。
package assets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestAssetUsagesNotesCollectionsProjectsAndEncryptedCount 接收 t（*testing.T），无返回值。关联名称、引用计数或锁定笔记过滤有误时失败。
func TestAssetUsagesNotesCollectionsProjectsAndEncryptedCount(t *testing.T) {
	wb, st := openTestAssetsStore(t)
	mod := New(wb, t.TempDir())

	src, _ := st.CreateAssetSource(AssetSource{Name: "桶", Kind: AssetSourceS3, Bucket: "b"})
	a, _, err := st.UpsertAsset(Asset{
		SourceID:  src.ID,
		ObjectKey: "photos/hero cover.png",
		Kind:      AssetKindImage,
		Title:     "Hero",
		Filename:  "hero cover.png",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	coll, _ := st.CreateAssetCollection(AssetCollection{
		Name:         "官网改版",
		ProjectID:    "proj-1",
		CoverAssetID: a.ID,
	})
	_ = st.AddAssetsToCollection(coll.ID, []string{a.ID})

	brk := broker.New(func(string) bool { return true }, func() bool { return false })
	capNotesScanContent.Provide(brk, "notes", module.CapabilitySpec{ID: capNotesScanContentV1},
		func(_ context.Context, _ broker.Caller, req noteScanContentReq) (noteScanContentRes, error) {
			switch req.Contains {
			case a.ID:
				return noteScanContentRes{Notes: []noteScanBody{{ID: "n1", Content: "![hero](/api/assets/items/" + a.ID + "/stream)"}}}, nil
			case "photos/hero%20cover.png":
				return noteScanContentRes{Notes: []noteScanBody{{ID: "n2", Content: "https://cdn.example/photos/hero%20cover.png"}}}, nil
			default:
				return noteScanContentRes{}, nil
			}
		})
	capNotesMeta.Provide(brk, "notes", module.CapabilitySpec{ID: capNotesMetaV1},
		func(_ context.Context, _ broker.Caller, req noteMetaReq) (noteMetaRes, error) {
			var out []noteMetaItem
			for _, id := range req.IDs {
				out = append(out, noteMetaItem{ID: id, Title: "笔记 " + id})
			}
			return noteMetaRes{Notes: out}, nil
		})
	capNotesList.Provide(brk, "notes", module.CapabilitySpec{ID: capNotesListV1},
		func(_ context.Context, _ broker.Caller, _ noteListReq) (noteListRes, error) {
			return noteListRes{Notes: []noteListItem{
				{ID: "n1", Locked: false},
				{ID: "n-secret-1", Locked: true},
				{ID: "n-secret-2", Locked: true},
			}}, nil
		})
	// 模拟同进程名称协议。参数是上下文、总线身份和原始消息，返回本批命中名称或编码错误。
	if err := brk.ProvideWithLocal("projects", module.CapabilitySpec{ID: projectNamesV1}, nil,
		func(_ context.Context, caller broker.Caller, arg any) (any, error) {
			var req struct {
				IDs []string `json:"ids"`
			}
			raw, ok := arg.(json.RawMessage)
			if !ok || caller.ID != "assets" || json.Unmarshal(raw, &req) != nil || len(req.IDs) != 1 || req.IDs[0] != "proj-1" {
				return nil, errors.New("素材名称查询越过了当前项目范围")
			}
			return json.Marshal(map[string]any{"names": map[string]string{"proj-1": "官网项目"}})
		}); err != nil {
		t.Fatal(err)
	}
	mod.Broker = brk

	r := chi.NewRouter()
	mod.Mount(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/items/"+a.ID+"/usages", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("usages: %d %s", rec.Code, rec.Body.String())
	}
	var got AssetUsages
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Notes) != 2 {
		t.Fatalf("expected 2 referencing notes, got %+v", got.Notes)
	}
	if got.EncryptedNotesCount != 2 {
		t.Fatalf("expected 2 encrypted notes, got %d", got.EncryptedNotesCount)
	}
	if len(got.Collections) != 1 || !got.Collections[0].IsCover || got.Collections[0].ID != coll.ID {
		t.Fatalf("unexpected collections: %+v", got.Collections)
	}
	if len(got.Projects) != 1 || got.Projects[0].Name != "官网项目" {
		t.Fatalf("unexpected projects: %+v", got.Projects)
	}
}

func makeGradientImage(w, h int, variant int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			fx := float64(x) / float64(w)
			fy := float64(y) / float64(h)
			switch variant {
			case 0, 1: // bright left circle + dark right half + bottom-right bright corner
				luma := 40.0
				if fx < 0.45 && fy < 0.7 {
					luma = 220.0 - fx*200.0
				} else if fx > 0.65 && fy > 0.55 {
					luma = 200.0
				} else {
					luma = 60.0 + fy*80.0
				}
				if variant == 1 {
					luma = min(255.0, luma+6.0)
				}
				v := uint8(luma)
				img.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
			case 2: // opposite horizontal structure: dark left, bright right band, alternating vertical stripes
				luma := 20.0
				if fx > 0.45 && fx < 0.85 {
					luma = 240.0
				} else if fy < 0.35 {
					luma = 180.0 * fx
				}
				v := uint8(luma)
				img.SetRGBA(x, y, color.RGBA{R: v, G: v / 2, B: 255 - v, A: 255})
			}
		}
	}
	return img
}

func TestSimilarImageDHashGroupingAndItemLookup(t *testing.T) {
	wb, st := openTestAssetsStore(t)
	mod := New(wb, t.TempDir())
	vol := t.TempDir()
	src, _ := st.CreateAssetSource(AssetSource{Name: "图库", Kind: AssetSourceLocal, LocalRootPath: vol})

	// Write img1 (PNG 200x120), img2 (resized JPEG 100x60 of nearly identical gradient), img3 (different pattern).
	var buf1, buf2, buf3 bytes.Buffer
	_ = png.Encode(&buf1, makeGradientImage(200, 120, 0))
	_ = jpeg.Encode(&buf2, makeGradientImage(100, 60, 1), &jpeg.Options{Quality: 75})
	_ = png.Encode(&buf3, makeGradientImage(160, 120, 2))

	files := []struct {
		name string
		mime string
		data []byte
	}{
		{"a.png", "image/png", buf1.Bytes()},
		{"a_small.jpg", "image/jpeg", buf2.Bytes()},
		{"other.png", "image/png", buf3.Bytes()},
	}
	var ids []string
	for _, f := range files {
		p := filepath.Join(vol, f.name)
		_ = os.WriteFile(p, f.data, 0o644)
		a, _, err := st.UpsertAsset(Asset{
			SourceID:  src.ID,
			ObjectKey: f.name,
			Kind:      AssetKindImage,
			Title:     f.name,
			Filename:  f.name,
			MimeType:  f.mime,
			SizeBytes: int64(len(f.data)),
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mod.probeAndCacheAsset(context.Background(), a, ""); err != nil {
			t.Fatalf("probe %s: %v", f.name, err)
		}
		ids = append(ids, a.ID)
	}

	r := chi.NewRouter()
	mod.Mount(r)

	// 1. Item-level similar lookup for a.png must find a_small.jpg and NOT other.png.
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/items/"+ids[0]+"/similar?threshold=10", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("item similar: %d %s", rec.Code, rec.Body.String())
	}
	var itemRes struct {
		Matches []SimilarImageMatch `json:"matches"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &itemRes)
	if len(itemRes.Matches) != 1 || itemRes.Matches[0].Item.ID != ids[1] {
		t.Fatalf("expected only a_small.jpg similar to a.png, got %+v", itemRes.Matches)
	}

	// 2. Global similar groups analytics must return 1 group with {a.png, a_small.jpg}.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/analytics/similar?threshold=10", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("analytics similar: %d %s", rec.Code, rec.Body.String())
	}
	var grpRes struct {
		Groups      []SimilarImageGroup `json:"groups"`
		HashedCount int                 `json:"hashed_count"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &grpRes)
	if grpRes.HashedCount != 3 || len(grpRes.Groups) != 1 || len(grpRes.Groups[0].Items) != 2 {
		t.Fatalf("unexpected similar groups: %+v", grpRes)
	}
}

func TestAutoScanRunsDueSourcesAndSkipsUnavailableDirs(t *testing.T) {
	wb, st := openTestAssetsStore(t)
	mod := New(wb, t.TempDir())

	okDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(okDir, "clip.png"), []byte("png"), 0o644)

	sDue, err := st.CreateAssetSource(AssetSource{
		Name:            "定时盘",
		Kind:            AssetSourceLocal,
		LocalRootPath:   okDir,
		AutoScanMinutes: 15,
	})
	if err != nil {
		t.Fatal(err)
	}
	sOff, _ := st.CreateAssetSource(AssetSource{
		Name:            "关闭盘",
		Kind:            AssetSourceLocal,
		LocalRootPath:   okDir,
		AutoScanMinutes: 0,
	})
	sMissing, _ := st.CreateAssetSource(AssetSource{
		Name:            "未挂载盘",
		Kind:            AssetSourceLocal,
		LocalRootPath:   filepath.Join(t.TempDir(), "does-not-exist"),
		AutoScanMinutes: 15,
	})

	started := mod.runDueAutoScans(time.Now())
	if started != 1 {
		t.Fatalf("expected 1 due auto-scan started, got %d", started)
	}

	// Wait for background scan job to finish.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !mod.isSourceScanning(sDue.ID) {
			if _, total, _ := st.ListAssets(AssetQuery{SourceID: sDue.ID}); total == 1 {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, total, _ := st.ListAssets(AssetQuery{SourceID: sDue.ID}); total != 1 {
		t.Fatalf("expected due source to index 1 file, got %d", total)
	}
	if _, total, _ := st.ListAssets(AssetQuery{SourceID: sOff.ID}); total != 0 {
		t.Fatalf("disabled auto-scan source should not be scanned, got %d", total)
	}
	// Missing dir must have recorded last_scan_error and not started a job.
	afterMissing, _ := st.GetAssetSource(sMissing.ID, false)
	if afterMissing.LastScanError == "" {
		t.Fatalf("expected unavailable dir to record last_scan_error")
	}
	// Running again right away must not re-trigger sDue because interval (15m) hasn't elapsed.
	if again := mod.runDueAutoScans(time.Now()); again != 0 {
		t.Fatalf("expected 0 scans before interval elapses, got %d", again)
	}
	// Advancing clock by 16 minutes triggers sDue again.
	if later := mod.runDueAutoScans(time.Now().Add(16 * time.Minute)); later != 1 {
		t.Fatalf("expected 1 scan after interval elapses, got %d", later)
	}
	mod.cancelAllJobs()
}
