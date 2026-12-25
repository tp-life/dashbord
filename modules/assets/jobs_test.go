package assets

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/events"
)

type stubLLM struct {
	fn func(ctx context.Context, req ai.Request, onDelta func(string)) (ai.Result, error)
}

func (s stubLLM) Configured() bool { return true }
func (s stubLLM) Stream(ctx context.Context, req ai.Request, onDelta func(string)) (ai.Result, error) {
	return s.fn(ctx, req, onDelta)
}

func waitForJobDone(t *testing.T, r chi.Router, jobID string) AssetJob {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/jobs/"+jobID, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("get job %s: %d %s", jobID, rec.Code, rec.Body.String())
		}
		var j AssetJob
		_ = json.Unmarshal(rec.Body.Bytes(), &j)
		if j.Status != "running" {
			return j
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("job %s did not finish in time", jobID)
	return AssetJob{}
}

func TestJobsScanEmitsTaskEventsAndPreventsConcurrentSameSource(t *testing.T) {
	wb, st := openTestAssetsStore(t)
	mod := New(wb, t.TempDir())
	bus := events.New()
	mod.Events = bus

	var taskTypes []string
	var evMu sync.Mutex
	bus.Tap(func(ev events.Event) {
		if ev.Type == events.TypeTaskStarted || ev.Type == events.TypeTaskProgress || ev.Type == events.TypeTaskFinished {
			evMu.Lock()
			taskTypes = append(taskTypes, ev.Type)
			evMu.Unlock()
		}
	})

	vol := t.TempDir()
	_ = os.WriteFile(filepath.Join(vol, "a.bin"), []byte("hello"), 0o644)
	src, err := st.CreateAssetSource(AssetSource{Name: "测试盘", Kind: AssetSourceLocal, LocalRootPath: vol})
	if err != nil {
		t.Fatal(err)
	}

	// Reserve scan lock manually to verify concurrent scan rejection returns 409.
	rel, ok := mod.acquireSourceScan(src.ID)
	if !ok {
		t.Fatal("expected initial scan lock")
	}
	r := chi.NewRouter()
	mod.Mount(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/assets/jobs/scan", strings.NewReader(`{"source_id":"`+src.ID+`"}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 while scan in flight, got %d %s", rec.Code, rec.Body.String())
	}
	rel()

	// Now start real background scan job.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/assets/jobs/scan", strings.NewReader(`{"source_id":"`+src.ID+`"}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d %s", rec.Code, rec.Body.String())
	}
	var started AssetJob
	_ = json.Unmarshal(rec.Body.Bytes(), &started)
	finished := waitForJobDone(t, r, started.ID)
	if finished.Status != "success" {
		t.Fatalf("scan job status = %q err=%q", finished.Status, finished.Error)
	}
	time.Sleep(30 * time.Millisecond)
	evMu.Lock()
	gotTypes := append([]string(nil), taskTypes...)
	evMu.Unlock()
	if len(gotTypes) < 2 || gotTypes[0] != events.TypeTaskStarted || gotTypes[len(gotTypes)-1] != events.TypeTaskFinished {
		t.Fatalf("expected started..finished task events, got %v", gotTypes)
	}
}

