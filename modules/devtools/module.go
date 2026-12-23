// Package devtools is the standalone reusable "开发" (API / SSE / WebSocket debugger) Workbench module.
package devtools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"

	githubcontract "dashbord/modules/github/contract"
)

// Module implements module.Module, module.Migrator, module.Summarizer, and syncer.Provider.
type Module struct {
	Store         *Store
	Events        *events.Bus
	ProxyResolver func(ctx context.Context) (string, error)
	// PublicOnly, when it returns true, restricts the HTTP/WS debugger to public addresses
	// (server profile without the net.private capability).
	PublicOnly func() bool
	// Broker reaches github to restore settings pre-split snapshots still carry
	// (github.restore_legacy_settings.v1); nil skips those records.
	Broker *broker.Broker
}

func New(wb *wbstore.Store) *Module {
	return NewWithStore(NewStore(wb))
}

func NewWithStore(st *Store) *Module {
	return &Module{
		Store: st,
	}
}

func (m *Module) ID() string                     { return "devtools" }
func (m *Module) Migrations() []module.Migration { return Migrations() }

// SyncAdapter returns the "devtools" sync adapter; legacy github_settings records in old snapshots
// are handed to github through the broker.
func (m *Module) SyncAdapter() syncer.Adapter {
	a := NewDevtoolsAdapter(m.Store)
	if b := m.Broker; b != nil {
		a.LegacyGitHubRestore = func(payload json.RawMessage) error {
			_, err := githubcontract.RestoreLegacySettingsV1.Invoke(context.Background(), b, m.ID(), githubcontract.RestoreLegacySettingsReq{Payload: payload})
			return err
		}
	}
	return a
}

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "开发",
		Description:     "HTTP / SSE / WebSocket 接口调试工作台，支持集合、环境变量、Postman/OpenAPI 导入与多端加密同步",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Consumes:        []module.ConsumedCapability{{ID: githubcontract.RestoreLegacySettingsV1.ID, Optional: true}},
	}
}

func (m *Module) emitChanged() {
	if m.Events != nil {
		m.Events.Publish(events.Event{
			Type:     TypeDevtoolsChanged,
			Source:   m.ID(),
			Severity: events.SeverityInfo,
			Summary:  "devtools updated",
		})
	}
}

func (m *Module) Close() error { return nil }

