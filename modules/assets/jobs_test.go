// 资产后台任务测试通过本机路由和事件总线验证任务状态、并发限制和通知。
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

// TestJobsScanEmitsTaskEventsAndPreventsConcurrentSameSource 使用 t（*testing.T）验证扫描互斥与事件顺序。
// 无返回值，同源扫描未被拒绝、任务失败或结束事件缺失时终止测试。
func TestJobsScanEmitsTaskEventsAndPreventsConcurrentSameSource(t *testing.T) {
	wb, st := openTestAssetsStore(t)
	mod := New(wb, t.TempDir())
	bus := events.New()
	mod.Events = bus

	var taskTypes []string
	var evMu sync.Mutex
	finishedEvent := make(chan events.Event, 1)
	// 接收 ev（events.Event）并按顺序记录任务类型，无返回值。先记录再通知，
	// 缓冲允许任务早于请求返回完成，重复通知也不能阻塞发布协程。
	bus.Tap(func(ev events.Event) {
		if ev.Type == events.TypeTaskStarted || ev.Type == events.TypeTaskProgress || ev.Type == events.TypeTaskFinished {
			evMu.Lock()
			taskTypes = append(taskTypes, ev.Type)
			evMu.Unlock()
			if ev.Type == events.TypeTaskFinished {
				select {
				case finishedEvent <- ev:
				default:
				}
			}
		}
	})

	vol := t.TempDir()
	_ = os.WriteFile(filepath.Join(vol, "a.bin"), []byte("hello"), 0o644)
	src, err := st.CreateAssetSource(AssetSource{Name: "测试盘", Kind: AssetSourceLocal, LocalRootPath: vol})
	if err != nil {
		t.Fatal(err)
	}

	// 先持有扫描锁，确保同一来源的第二次请求会被拒绝。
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

	// 释放锁后启动真实扫描，单独验证接口状态与任务事件。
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
	// 扫描状态在发布事件前就已可见。等待本次任务的结束通知，超时才判定事件缺失。
	select {
	case ev := <-finishedEvent:
		if task, ok := ev.Payload.(events.Task); !ok || task.ID != "assets-job-"+started.ID {
			t.Fatalf("扫描结束事件与任务不匹配：%s", started.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("未收到扫描任务 %s 的结束事件", started.ID)
	}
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
