package assets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
)

const (
	jobKindScan    = "scan"
	jobKindAITag   = "ai_tag"
	jobKindProbe   = "probe"
	jobKindSHA256  = "backfill_sha256"
	maxRetainedJob = 30
)

// AssetJob tracks the ephemeral runtime progress of an asynchronous background task in the assets module.
// Runtime task state is never persisted or synced across devices.
type AssetJob struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"` // scan | ai_tag | probe | backfill_sha256
	Title      string     `json:"title"`
	SourceID   string     `json:"source_id,omitempty"`
	Status     string     `json:"status"` // running | success | error | cancelled
	Done       int        `json:"done"`
	Total      int        `json:"total"`
	Succeeded  int        `json:"succeeded"`
	Failed     int        `json:"failed"`
	Skipped    int        `json:"skipped"`
	Message    string     `json:"message,omitempty"`
	Error      string     `json:"error,omitempty"`
	Result     any        `json:"result,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

type jobRecord struct {
	job        AssetJob
	cancel     context.CancelFunc
	lastNotify time.Time
}

type jobManager struct {
	mu          sync.Mutex
	jobs        map[string]*jobRecord
	activeScans map[string]bool // sourceID -> scan in flight
}

func (m *Module) ensureJobs() *jobManager {
	m.jobsOnce.Do(func() {
		m.jobs = &jobManager{
			jobs:        map[string]*jobRecord{},
			activeScans: map[string]bool{},
		}
	})
	return m.jobs
}

// acquireSourceScan reserves the exclusive scan slot for sourceID.
// Returns (releaseFn, true) on success, or (nil, false) if a scan for sourceID is already running.
func (m *Module) acquireSourceScan(sourceID string) (func(), bool) {
	jm := m.ensureJobs()
	jm.mu.Lock()
	defer jm.mu.Unlock()
	if jm.activeScans[sourceID] {
		return nil, false
	}
	jm.activeScans[sourceID] = true
	return func() {
		jm.mu.Lock()
		delete(jm.activeScans, sourceID)
		jm.mu.Unlock()
	}, true
}

func (m *Module) isSourceScanning(sourceID string) bool {
	jm := m.ensureJobs()
	jm.mu.Lock()
	defer jm.mu.Unlock()
	return jm.activeScans[sourceID]
}

func (m *Module) cancelAllJobs() {
	jm := m.ensureJobs()
	jm.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(jm.jobs))
	for _, rec := range jm.jobs {
		if rec.job.Status == "running" && rec.cancel != nil {
			cancels = append(cancels, rec.cancel)
		}
	}
	jm.mu.Unlock()
	for _, c := range cancels {
		c()
	}
}

func (m *Module) publishJobTask(j AssetJob, started bool) {
	if m.Events == nil {
		return
	}
	stage := j.Kind
	if j.Total > 0 {
		stage = fmt.Sprintf("%d/%d", j.Done, j.Total)
	}
	t := events.Task{
		ID:         "assets-job-" + j.ID,
		Kind:       "assets." + j.Kind,
		Module:     m.ID(),
		Title:      j.Title,
		Status:     j.Status,
		Stage:      stage,
		Message:    j.Message,
		Link:       &events.Link{Module: m.ID()},
		StartedAt:  j.StartedAt,
		FinishedAt: j.FinishedAt,
	}
	if j.Error != "" && t.Message == "" {
		t.Message = j.Error
	}
	m.Events.Publish(events.TaskEvent(t, started))
}

func (m *Module) newJob(kind, title, sourceID string, total int) (*jobRecord, context.Context) {
	jm := m.ensureJobs()
	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now().UTC()
	rec := &jobRecord{
		job: AssetJob{
			ID:        uuid.NewString(),
			Kind:      kind,
			Title:     title,
			SourceID:  sourceID,
			Status:    "running",
			Total:     total,
			StartedAt: now,
		},
		cancel: cancel,
	}
	jm.mu.Lock()
	jm.jobs[rec.job.ID] = rec
	jm.pruneLocked()
	snap := rec.job
	jm.mu.Unlock()

	m.publishJobTask(snap, true)
	return rec, ctx
}

func (jm *jobManager) pruneLocked() {
	if len(jm.jobs) <= maxRetainedJob {
		return
	}
	var finished []*jobRecord
	for _, r := range jm.jobs {
		if r.job.Status != "running" {
			finished = append(finished, r)
		}
	}
	sort.Slice(finished, func(i, j int) bool {
		return finished[i].job.StartedAt.Before(finished[j].job.StartedAt)
	})
	for len(jm.jobs) > maxRetainedJob && len(finished) > 0 {
		delete(jm.jobs, finished[0].job.ID)
		finished = finished[1:]
	}
}

func (m *Module) updateJobProgress(rec *jobRecord, fn func(j *AssetJob)) {
	jm := m.ensureJobs()
	jm.mu.Lock()
	fn(&rec.job)
	now := time.Now()
	shouldNotify := now.Sub(rec.lastNotify) >= 250*time.Millisecond || (rec.job.Total > 0 && rec.job.Done >= rec.job.Total)
	if shouldNotify {
		rec.lastNotify = now
	}
	snap := rec.job
	jm.mu.Unlock()

	if shouldNotify {
		m.publishJobTask(snap, false)
	}
}

func (m *Module) finishJob(rec *jobRecord, status, msg, errStr string, result any) {
	jm := m.ensureJobs()
	jm.mu.Lock()
	now := time.Now().UTC()
	rec.job.Status = status
	rec.job.Message = msg
	rec.job.Error = errStr
	if result != nil {
		rec.job.Result = result
	}
	rec.job.FinishedAt = &now
	cancel := rec.cancel
	rec.cancel = nil
	snap := rec.job
	jm.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	m.publishJobTask(snap, false)
}

func (m *Module) listJobs() []AssetJob {
	jm := m.ensureJobs()
	jm.mu.Lock()
	out := make([]AssetJob, 0, len(jm.jobs))
	for _, r := range jm.jobs {
		out = append(out, r.job)
	}
	jm.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Status == "running") != (out[j].Status == "running") {
			return out[i].Status == "running"
		}
		return out[i].StartedAt.After(out[j].StartedAt)
	})
	return out
}

func (m *Module) getJob(id string) (AssetJob, bool) {
	jm := m.ensureJobs()
	jm.mu.Lock()
	defer jm.mu.Unlock()
	r, ok := jm.jobs[id]
	if !ok {
		return AssetJob{}, false
	}
	return r.job, true
}

func (m *Module) cancelJob(id string) (AssetJob, error) {
	jm := m.ensureJobs()
	jm.mu.Lock()
	r, ok := jm.jobs[id]
	if !ok {
		jm.mu.Unlock()
		return AssetJob{}, ErrNotFound
	}
	cancel := r.cancel
	snap := r.job
	jm.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	return snap, nil
}

// ---------- Job Launchers ----------

func (m *Module) startScanJob(src AssetSource, prefix string) (AssetJob, error) {
	release, ok := m.acquireSourceScan(src.ID)
	if !ok {
		return AssetJob{}, scanFail(http.StatusConflict, "该存储源正在扫描中，请等待当前扫描完成")
	}
	title := "扫描存储源「" + src.Name + "」"
	rec, ctx := m.newJob(jobKindScan, title, src.ID, 0)
	snap := rec.job

	go func() {
		defer release()
		sum, err := m.scanSourceLocked(ctx, src, prefix)
		if errors.Is(err, context.Canceled) {
			m.finishJob(rec, "cancelled", "扫描已取消", "", sum)
			return
		}
		if err != nil {
			m.finishJob(rec, "error", "", err.Error(), sum)
			return
		}
		msg := fmt.Sprintf("新增 %d · 更新 %d · 跳过 %d", sum.Added, sum.Updated, sum.Skipped)
		if sum.Missing > 0 {
			msg += fmt.Sprintf(" · 缺失 %d", sum.Missing)
		}
		m.finishJob(rec, "success", msg, "", sum)
	}()
	return snap, nil
}

func (m *Module) startAITagJob(ids []string, apply bool) (AssetJob, error) {
	if len(ids) == 0 {
		return AssetJob{}, errors.New("请选择要识别的素材")
	}
	if m.AI == nil || !m.AI.Configured() {
		return AssetJob{}, ErrAINotConfigured
	}
	title := fmt.Sprintf("批量 AI 识别（%d 项）", len(ids))
	rec, ctx := m.newJob(jobKindAITag, title, "", len(ids))
	snap := rec.job

	go func() {
		succeeded, failed := 0, 0
		for i, id := range ids {
			if ctx.Err() != nil {
				if succeeded > 0 && apply {
					m.changed(fmt.Sprintf("批量 AI 识别已取消（已完成 %d/%d）", succeeded, len(ids)))
				}
				m.finishJob(rec, "cancelled", fmt.Sprintf("已取消（完成 %d/%d）", succeeded, len(ids)), "", map[string]int{"succeeded": succeeded, "failed": failed, "total": len(ids)})
				return
			}
			a, err := m.st.GetAsset(id)
			if err != nil {
				failed++
			} else if _, _, err := m.runAITagForAsset(ctx, a, apply); err != nil {
				if errors.Is(err, context.Canceled) || ctx.Err() != nil {
					if succeeded > 0 && apply {
						m.changed(fmt.Sprintf("批量 AI 识别已取消（已完成 %d/%d）", succeeded, len(ids)))
					}
					m.finishJob(rec, "cancelled", fmt.Sprintf("已取消（完成 %d/%d）", succeeded, len(ids)), "", map[string]int{"succeeded": succeeded, "failed": failed, "total": len(ids)})
					return
				}
				failed++
			} else {
				succeeded++
			}
			m.updateJobProgress(rec, func(j *AssetJob) {
				j.Done = i + 1
				j.Succeeded = succeeded
				j.Failed = failed
				j.Message = fmt.Sprintf("已处理 %d/%d（成功 %d · 失败 %d）", i+1, len(ids), succeeded, failed)
			})
		}
		if succeeded > 0 && apply {
			m.changed(fmt.Sprintf("批量 AI 识别完成（%d/%d）", succeeded, len(ids)))
		}
		m.finishJob(rec, "success", fmt.Sprintf("成功 %d · 失败 %d", succeeded, failed), "", map[string]int{
			"succeeded": succeeded,
			"failed":    failed,
			"total":     len(ids),
		})
	}()
	return snap, nil
}

func (m *Module) startProbeJob(ids []string, sourceID string) (AssetJob, error) {
	if len(ids) == 0 {
		// Collect all assets with pending/missing metadata (optionally scoped to sourceID).
		list, _, err := m.st.ListAssets(AssetQuery{SourceID: sourceID, Limit: AllAssets})
		if err != nil {
			return AssetJob{}, err
		}
		for _, a := range list {
			if a.MetaStatus != AssetMetaReady || (a.Kind == AssetKindImage && !a.HasThumb) {
				ids = append(ids, a.ID)
			}
		}
	}
	if len(ids) == 0 {
		return AssetJob{}, errors.New("没有需要补全元信息的素材")
	}
	title := fmt.Sprintf("补全素材元信息（%d 项）", len(ids))
	rec, ctx := m.newJob(jobKindProbe, title, sourceID, len(ids))
	snap := rec.job

	go func() {
		succeeded, failed := 0, 0
		for i, id := range ids {
			if ctx.Err() != nil {
				if succeeded > 0 {
					m.changed(fmt.Sprintf("补全元信息已取消（已完成 %d/%d）", succeeded, len(ids)))
				}
				m.finishJob(rec, "cancelled", fmt.Sprintf("已取消（完成 %d/%d）", succeeded, len(ids)), "", map[string]int{"succeeded": succeeded, "failed": failed, "total": len(ids)})
				return
			}
			a, err := m.st.GetAsset(id)
			if err != nil {
				failed++
			} else if _, err := m.probeAndCacheAsset(ctx, a, ""); err != nil {
				if errors.Is(err, context.Canceled) || ctx.Err() != nil {
					if succeeded > 0 {
						m.changed(fmt.Sprintf("补全元信息已取消（已完成 %d/%d）", succeeded, len(ids)))
					}
					m.finishJob(rec, "cancelled", fmt.Sprintf("已取消（完成 %d/%d）", succeeded, len(ids)), "", map[string]int{"succeeded": succeeded, "failed": failed, "total": len(ids)})
					return
				}
				failed++
			} else {
				succeeded++
			}
			m.updateJobProgress(rec, func(j *AssetJob) {
				j.Done = i + 1
				j.Succeeded = succeeded
				j.Failed = failed
				j.Message = fmt.Sprintf("已处理 %d/%d（成功 %d · 失败 %d）", i+1, len(ids), succeeded, failed)
			})
		}
		if succeeded > 0 {
			m.changed(fmt.Sprintf("补全元信息完成（%d/%d）", succeeded, len(ids)))
		}
		m.finishJob(rec, "success", fmt.Sprintf("成功 %d · 失败 %d", succeeded, failed), "", map[string]int{
			"succeeded": succeeded,
			"failed":    failed,
			"total":     len(ids),
		})
	}()
	return snap, nil
}

func (m *Module) startBackfillSHA256Job(sourceID string, limit int) (AssetJob, error) {
	if limit <= 0 || limit > 10000 {
		limit = 500
	}
	list, err := m.st.ListAssetsMissingSHA256(sourceID, limit)
	if err != nil {
		return AssetJob{}, err
	}
	title := fmt.Sprintf("补全内容指纹（%d 项）", len(list))
	rec, ctx := m.newJob(jobKindSHA256, title, sourceID, len(list))
	snap := rec.job

	go func() {
		srcCache := map[string]AssetSource{}
		updated, skipped, failed := 0, 0, 0
		for i, a := range list {
			if ctx.Err() != nil {
				if updated > 0 {
					m.changed(fmt.Sprintf("补全内容指纹已取消（已完成 %d/%d）", updated, len(list)))
				}
				m.finishJob(rec, "cancelled", fmt.Sprintf("已取消（已补全 %d）", updated), "", map[string]int{"updated": updated, "skipped": skipped, "failed": failed})
				return
			}
			src, ok := srcCache[a.SourceID]
			if !ok {
				s, sErr := m.st.GetAssetSource(a.SourceID, true)
				if sErr != nil {
					failed++
					m.updateJobProgress(rec, func(j *AssetJob) {
						j.Done, j.Succeeded, j.Skipped, j.Failed = i+1, updated, skipped, failed
					})
					continue
				}
				srcCache[a.SourceID] = s
				src = s
			}
			st, err := m.backfillSHA256One(ctx, a, src)
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				if updated > 0 {
					m.changed(fmt.Sprintf("补全内容指纹已取消（已完成 %d/%d）", updated, len(list)))
				}
				m.finishJob(rec, "cancelled", fmt.Sprintf("已取消（已补全 %d）", updated), "", map[string]int{"updated": updated, "skipped": skipped, "failed": failed})
				return
			}
			switch st {
			case "updated":
				updated++
			case "skipped":
				skipped++
			default:
				failed++
			}
			m.updateJobProgress(rec, func(j *AssetJob) {
				j.Done = i + 1
				j.Succeeded = updated
				j.Skipped = skipped
				j.Failed = failed
				j.Message = fmt.Sprintf("已处理 %d/%d（补全 %d · 跳过 %d · 失败 %d）", i+1, len(list), updated, skipped, failed)
			})
		}
		if updated > 0 {
			m.changed(fmt.Sprintf("已补全 %d 份素材的 SHA-256 指纹", updated))
		}
		m.finishJob(rec, "success", fmt.Sprintf("补全 %d · 跳过 %d · 失败 %d", updated, skipped, failed), "", map[string]int{
			"updated": updated,
			"skipped": skipped,
			"failed":  failed,
		})
	}()
	return snap, nil
}

// ---------- HTTP Handlers ----------

func (m *Module) handleListJobs(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, m.listJobs())
}

func (m *Module) handleGetJob(w http.ResponseWriter, r *http.Request) {
	job, ok := m.getJob(chi.URLParam(r, "jobId"))
	if !ok {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("任务不存在"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, job)
}

func (m *Module) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	job, err := m.cancelJob(chi.URLParam(r, "jobId"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("任务不存在"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, job)
}

func (m *Module) handleStartScanJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceID string `json:"source_id"`
		Prefix   string `json:"prefix"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	src, err := m.st.GetAssetSource(strings.TrimSpace(req.SourceID), true)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("存储源不存在"))
		return
	}
	job, err := m.startScanJob(src, req.Prefix)
	if err != nil {
		code := http.StatusBadRequest
		var se *scanError
		if errors.As(err, &se) {
			code = se.code
		}
		httpx.WriteErr(w, code, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, job)
}

func (m *Module) handleStartAITagJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs   []string `json:"ids"`
		Apply *bool    `json:"apply"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	apply := true
	if req.Apply != nil {
		apply = *req.Apply
	}
	job, err := m.startAITagJob(req.IDs, apply)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrAINotConfigured) {
			code = http.StatusPreconditionFailed
		}
		httpx.WriteErr(w, code, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, job)
}

func (m *Module) handleStartProbeJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs      []string `json:"ids"`
		SourceID string   `json:"source_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	job, err := m.startProbeJob(req.IDs, strings.TrimSpace(req.SourceID))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, job)
}

func (m *Module) handleStartBackfillSHA256Job(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceID string `json:"source_id"`
		Limit    int    `json:"limit"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	job, err := m.startBackfillSHA256Job(strings.TrimSpace(req.SourceID), req.Limit)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, job)
}
