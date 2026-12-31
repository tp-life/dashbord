// Package github is the standalone reusable "GitHub" Workbench module: user's stars with
// synced tags/notes/watch state, plus an inbox of notifications, pull requests, issues and releases.
package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// LLM is the host AI service (*ai.Service) used to summarize release notes.
type LLM interface {
	Complete(ctx context.Context, req ai.Request) (ai.Result, error)
}

// Module implements module.Module, module.Migrator, module.Summarizer, module.HomeContributor,
// and syncer.Provider.
type Module struct {
	Store  *Store
	Events *events.Bus
	AI     LLM
	GH     *Client

	inboxMu sync.Mutex // inbox fetches and edits of its cached snapshot
	starsMu sync.Mutex // star fetches and edits of the cached list
	metaMu  sync.Mutex // read-modify-write of star metadata

	inboxRefreshMu     sync.Mutex
	inboxRefreshing    bool
	inboxLastAttemptAt time.Time
	inboxLastErr       string

	stopMu sync.Mutex
	modCtx context.Context // canceled by Stop(); nil when Start() was not called
	cancel context.CancelFunc
	done   chan struct{}
}

func New(wb *wbstore.Store) *Module {
	return NewWithStore(NewStore(wb))
}

func NewWithStore(st *Store) *Module {
	return &Module{
		Store: st,
		GH:    NewClient(NewAuth(st)),
	}
}

func (m *Module) ID() string                     { return "github" }
func (m *Module) Migrations() []module.Migration { return Migrations() }
func (m *Module) SyncAdapter() syncer.Adapter    { return NewGitHubAdapter(m.Store) }

func (*Module) HomeBlocks() []module.HomeBlockSpec {
	return []module.HomeBlockSpec{
		{ID: "github-inbox", Title: "GitHub 动态", FeatureID: "github", Priority: 160, DefaultSpan: 4},
	}
}

func (m *Module) changed() {
	if m.Events != nil {
		m.Events.Publish(events.Event{
			Type:     TypeGitHubChanged,
			Source:   m.ID(),
			Severity: events.SeverityInfo,
			Summary:  "GitHub 数据已更新",
		})
	}
}

// Start runs the background poller (idempotent): every 10 minutes, or slower if GitHub asks for it.
func (m *Module) Start() {
	m.stopMu.Lock()
	defer m.stopMu.Unlock()
	if m.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.modCtx, m.cancel, m.done = ctx, cancel, done
	go func() {
		defer close(done)
		wait := 25 * time.Second
		for {
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			wait = 10 * time.Minute
			rctx, rcancel := context.WithTimeout(ctx, 3*time.Minute)
			// Stars first: the release check works on the star list.
			_ = m.SyncStars(rctx, false)
			snap := m.RefreshInbox(rctx, false)
			rcancel()
			if d := time.Duration(snap.PollInterval) * time.Second; d > wait {
				wait = d
			}
			m.recordInboxAttempt(snap)
			if ctx.Err() == nil && snap.FetchedAt > 0 {
				m.changed()
			}
		}
	}()
}

