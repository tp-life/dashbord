// Package warnings implements the workbench self-warning ("自我警示") capability.
// Warnings are always available (not gated by feature switches) and have their own
// independent sync module ("warnings").
package warnings

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"

	"github.com/go-chi/chi/v5"

	notescontract "dashbord/modules/notes/contract"
)

// Module implements module.Module (KindSystem: always available, no standalone rail entry).
type Module struct {
	st     *Store
	Events *events.Bus
}

// New creates the warnings module bound to the host kernel's *wbstore.Store.
func New(wb *wbstore.Store) *Module { return NewWithStore(NewStore(wb)) }

// NewWithStore creates the warnings module with a pre-configured *Store.
func NewWithStore(st *Store) *Module { return &Module{st: st} }

// Store returns the warnings module's store.
func (m *Module) Store() *Store { return m.st }

// Migrations declares the SQLite schema for standalone workbench hosts.
func (m *Module) Migrations() []module.Migration { return Migrations() }

// SyncAdapter returns the warnings module's multi-device sync adapter.
func (m *Module) SyncAdapter() syncer.Adapter { return NewWarningsAdapter(m.st) }

func (m *Module) ID() string   { return "warnings" }
func (m *Module) Close() error { return nil }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID: m.ID(), Title: "自我警示", Description: "首页常驻警示、再犯追踪与场景提醒", Kind: module.KindSystem, Enabled: true, State: "ok",
		Subscribes: []string{notescontract.EventPurged, notescontract.EventRefsChanged},
		Consumes:   []module.ConsumedCapability{{ID: notescontract.MetaV1.ID, Optional: true}},
	}
}

func (m *Module) Mount(r chi.Router) {
	r.Get("/warnings", m.handleList)
	r.Post("/warnings", m.handleCreate)
	r.Get("/warnings/{id}", m.handleGet)
	r.Patch("/warnings/{id}", m.handlePatch)
	r.Post("/warnings/{id}/events", m.handleAddEvent)
	r.Delete("/warnings/{id}", m.handleDelete)
	r.Post("/warnings/{id}/detach", m.handleDetach)
}

func (m *Module) changed(summary string) {
	if m.Events != nil {
		m.Events.Publish(events.Event{
			Type:    TypeWarningsChanged,
			Source:  m.ID(),
			Summary: summary,
		})
	}
}

// DetachNote converts all warnings sourced from noteID into independent manual warnings.
func (m *Module) DetachNote(noteID string, emitSync bool) {
	if m == nil || m.st == nil || noteID == "" {
		return
	}
	if err := m.st.DetachWarningsByNote(noteID, emitSync); err == nil {
		m.changed("来源笔记已删除，警示转为独立警示")
	}
}

// GetSummaryForRender returns warning text and level for rendering published notes.
func (m *Module) GetSummaryForRender(id string) (text, level, status string, ok bool) {
	if m == nil || m.st == nil {
		return "", "", "", false
	}
	w, err := m.st.GetWarning(id)
	if err != nil {
		return "", "", "", false
	}
	return w.Text, w.Level, w.Status, true
}

func (m *Module) handleList(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	scene := strings.TrimSpace(r.URL.Query().Get("scene"))
	list, err := m.st.ListWarnings(status, scene)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"warnings": list})
}

func (m *Module) handleGet(w http.ResponseWriter, r *http.Request) {
	item, err := m.st.GetWarning(chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("警示不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, item)
}

func (m *Module) handleCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text         string   `json:"text"`
		Detail       string   `json:"detail"`
		Level        string   `json:"level"`
		Scenes       []string `json:"scenes"`
		SourceKind   string   `json:"source_kind"`
		SourceNoteID string   `json:"source_note_id"`
		SortOrder    int      `json:"sort"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请求格式不正确"))
		return
	}
	if in.SourceNoteID != "" && in.SourceKind == "" {
		in.SourceKind = WarningSourceNote
	}
	created, err := m.st.CreateWarning(Warning{
		Text:         in.Text,
		Detail:       in.Detail,
		Level:        in.Level,
		Scenes:       in.Scenes,
		SourceKind:   in.SourceKind,
		SourceNoteID: in.SourceNoteID,
		SortOrder:    in.SortOrder,
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("新建警示")
	httpx.WriteJSON(w, http.StatusOK, created)
}

func (m *Module) handlePatch(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&raw); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请求格式不正确"))
		return
	}
	var p WarningPatch
	if v, ok := raw["text"]; ok {
		var s string
		if json.Unmarshal(v, &s) == nil {
			p.Text = &s
		}
	}
	if v, ok := raw["detail"]; ok {
		var s string
		if json.Unmarshal(v, &s) == nil {
			p.Detail = &s
		}
	}
	if v, ok := raw["level"]; ok {
		var s string
		if json.Unmarshal(v, &s) == nil {
			p.Level = &s
		}
	}
	if v, ok := raw["scenes"]; ok {
		var sc []string
		if json.Unmarshal(v, &sc) == nil {
			p.Scenes = sc
			p.HasScenes = true
		}
	}
	if v, ok := raw["sort"]; ok {
		var n int
		if json.Unmarshal(v, &n) == nil {
			p.SortOrder = &n
		}
	}
	updated, err := m.st.UpdateWarning(id, p)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("警示不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("更新警示")
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (m *Module) handleAddEvent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Kind        string     `json:"kind"`
		Note        string     `json:"note"`
		PausedUntil *time.Time `json:"paused_until"`
		PauseDays   int        `json:"pause_days"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请求格式不正确"))
		return
	}
	if in.Kind == WarningEventPause && in.PausedUntil == nil && in.PauseDays > 0 {
		t := time.Now().UTC().Add(time.Duration(in.PauseDays) * 24 * time.Hour)
		in.PausedUntil = &t
	}
	updated, ev, err := m.st.AddWarningEvent(id, in.Kind, in.Note, in.PausedUntil)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("警示不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("更新警示状态")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"warning": updated, "event": ev})
}

func (m *Module) handleDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	cur, err := m.st.GetWarning(id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("警示不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	// Warnings sourced from a note cannot be deleted from Home unless ?from_note=1 is passed.
	if cur.SourceKind == WarningSourceNote && r.URL.Query().Get("from_note") != "1" {
		httpx.WriteJSON(w, http.StatusConflict, map[string]any{
			"error":          "note_sourced_warning",
			"message":        "来自笔记的警示请在对应笔记中删除警示块，或在首页点击「解除」",
			"source_note_id": cur.SourceNoteID,
		})
		return
	}
	if err := m.st.DeleteWarning(id); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("删除警示")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleDetach(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	updated, err := m.st.DetachWarning(id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("警示不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("警示已转为独立警示")
	httpx.WriteJSON(w, http.StatusOK, updated)
}