func TestJobsBatchAITagNoLimitPreservesExistingSummaryAndCancels(t *testing.T) {
	wb, st := openTestAssetsStore(t)
	mod := New(wb, t.TempDir())
	vol := t.TempDir()
	src, _ := st.CreateAssetSource(AssetSource{Name: "盘", Kind: AssetSourceLocal, LocalRootPath: vol})

	// Create 25 assets (> old 20 cap). First one has an existing summary/OCR that must not be overwritten by empty AI output.
	ids := make([]string, 0, 25)
	for i := 0; i < 25; i++ {
		name := fmt.Sprintf("f%02d.txt", i)
		_ = os.WriteFile(filepath.Join(vol, name), []byte("data"), 0o644)
		a, _, err := st.UpsertAsset(Asset{
			SourceID:  src.ID,
			ObjectKey: name,
			Kind:      AssetKindFile,
			Title:     name,
			Filename:  name,
			AISummary: "已有摘要",
			AIOCR:     "EXISTING_OCR",
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.ID)
	}

	// AI returns empty summary and ocr_text, plus one new tag.
	mod.AI = stubLLM{fn: func(_ context.Context, _ ai.Request, _ func(string)) (ai.Result, error) {
		return ai.Result{Text: `{"existing_tags":[],"new_tags":["自动标签"],"summary":"","ocr_text":""}`, Model: "m"}, nil
	}}

	r := chi.NewRouter()
	mod.Mount(r)

	body, _ := json.Marshal(map[string]any{"ids": ids, "apply": true})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/assets/jobs/ai-tag", bytes.NewReader(body)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for 25 items, got %d %s", rec.Code, rec.Body.String())
	}
	var started AssetJob
	_ = json.Unmarshal(rec.Body.Bytes(), &started)
	fin := waitForJobDone(t, r, started.ID)
	if fin.Status != "success" || fin.Succeeded != 25 || fin.Total != 25 {
		t.Fatalf("unexpected ai-tag job result: %+v", fin)
	}
	first, err := st.GetAsset(ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if first.AISummary != "已有摘要" || first.AIOCR != "EXISTING_OCR" {
		t.Fatalf("empty AI summary/ocr overwrote existing values: summary=%q ocr=%q", first.AISummary, first.AIOCR)
	}
	if len(first.TagIDs) == 0 {
		t.Fatal("expected new tag to be applied")
	}

	// Test cancellation mid-flight.
	var seen atomic.Int32
	mod.AI = stubLLM{fn: func(ctx context.Context, _ ai.Request, _ func(string)) (ai.Result, error) {
		seen.Add(1)
		select {
		case <-ctx.Done():
			return ai.Result{}, ctx.Err()
		case <-time.After(120 * time.Millisecond):
			return ai.Result{Text: `{"existing_tags":[],"new_tags":[],"summary":"ok"}`}, nil
		}
	}}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/assets/jobs/ai-tag", bytes.NewReader(body)))
	var cancelJob AssetJob
	_ = json.Unmarshal(rec.Body.Bytes(), &cancelJob)
	time.Sleep(40 * time.Millisecond)

	cRec := httptest.NewRecorder()
	r.ServeHTTP(cRec, httptest.NewRequest(http.MethodPost, "/assets/jobs/"+cancelJob.ID+"/cancel", nil))
	if cRec.Code != http.StatusOK {
		t.Fatalf("cancel failed: %d %s", cRec.Code, cRec.Body.String())
	}
	fin2 := waitForJobDone(t, r, cancelJob.ID)
	if fin2.Status != "cancelled" {
		t.Fatalf("expected cancelled, got %+v", fin2)
	}
	if seen.Load() >= 25 {
		t.Fatalf("job did not stop early on cancel: processed %d/25", seen.Load())
	}
}

func TestJobsProbeAndBackfillSHA256(t *testing.T) {
	wb, st := openTestAssetsStore(t)
	mod := New(wb, t.TempDir())
	vol := t.TempDir()
	_ = os.WriteFile(filepath.Join(vol, "doc.bin"), []byte("payload-123"), 0o644)
	src, _ := st.CreateAssetSource(AssetSource{Name: "盘", Kind: AssetSourceLocal, LocalRootPath: vol})
	a, _, _ := st.UpsertAsset(Asset{
		SourceID:  src.ID,
		ObjectKey: "doc.bin",
		Kind:      AssetKindFile,
		Filename:  "doc.bin",
		SizeBytes: 11,
	}, nil)

	r := chi.NewRouter()
	mod.Mount(r)

	// 1. Probe job
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/assets/jobs/probe", strings.NewReader(`{"source_id":"`+src.ID+`"}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("probe job: %d %s", rec.Code, rec.Body.String())
	}
	var pj AssetJob
	_ = json.Unmarshal(rec.Body.Bytes(), &pj)
	pfin := waitForJobDone(t, r, pj.ID)
	if pfin.Status != "success" || pfin.Succeeded != 1 {
		t.Fatalf("probe job finished: %+v", pfin)
	}

	// 2. Backfill SHA-256 job
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/assets/jobs/backfill-sha256", strings.NewReader(`{"source_id":"`+src.ID+`"}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("sha256 job: %d %s", rec.Code, rec.Body.String())
	}
	var sj AssetJob
	_ = json.Unmarshal(rec.Body.Bytes(), &sj)
	sfin := waitForJobDone(t, r, sj.ID)
	if sfin.Status != "success" || sfin.Succeeded != 1 {
		t.Fatalf("sha256 job finished: %+v", sfin)
	}
	after, _ := st.GetAsset(a.ID)
	if after.SHA256 == "" || after.MetaStatus != AssetMetaReady {
		t.Fatalf("expected sha256 and meta ready, got %+v", after)
	}
}