func (m *Module) Stop() {
	m.stopMu.Lock()
	cancel, done := m.cancel, m.done
	m.modCtx, m.cancel, m.done = nil, nil, nil
	m.stopMu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// detachedSyncCtx returns a context decoupled from an incoming HTTP request's cancellation so
// refreshing or leaving a page does not abort an in-flight multi-page GitHub sync, while still
// canceling cleanly on module Stop().
func (m *Module) detachedSyncCtx(reqCtx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	m.stopMu.Lock()
	base := m.modCtx
	m.stopMu.Unlock()
	if base == nil {
		base = context.WithoutCancel(reqCtx)
	}
	return context.WithTimeout(base, timeout)
}

// runDetached runs fn with a detached sync context and waits for either fn to complete or reqCtx
// to be canceled. Returns true when fn finished before reqCtx ended.
func (m *Module) runDetached(reqCtx context.Context, fn func(context.Context)) bool {
	sctx, cancel := m.detachedSyncCtx(reqCtx, 3*time.Minute)
	done := make(chan struct{})
	go func() {
		defer cancel()
		defer close(done)
		fn(sctx)
	}()
	select {
	case <-done:
		return true
	case <-reqCtx.Done():
		return false
	}
}

func (m *Module) Close() error {
	m.Stop()
	return nil
}

func (m *Module) Summary(_ context.Context) (module.Summary, error) {
	snap := m.cachedInbox()
	return module.Summary{
		ModuleID:  m.ID(),
		Title:     "GitHub",
		Kind:      module.KindBuiltin,
		State:     module.ToneOK,
		Headline:  fmt.Sprintf("%d 条未读 · %d 个待 Review", snap.UnreadNotifs, snap.ReviewCount),
		UpdatedAt: time.Now().UTC(),
		Metrics: []module.Metric{
			{Key: "unread", Label: "未读通知", Value: strconv.Itoa(snap.UnreadNotifs)},
			{Key: "review", Label: "待 Review", Value: strconv.Itoa(snap.ReviewCount)},
			{Key: "my_pr", Label: "我的 PR", Value: strconv.Itoa(snap.MyPRCount)},
		},
	}, nil
}

func (m *Module) Mount(r chi.Router) {
	r.Route("/github", func(r chi.Router) {
		r.Get("/inbox", m.handleInbox)
		r.Post("/refresh", m.handleRefresh)
		r.Post("/notifications/{id}/read", m.handleMarkRead)
		r.Post("/read-all", m.handleReadAll)
		r.Post("/release-summary", m.handleReleaseSummary)
		r.Get("/settings", m.handleGetSettings)
		r.Put("/settings", m.handlePutSettings)

		r.Get("/stars", m.handleStars)
		r.Post("/stars", m.handleStar)
		r.Post("/stars/refresh", m.handleRefreshStars)
		r.Post("/stars/unstar", m.handleUnstar)
		r.Post("/stars/tags", m.handleTags)
		r.Put("/stars/{id}/meta", m.handleSaveMeta)
		r.Get("/lists", m.handleLists)
		r.Post("/lists/import", m.handleImportLists)
		r.Get("/repos/{owner}/{name}/readme", m.handleReadme)
		r.Get("/repos/{owner}/{name}/release", m.handleRelease)
	})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(v); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return false
	}
	return true
}

func ok(w http.ResponseWriter) { httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true}) }

const inboxColdRetryBackoff = 2 * time.Minute

func (m *Module) recordInboxAttempt(snap *InboxSnapshot) (shouldNotify bool) {
	m.inboxRefreshMu.Lock()
	defer m.inboxRefreshMu.Unlock()
	prevErr := m.inboxLastErr
	m.inboxLastAttemptAt = time.Now()
	if snap != nil && snap.FetchedAt > 0 {
		m.inboxLastErr = ""
		return true
	}
	nextErr := ""
	if snap != nil {
		nextErr = snap.Error
	}
	m.inboxLastErr = nextErr
	// Only notify once when transitioning to a new error message; never re-emit on identical failures
	// or the frontend's github.changed listener would loop GET /api/github/inbox infinitely.
	return nextErr != "" && nextErr != prevErr
}

func (m *Module) resetInboxAttempt() {
	m.inboxRefreshMu.Lock()
	m.inboxLastAttemptAt = time.Time{}
	m.inboxLastErr = ""
	m.inboxRefreshMu.Unlock()
}

// triggerAsyncInboxRefresh starts a singleflight background refresh when the cache is cold,
// returning immediately so GET /api/github/inbox never blocks home rendering or starves HTTP/1.1 slots.
func (m *Module) triggerAsyncInboxRefresh(reqCtx context.Context) {
	m.inboxRefreshMu.Lock()
	if m.inboxRefreshing || (!m.inboxLastAttemptAt.IsZero() && time.Since(m.inboxLastAttemptAt) < inboxColdRetryBackoff) {
		m.inboxRefreshMu.Unlock()
		return
	}
	m.inboxRefreshing = true
	m.inboxRefreshMu.Unlock()

	sctx, cancel := m.detachedSyncCtx(reqCtx, 3*time.Minute)
	go func() {
		defer cancel()
		snap := m.RefreshInbox(sctx, false)
		notify := m.recordInboxAttempt(snap)
		m.inboxRefreshMu.Lock()
		m.inboxRefreshing = false
		m.inboxRefreshMu.Unlock()
		if sctx.Err() == nil && notify {
			m.changed()
		}
	}()
}

// ---------------------------------------------------------------- Inbox

func (m *Module) handleInbox(w http.ResponseWriter, r *http.Request) {
	snap := m.cachedInbox()
	if snap.FetchedAt == 0 {
		m.inboxRefreshMu.Lock()
		lastErr := m.inboxLastErr
		m.inboxRefreshMu.Unlock()
		if snap.Error == "" && lastErr != "" {
			snap.Error = lastErr
		}
		m.triggerAsyncInboxRefresh(r.Context())
	}
	httpx.WriteJSON(w, http.StatusOK, snap)
}

