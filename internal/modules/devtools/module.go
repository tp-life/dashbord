package devtools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"dashbord/internal/ai"
	"dashbord/internal/events"
	"dashbord/internal/ghkit"
	"dashbord/internal/module"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// Module implements the Devtools built-in module ("开发": HTTP Debugger + GitHub Inbox).
type Module struct {
	Store         *store.Store
	Events        *events.Bus
	AI            *ai.Service
	ProxyResolver func(ctx context.Context) (string, error)
	GH            *ghkit.Client
	// PublicOnly, when it returns true, restricts the HTTP debugger to public addresses (server
	// profile without the net.private capability).
	PublicOnly func() bool

	stopMu sync.Mutex
	stop   chan struct{}
	done   chan struct{}
}

func New(st *store.Store, bus *events.Bus, aiSvc *ai.Service) *Module {
	return &Module{
		Store:  st,
		Events: bus,
		AI:     aiSvc,
		GH:     ghkit.NewClient(ghkit.NewAuth(st)),
	}
}

func (m *Module) ID() string { return "devtools" }

func (m *Module) emitChanged() {
	if m.Events != nil {
		m.Events.Publish(events.Event{
			Type:     events.TypeDevtoolsChanged,
			Source:   m.ID(),
			Severity: events.SeverityInfo,
			Summary:  "devtools updated",
		})
	}
}

// Start runs the GitHub Inbox background poller (10-minute default interval, idempotent).
func (m *Module) Start() {
	m.stopMu.Lock()
	if m.stop != nil {
		m.stopMu.Unlock()
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	m.stop, m.done = stop, done
	m.stopMu.Unlock()

	go func() {
		defer close(done)
		first := time.NewTimer(25 * time.Second)
		defer first.Stop()
		select {
		case <-stop:
			return
		case <-first.C:
		}
		interval := 10 * time.Minute
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			snap, _ := FetchGitHubInbox(ctx, m.Store, m.GH)
			cancel()
			if snap != nil && snap.PollInterval >= 60 {
				d := time.Duration(snap.PollInterval) * time.Second
				if d > interval {
					interval = d
				}
			}
			m.emitChanged()
			t := time.NewTimer(interval)
			select {
			case <-stop:
				t.Stop()
				return
			case <-t.C:
			}
		}
	}()
}

func (m *Module) Stop() {
	m.stopMu.Lock()
	stop, done := m.stop, m.done
	m.stop, m.done = nil, nil
	m.stopMu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
}

func (m *Module) Close() error {
	m.Stop()
	return nil
}

func (m *Module) cachedInbox() *InboxSnapshot {
	if c, err := m.Store.GetDevtoolsGitHubCache(ghCacheInboxKey); err == nil && c != nil {
		var snap InboxSnapshot
		if json.Unmarshal([]byte(c.PayloadJSON), &snap) == nil {
			return &snap
		}
	}
	return &InboxSnapshot{Items: []InboxItem{}}
}

func (m *Module) Summary(_ context.Context) (module.Summary, error) {
	snap := m.cachedInbox()
	headline := fmt.Sprintf("%d 条未读 · %d 个待 review", snap.UnreadNotifs, snap.ReviewCount)
	return module.Summary{
		ModuleID:  m.ID(),
		Title:     "开发",
		Kind:      module.KindBuiltin,
		State:     module.ToneOK,
		Headline:  headline,
		UpdatedAt: time.Now().UTC(),
		Metrics: []module.Metric{
			{Key: "unread", Label: "未读通知", Value: strconv.Itoa(snap.UnreadNotifs)},
			{Key: "review", Label: "待 Review", Value: strconv.Itoa(snap.ReviewCount)},
			{Key: "my_pr", Label: "我的 PR", Value: strconv.Itoa(snap.MyPRCount)},
		},
	}, nil
}