func (m *Module) Summary(_ context.Context) (module.Summary, error) {
	cols, err := m.Store.ListDevtoolsCollections(false)
	if err != nil {
		return module.Summary{}, err
	}
	reqs, err := m.Store.ListDevtoolsRequests("")
	if err != nil {
		return module.Summary{}, err
	}
	return module.Summary{
		ModuleID:  m.ID(),
		Title:     "开发",
		Kind:      module.KindBuiltin,
		State:     module.ToneOK,
		Headline:  fmt.Sprintf("%d 个集合 · %d 个请求", len(cols), len(reqs)),
		UpdatedAt: time.Now().UTC(),
		Metrics: []module.Metric{
			{Key: "collections", Label: "集合", Value: strconv.Itoa(len(cols))},
			{Key: "requests", Label: "请求", Value: strconv.Itoa(len(reqs))},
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
		r.Post("/http/stream", m.handleStream)
		r.Post("/http/requests/{id}/duplicate", m.handleDuplicateRequest)
		r.Get("/ws/session", m.handleWSSession)
		r.Post("/import", m.handleImport)
		r.Post("/http/import-curl", m.handleImportCurl)
		r.Post("/http/export-code", m.handleExportCode)
		r.Get("/http/history", m.handleListHistory)
		r.Delete("/http/history", m.handleClearHistory)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	httpx.WriteJSON(w, status, v)
}

func (m *Module) handleWorkspace(w http.ResponseWriter, _ *http.Request) {
	cols, _ := m.Store.ListDevtoolsCollections(false)
	folders, _ := m.Store.ListDevtoolsFolders("")
	reqs, _ := m.Store.ListDevtoolsRequests("")
	envs, _ := m.Store.ListDevtoolsEnvs()
	vars, _ := m.Store.ListDevtoolsVars("", "", false)
	hist, _ := m.Store.ListDevtoolsHistory(200)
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
	var body DevtoolsCollection
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if id := chi.URLParam(r, "id"); id != "" {
		body.ID = id
		// A blank secret with has_secret set means "unchanged".
		if body.Auth.Secret == "" && body.Auth.HasSecret {
			body.Auth.Secret = m.Store.GetDevtoolsSecret(id, "auth_secret")
		}
	}
	saved, err := m.Store.SaveDevtoolsCollection(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	saved.Auth.Secret = ""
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
	var body DevtoolsFolder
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
	var body DevtoolsRequest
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
	var body DevtoolsEnv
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
	var body DevtoolsVar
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

// sendContext is everything besides the request itself that takes part in sending it.
type sendContext struct {
	ctx        context.Context
	req        DevtoolsRequest
	colAuth    *DevtoolsAuth
	colHeaders []DevtoolsKV
	vars       map[string]string
	proxyURL   string
}

// prepare loads the stored secret, collection defaults, variables and the proxy for req.
func (m *Module) prepare(ctx context.Context, req DevtoolsRequest, envID string) (sendContext, error) {
	sc := sendContext{ctx: ctx, req: req}
	if req.ID != "" && req.Auth.Secret == "" && req.Auth.HasSecret {
		sc.req.Auth.Secret = m.Store.GetDevtoolsSecret(req.ID, "auth_secret")
	}
	var eVars, cVars []DevtoolsVar
	gVars, err := m.Store.ListDevtoolsVars("global", "", true)
	if err != nil {
		return sc, err
	}
	if envID != "" {
		if eVars, err = m.Store.ListDevtoolsVars("env", envID, true); err != nil {
			return sc, err
		}
	}
	if req.CollectionID != "" {
		if col, err := m.Store.GetDevtoolsCollection(req.CollectionID, true); err == nil {
			sc.colAuth, sc.colHeaders = &col.Auth, col.DefaultHeaders
		}
		if cVars, err = m.Store.ListDevtoolsVars("collection", req.CollectionID, true); err != nil {
			return sc, err
		}
	}
	sc.vars = ResolveVars(gVars, eVars, cVars, nil)
	if req.Options.UseProxy && m.ProxyResolver != nil {
		if pu, err := m.ProxyResolver(ctx); err == nil {
			sc.proxyURL = pu
		}
	}
	if m.PublicOnly != nil && m.PublicOnly() {
		sc.ctx = WithPublicOnly(ctx)
	}
	return sc, nil
}

type sendBody struct {
	Request DevtoolsRequest `json:"request"`
	EnvID   string          `json:"env_id"`
}

// addHistory records a request in the local-only history, without its secret.
func (m *Module) addHistory(req DevtoolsRequest, status, size int, ms int64, errMsg string) {
	req.Auth.Secret = ""
	raw, _ := json.Marshal(req)
	_ = m.Store.AddDevtoolsHistory(DevtoolsHistoryEntry{
		Kind: req.Kind, Method: req.Method, URL: req.URL, RequestJSON: string(raw),
		StatusCode: status, DurationMs: ms, SizeBytes: size, Error: errMsg,
	})
}

// handleStream sends a request and answers with NDJSON lines: for a text/event-stream response
// {"type":"head"}, one {"type":"event"} per event and {"type":"done"}; otherwise only "done".
func (m *Module) handleStream(w http.ResponseWriter, r *http.Request) {
	var body sendBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	sc, err := m.prepare(r.Context(), body.Request, body.EnvID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	rc := http.NewResponseController(w)
	enc := json.NewEncoder(w)
	line := func(v map[string]any) error {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Accel-Buffering", "no")
		if err := enc.Encode(v); err != nil {
			return err
		}
		return rc.Flush()
	}
	resp, err := sendHTTP(sc.ctx, sc.req, sc.colAuth, sc.colHeaders, sc.vars, sc.proxyURL, &StreamSink{
		Head:  func(head *SendResponse) error { return line(map[string]any{"type": "head", "response": head}) },
		Event: func(ev SSEEvent) error { return line(map[string]any{"type": "event", "event": ev}) },
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	m.addHistory(sc.req, resp.StatusCode, resp.SizeBytes, resp.Timing.TotalMs, resp.Error)
	_ = line(map[string]any{"type": "done", "response": resp})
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
		Request DevtoolsRequest `json:"request"`
		EnvID   string          `json:"env_id"`
		Format  string          `json:"format"` // curl | go
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	sc, err := m.prepare(r.Context(), body.Request, body.EnvID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	res, err := resolveRequest(sc.req, sc.colAuth, sc.colHeaders, sc.vars)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	code := ""
	if body.Format == "go" {
		if code, err = ExportGoNetHTTP(res, sc.req.Options); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	} else {
		code = ExportCurl(res, sc.req.Options)
	}
	writeJSON(w, http.StatusOK, map[string]any{"code": code, "missing_vars": res.Missing})
}

func (m *Module) handleDuplicateRequest(w http.ResponseWriter, r *http.Request) {
	dup, err := m.Store.DuplicateDevtoolsRequest(chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	dup.Auth.Secret = ""
	m.emitChanged()
	writeJSON(w, http.StatusOK, dup)
}

func (m *Module) handleListHistory(w http.ResponseWriter, _ *http.Request) {
	items, _ := m.Store.ListDevtoolsHistory(200)
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (m *Module) handleClearHistory(w http.ResponseWriter, _ *http.Request) {
	_ = m.Store.ClearDevtoolsHistory()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