func (m *Module) handleRefresh(w http.ResponseWriter, r *http.Request) {
	m.resetInboxAttempt()
	var snap *InboxSnapshot
	if !m.runDetached(r.Context(), func(ctx context.Context) {
		_ = m.SyncStars(ctx, false)
		snap = m.RefreshInbox(ctx, true)
		notify := m.recordInboxAttempt(snap)
		if ctx.Err() == nil && notify {
			m.changed()
		}
	}) {
		return
	}
	httpx.WriteJSON(w, http.StatusOK, snap)
}

func (m *Module) handleMarkRead(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := strconv.ParseUint(id, 10, 64); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("无效的通知 ID"))
		return
	}
	if _, err := m.GH.DoJSON(r.Context(), http.MethodPatch, "/notifications/threads/"+id, nil, nil, nil); err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, notificationPermission(err))
		return
	}
	m.markRead(id)
	m.changed()
	ok(w)
}

func (m *Module) handleReadAll(w http.ResponseWriter, r *http.Request) {
	snap := m.cachedInbox()
	if snap.UnreadNotifs > 0 {
		// Only what the user has seen: notifications that arrived after the last fetch stay unread.
		body := map[string]any{"last_read_at": time.Unix(snap.FetchedAt, 0).UTC().Format(time.RFC3339), "read": true}
		if _, err := m.GH.DoJSON(r.Context(), http.MethodPut, "/notifications", body, nil, nil); err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, notificationPermission(err))
			return
		}
	}
	m.markRead("")
	m.changed()
	ok(w)
}

func (m *Module) handleReleaseSummary(w http.ResponseWriter, r *http.Request) {
	var body struct{ Repo, Tag, Body string }
	if !decode(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.Body) == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("缺少 Release Notes 内容"))
		return
	}
	txt, err := SummarizeReleaseNotes(r.Context(), m.AI, body.Repo, body.Tag, body.Body)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"summary": txt})
}

func (m *Module) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	cfg, err := m.Store.GetGitHubWatchSettings()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, cfg)
}

func (m *Module) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var cfg GitHubWatchSettings
	if !decode(w, r, &cfg) {
		return
	}
	for _, list := range []*[]string{&cfg.WatchedRepos, &cfg.ReleaseRepos} {
		out, seen := []string{}, map[string]bool{}
		for _, in := range *list {
			repo, err := parseRepo(in)
			if err != nil {
				httpx.WriteErr(w, http.StatusBadRequest, err)
				return
			}
			if k := strings.ToLower(repo); !seen[k] {
				seen[k] = true
				out = append(out, repo)
			}
		}
		*list = out
	}
	if err := m.Store.SaveGitHubWatchSettings(cfg); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.resetInboxAttempt()
	m.GH.Auth.Forget()
	m.changed()
	httpx.WriteJSON(w, http.StatusOK, cfg)
}

// ---------------------------------------------------------------- Stars

func (m *Module) writeStars(w http.ResponseWriter) {
	stars, err := m.Store.ListGitHubStars()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	metas, err := m.Store.ListGitHubStarMeta()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	st := m.starsState()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items": stars, "meta": metas, "login": st.Login, "full_at": st.FullAt, "checked_at": st.CheckedAt, "error": st.Error,
	})
}

func (m *Module) handleStars(w http.ResponseWriter, r *http.Request) {
	if m.starsState().FullAt == 0 {
		if !m.runDetached(r.Context(), func(ctx context.Context) {
			if err := m.syncStarsIfEmpty(ctx); err == nil {
				m.changed()
			}
		}) {
			return
		}
	}
	m.writeStars(w)
}

func (m *Module) handleRefreshStars(w http.ResponseWriter, r *http.Request) {
	if !m.runDetached(r.Context(), func(ctx context.Context) {
		_ = m.SyncStars(ctx, true)
		if ctx.Err() == nil {
			m.changed()
		}
	}) {
		return
	}
	m.writeStars(w)
}

func (m *Module) handleStar(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Repo string `json:"repo"`
	}
	if !decode(w, r, &body) {
		return
	}
	repo, err := parseRepo(body.Repo)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	s, err := m.Star(r.Context(), repo)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	m.changed()
	httpx.WriteJSON(w, http.StatusOK, s)
}