func (m *Module) Mount(r chi.Router) {
	r.Route("/devtools", func(r chi.Router) {
		// HTTP Debugger collections / folders / requests / envs / vars / history
		r.Get("/http/workspace", m.handleWorkspace)
		r.Post("/http/collections", m.handleSaveCollection)
		r.Put("/http/collections/{id}", m.handleSaveCollection)
		r.Delete("/http/collections/{id}", m.handleDeleteCollection)
		r.Post("/http/folders", m.handleSaveFolder)
		r.Delete("/http/folders/{id}", m.handleDeleteFolder)
		r.Post("/http/requests", m.handleSaveRequest)
		r.Put("/http/requests/{id}", m.handleSaveRequest)
		r.Delete("/http/requests/{id}", m.handleDeleteRequest)
		r.Post("/http/envs", m.handleSaveEnv)
		r.Put("/http/envs/{id}", m.handleSaveEnv)
		r.Delete("/http/envs/{id}", m.handleDeleteEnv)
		r.Post("/http/vars", m.handleSaveVar)
		r.Put("/http/vars/{id}", m.handleSaveVar)
		r.Delete("/http/vars/{id}", m.handleDeleteVar)
		r.Post("/http/send", m.handleSend)
		r.Post("/http/import-curl", m.handleImportCurl)
		r.Post("/http/export-code", m.handleExportCode)
		r.Get("/http/history", m.handleListHistory)
		r.Delete("/http/history", m.handleClearHistory)

		// GitHub Inbox
		r.Get("/github/inbox", m.handleGitHubInbox)
		r.Post("/github/refresh", m.handleGitHubRefresh)
		r.Post("/github/notifications/{id}/read", m.handleMarkNotifRead)
		r.Post("/github/release-summary", m.handleReleaseSummary)
		r.Get("/github/settings", m.handleGetGHSettings)
		r.Put("/github/settings", m.handlePutGHSettings)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (m *Module) handleWorkspace(w http.ResponseWriter, r *http.Request) {
	cols, _ := m.Store.ListDevtoolsCollections(false)
	folders, _ := m.Store.ListDevtoolsFolders("")
	reqs, _ := m.Store.ListDevtoolsRequests("")
	envs, _ := m.Store.ListDevtoolsEnvs()
	vars, _ := m.Store.ListDevtoolsVars("", "", false)
	hist, _ := m.Store.ListDevtoolsHistory(50)
	writeJSON(w, http.StatusOK, map[string]any{
		"collections": cols,
		"folders":     folders,
		"requests":    reqs,
		"envs":        envs,
		"vars":        vars,
		"history":     hist,
	})
}

func (m *Module) handleSaveCollection(w http.ResponseWriter, r *http.Request) {
	var body store.DevtoolsCollection
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if id := chi.URLParam(r, "id"); id != "" {
		body.ID = id
	}
	saved, err := m.Store.SaveDevtoolsCollection(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteCollection(w http.ResponseWriter, r *http.Request) {
	if err := m.Store.DeleteDevtoolsCollection(chi.URLParam(r, "id")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleSaveFolder(w http.ResponseWriter, r *http.Request) {
	var body store.DevtoolsFolder
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	saved, err := m.Store.SaveDevtoolsFolder(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteFolder(w http.ResponseWriter, r *http.Request) {
	if err := m.Store.DeleteDevtoolsFolder(chi.URLParam(r, "id")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleSaveRequest(w http.ResponseWriter, r *http.Request) {
	var body store.DevtoolsRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if id := chi.URLParam(r, "id"); id != "" {
		body.ID = id
		// If client kept auth secret blank when has_secret is true, retain existing stored secret!
		if body.Auth.Secret == "" && body.Auth.HasSecret {
			body.Auth.Secret = m.Store.GetDevtoolsSecret(id, "auth_secret")
		}
	}
	saved, err := m.Store.SaveDevtoolsRequest(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	saved.Auth.Secret = ""
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteRequest(w http.ResponseWriter, r *http.Request) {
	if err := m.Store.DeleteDevtoolsRequest(chi.URLParam(r, "id")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleSaveEnv(w http.ResponseWriter, r *http.Request) {
	var body store.DevtoolsEnv
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if id := chi.URLParam(r, "id"); id != "" {
		body.ID = id
	}
	saved, err := m.Store.SaveDevtoolsEnv(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteEnv(w http.ResponseWriter, r *http.Request) {
	if err := m.Store.DeleteDevtoolsEnv(chi.URLParam(r, "id")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleSaveVar(w http.ResponseWriter, r *http.Request) {
	var body store.DevtoolsVar
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if id := chi.URLParam(r, "id"); id != "" {
		body.ID = id
		if body.Secret && body.Value == "" && body.HasSecret {
			body.Value = m.Store.GetDevtoolsSecret(id, "var_value")
		}
	}
	saved, err := m.Store.SaveDevtoolsVar(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if saved.Secret {
		saved.Value = ""
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteVar(w http.ResponseWriter, r *http.Request) {
	if err := m.Store.DeleteDevtoolsVar(chi.URLParam(r, "id")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleSend(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Request store.DevtoolsRequest `json:"request"`
		EnvID   string                `json:"env_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	req := body.Request
	if req.ID != "" && req.Auth.Secret == "" && req.Auth.HasSecret {
		req.Auth.Secret = m.Store.GetDevtoolsSecret(req.ID, "auth_secret")
	}

	var colAuth *store.DevtoolsAuth
	var colHeaders []store.DevtoolsKV
	if req.CollectionID != "" {
		if col, err := m.Store.GetDevtoolsCollection(req.CollectionID, true); err == nil {
			colAuth = &col.Auth
			colHeaders = col.DefaultHeaders
		}
	}

	gVars, _ := m.Store.ListDevtoolsVars("global", "", true)
	var eVars, cVars []store.DevtoolsVar
	if body.EnvID != "" {
		eVars, _ = m.Store.ListDevtoolsVars("env", body.EnvID, true)
	}
	if req.CollectionID != "" {
		cVars, _ = m.Store.ListDevtoolsVars("collection", req.CollectionID, true)
	}
	vars := ResolveVars(gVars, eVars, cVars, nil)

	proxyURL := ""
	if m.ProxyResolver != nil {
		if pu, err := m.ProxyResolver(r.Context()); err == nil {
			proxyURL = pu
		}
	}
	ctx := r.Context()
	if m.PublicOnly != nil && m.PublicOnly() {
		ctx = WithPublicOnly(ctx)
	}
	resp, err := SendHTTPRequest(ctx, req, colAuth, colHeaders, vars, proxyURL)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	// Record local-only history (redact auth secret!)
	safeReq := req
	safeReq.Auth.Secret = ""
	rawReq, _ := json.Marshal(safeReq)
	_ = m.Store.AddDevtoolsHistory(store.DevtoolsHistoryEntry{
		Method:      req.Method,
		URL:         req.URL,
		RequestJSON: string(rawReq),
		StatusCode:  resp.StatusCode,
		DurationMs:  resp.Timing.TotalMs,
		SizeBytes:   resp.SizeBytes,
		Error:       resp.Error,
	})
	writeJSON(w, http.StatusOK, resp)
}

func (m *Module) handleImportCurl(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Command string `json:"command"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	req, err := ParseCurl(body.Command)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, req)
}

func (m *Module) handleExportCode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Request store.DevtoolsRequest `json:"request"`
		Format  string                `json:"format"` // curl | go
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if body.Format == "go" {
		code, err := ExportGoNetHTTP(body.Request)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"code": code})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"code": ExportCurl(body.Request)})
}

func (m *Module) handleListHistory(w http.ResponseWriter, r *http.Request) {
	items, _ := m.Store.ListDevtoolsHistory(100)
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (m *Module) handleClearHistory(w http.ResponseWriter, r *http.Request) {
	_ = m.Store.ClearDevtoolsHistory()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------- GitHub Inbox Handlers

func (m *Module) handleGitHubInbox(w http.ResponseWriter, r *http.Request) {
	snap := m.cachedInbox()
	if snap.FetchedAt == 0 {
		if fresh, err := FetchGitHubInbox(r.Context(), m.Store, m.GH); err == nil {
			snap = fresh
		}
	}
	writeJSON(w, http.StatusOK, snap)
}

func (m *Module) handleGitHubRefresh(w http.ResponseWriter, r *http.Request) {
	snap, err := FetchGitHubInbox(r.Context(), m.Store, m.GH)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, snap)
}

func (m *Module) handleMarkNotifRead(w http.ResponseWriter, r *http.Request) {
	threadID := chi.URLParam(r, "id")
	if _, err := m.GH.DoJSON(r.Context(), http.MethodPatch, "/notifications/threads/"+threadID, nil, nil, nil); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	// Refresh cached snapshot unread state locally
	snap := m.cachedInbox()
	for i := range snap.Items {
		if snap.Items[i].ID == threadID && snap.Items[i].Unread {
			snap.Items[i].Unread = false
			if snap.UnreadNotifs > 0 {
				snap.UnreadNotifs--
			}
		}
	}
	if raw, err := json.Marshal(snap); err == nil {
		_ = m.Store.SaveDevtoolsGitHubCache(store.DevtoolsGitHubCache{Key: ghCacheInboxKey, PayloadJSON: string(raw), PollInterval: snap.PollInterval})
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleReleaseSummary(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Repo string `json:"repo"`
		Tag  string `json:"tag"`
		Body string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Body) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 Release Notes 内容"})
		return
	}
	txt, err := SummarizeReleaseNotes(r.Context(), m.AI, body.Repo, body.Tag, body.Body)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"summary": txt})
}

func (m *Module) handleGetGHSettings(w http.ResponseWriter, r *http.Request) {
	cfg, _ := m.Store.GetDevtoolsGitHubSettings()
	writeJSON(w, http.StatusOK, cfg)
}

func (m *Module) handlePutGHSettings(w http.ResponseWriter, r *http.Request) {
	var cfg store.DevtoolsGitHubSettings
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := m.Store.SaveDevtoolsGitHubSettings(cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, cfg)
}