func (m *Module) handleUnstar(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RepoIDs []int64 `json:"repo_ids"`
	}
	if !decode(w, r, &body) {
		return
	}
	stars, err := m.Store.ListGitHubStars()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	byID := map[int64]GitHubStar{}
	for _, s := range stars {
		byID[s.RepoID] = s
	}
	type failure struct {
		RepoID   int64  `json:"repo_id"`
		FullName string `json:"full_name"`
		Error    string `json:"error"`
	}
	failed, done := []failure{}, 0
	for _, id := range body.RepoIDs {
		s, found := byID[id]
		if !found {
			continue
		}
		if err := m.Unstar(r.Context(), s); err != nil {
			failed = append(failed, failure{id, s.FullName, err.Error()})
			continue
		}
		done++
	}
	if done > 0 {
		m.changed()
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"done": done, "failed": failed})
}

// repoNames resolves names from the star list, falling back to saved metadata (already unstarred).
func (m *Module) repoNames() (map[int64]string, error) {
	out := map[int64]string{}
	metas, err := m.Store.ListGitHubStarMeta()
	if err != nil {
		return nil, err
	}
	for _, mt := range metas {
		out[mt.RepoID] = mt.FullName
	}
	stars, err := m.Store.ListGitHubStars()
	if err != nil {
		return nil, err
	}
	for _, s := range stars {
		out[s.RepoID] = s.FullName
	}
	return out, nil
}

func (m *Module) handleTags(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RepoIDs []int64  `json:"repo_ids"`
		Add     []string `json:"add"`
		Remove  []string `json:"remove"`
	}
	if !decode(w, r, &body) {
		return
	}
	names, err := m.repoNames()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	var repos []ListRepo
	for _, id := range body.RepoIDs {
		if n := names[id]; n != "" {
			repos = append(repos, ListRepo{RepoID: id, FullName: n})
		}
	}
	n, err := m.editTags(repos, body.Add, body.Remove)
	if n > 0 {
		m.changed()
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]int{"changed": n})
}

func (m *Module) handleSaveMeta(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("无效的仓库 ID"))
		return
	}
	var meta GitHubStarMeta
	if !decode(w, r, &meta) {
		return
	}
	names, err := m.repoNames()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if names[id] == "" {
		httpx.WriteErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	if len([]rune(meta.Note)) > 2000 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("备注最多 2000 字"))
		return
	}
	meta.RepoID, meta.FullName = id, names[id]
	m.metaMu.Lock()
	saved, err := m.Store.SaveGitHubStarMeta(meta)
	m.metaMu.Unlock()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed()
	httpx.WriteJSON(w, http.StatusOK, saved)
}

func (m *Module) handleLists(w http.ResponseWriter, r *http.Request) {
	lists, err := m.FetchLists(r.Context())
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": lists})
}

// handleImportLists adds each chosen list's name as a tag to its repositories (nothing is removed).
func (m *Module) handleImportLists(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs []string `json:"ids"`
	}
	if !decode(w, r, &body) {
		return
	}
	lists, err := m.fetchChosenLists(r.Context(), body.IDs)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	total := 0
	for _, l := range lists {
		n, err := m.editTags(l.Repos, []string{l.Name}, nil)
		total += n
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	if total > 0 {
		m.changed()
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]int{"changed": total})
}

// ---------------------------------------------------------------- Repository details

func repoParam(r *http.Request) (string, error) {
	owner, err := url.PathUnescape(chi.URLParam(r, "owner"))
	if err != nil {
		return "", err
	}
	name, err := url.PathUnescape(chi.URLParam(r, "name"))
	if err != nil {
		return "", err
	}
	return parseRepo(owner + "/" + name)
}

func (m *Module) handleReadme(w http.ResponseWriter, r *http.Request) {
	repo, err := repoParam(r)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	var doc struct {
		Path     string `json:"path"`
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if _, err := m.GH.DoJSON(r.Context(), http.MethodGet, "/repos/"+repo+"/readme", nil, nil, &doc); err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			httpx.WriteJSON(w, http.StatusOK, map[string]string{"path": "", "content": ""})
			return
		}
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(doc.Content, "\n", ""))
	if err != nil || doc.Encoding != "base64" {
		httpx.WriteErr(w, http.StatusBadGateway, errors.New("README 过大，请在 GitHub 上查看"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"path": doc.Path, "content": string(raw)})
}

func (m *Module) handleRelease(w http.ResponseWriter, r *http.Request) {
	repo, err := repoParam(r)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	var rel struct {
		TagName     string    `json:"tag_name"`
		Name        string    `json:"name"`
		HTMLURL     string    `json:"html_url"`
		Body        string    `json:"body"`
		PublishedAt time.Time `json:"published_at"`
	}
	if _, err := m.GH.DoJSON(r.Context(), http.MethodGet, "/repos/"+repo+"/releases/latest", nil, nil, &rel); err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			httpx.WriteJSON(w, http.StatusOK, nil)
			return
		}
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rel)
}
