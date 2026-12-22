// Package pluginhost wires the flagship's modules into the kernel plugin host
// (github.com/tp-life/workbench/extensions/plugins): host API routes into schedule, todos and notes,
// Tier 2 structured collections and blobs on the flagship module_data store, the permissions
// guarding them, reserved module IDs, and the plugin calendar source for the schedule.
package pluginhost

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/httpx"
	"dashbord/internal/moduledata"
	"dashbord/internal/store"

	modnotes "github.com/tp-life/dashbord/modules/notes"
	"github.com/tp-life/dashbord/modules/schedule"
	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/module"
)

// Flagship host permissions (registered with the kernel plugin host by Register).
const (
	PermScheduleRead  = "schedule:read"
	PermScheduleWrite = "schedule:write"
	PermTodosRead     = "todos:read"
	PermTodosWrite    = "todos:write"
	PermNotesRead     = "notes:read"
	PermNotesWrite    = "notes:write"
)

var permLabels = []struct{ id, label string }{
	{PermScheduleRead, "读取日程"},
	{PermScheduleWrite, "创建日程与插件外部日程项"},
	{PermTodosRead, "读取待办事项"},
	{PermTodosWrite, "创建、修改与删除待办事项"},
	{PermNotesRead, "搜索笔记标题（不含加密笔记正文）"},
	{PermNotesWrite, "新建笔记或向笔记追加内容"},
}

// reservedIDs are flagship module IDs plugins and connectors may not take.
var reservedIDs = []string{
	"projects", "deploy", "local", "schedule", "notes", "rss", "market", "proxyd", "tailscale", "frp",
}

// NotesAPI is the part of the notes module plugins write through.
type NotesAPI interface {
	CreateFromMarkdown(parentID, title, md string) (*modnotes.Note, error)
	Append(r *http.Request, id, md string) (*modnotes.Note, error)
}

// Host carries the flagship services the host routes use.
type Host struct {
	m      *plugins.Module
	st     *store.Store
	Notes  NotesAPI
	Blobs  *moduledata.Module
	Events *events.Bus
}

// Register declares the flagship permissions and reserved IDs, installs the host routes on m and
// returns the Host so callers can set Notes / Blobs later (before requests arrive).
func Register(m *plugins.Module, st *store.Store) *Host {
	for _, p := range permLabels {
		plugins.RegisterPermission(p.id, p.label)
	}
	plugins.ReserveIDs(reservedIDs...)
	plugins.UserAgent = "dashbord-plugin"
	h := &Host{m: m, st: st, Events: m.Events}
	m.ExternalItemsEvent = events.TypeScheduleChanged
	m.GitHubToken = func() string {
		if gs, err := st.GetGitHubSettings(); err == nil {
			return gs.Token
		}
		return ""
	}
	m.OnPurgeData = st.PurgeModuleRecords
	m.AddHostRoutes(h.routes()...)
	return h
}

func (h *Host) routes() []plugins.HostRoute {
	rt := func(method, pattern string, hf http.HandlerFunc, perms ...string) plugins.HostRoute {
		return plugins.HostRoute{Method: method, Pattern: pattern, Handler: hf, Perms: perms}
	}
	ext := func(r plugins.HostRoute) plugins.HostRoute { r.PluginsOnly = true; return r }
	return []plugins.HostRoute{
		rt(http.MethodGet, "/schedule/events", h.hostScheduleList, PermScheduleRead),
		rt(http.MethodPost, "/schedule/events", h.m.ForwardTo(http.MethodPost, "/api/schedule/events"), PermScheduleWrite),
		ext(rt(http.MethodPut, "/schedule/external/{externalId}", h.m.HandleExternalPut, PermScheduleWrite)),
		ext(rt(http.MethodDelete, "/schedule/external/{externalId}", h.m.HandleExternalDelete, PermScheduleWrite)),

		rt(http.MethodGet, "/todos", h.m.ForwardTo(http.MethodGet, "/api/schedule/todos"), PermTodosRead),
		rt(http.MethodPost, "/todos", h.m.ForwardTo(http.MethodPost, "/api/schedule/todos"), PermTodosWrite),
		rt(http.MethodPut, "/todos/{todoId}", h.forwardTodo(http.MethodPut, ""), PermTodosWrite),
		rt(http.MethodPost, "/todos/{todoId}/toggle", h.forwardTodo(http.MethodPost, "/toggle"), PermTodosWrite),
		rt(http.MethodDelete, "/todos/{todoId}", h.forwardTodo(http.MethodDelete, ""), PermTodosWrite),

		rt(http.MethodGet, "/notes", h.hostNotesSearch, PermNotesRead),
		rt(http.MethodPost, "/notes", h.hostNotesCreate, PermNotesWrite),
		rt(http.MethodPost, "/notes/{noteId}/append", h.hostNotesAppend, PermNotesWrite),

		rt(http.MethodGet, "/db/{collection}", h.hostDBQuery, plugins.PermCollections),
		rt(http.MethodGet, "/db/{collection}/{recordId}", h.hostDBGet, plugins.PermCollections),
		rt(http.MethodPut, "/db/{collection}/{recordId}", h.hostDBPut, plugins.PermCollections),
		rt(http.MethodPatch, "/db/{collection}/{recordId}", h.hostDBPatch, plugins.PermCollections),
		rt(http.MethodDelete, "/db/{collection}/{recordId}", h.hostDBDelete, plugins.PermCollections),

		rt(http.MethodPost, "/blobs", h.hostBlobPut, plugins.PermCollections),
		rt(http.MethodGet, "/blobs/{sha}", h.hostBlobGet, plugins.PermCollections),
		rt(http.MethodHead, "/blobs/{sha}", h.hostBlobHead, plugins.PermCollections),
		rt(http.MethodDelete, "/blobs/{sha}", h.hostBlobDelete, plugins.PermCollections),
	}
}

// CalendarSource exposes plugin calendar items to the schedule (enabled plugins only).
func CalendarSource(m *plugins.Module) schedule.ExternalSource { return pluginCalendar{m} }

type pluginCalendar struct{ m *plugins.Module }

func (c pluginCalendar) CalendarItems(from, to time.Time) ([]schedule.ExternalItem, error) {
	items, err := c.m.ExternalItems(from, to)
	if err != nil {
		return nil, err
	}
	out := make([]schedule.ExternalItem, 0, len(items))
	for _, it := range items {
		out = append(out, schedule.ExternalItem{
			ScheduleEvent: schedule.ScheduleEvent{
				ID: it.ID, Title: it.Title, StartAt: it.StartAt, EndAt: it.EndAt, AllDay: it.AllDay,
				RemindMinutes: it.RemindMin, Repeat: "none", RemindedAt: it.RemindedAt, CreatedAt: it.UpdatedAt, UpdatedAt: it.UpdatedAt,
			},
			Source: "plugin", Ref: it.ID, Done: it.Done,
			Link: &events.Link{Module: it.PluginID, Tab: it.LinkTab, Ref: it.LinkRef},
		})
	}
	return out, nil
}

func (c pluginCalendar) SetItemReminded(it schedule.ExternalItem, occ time.Time) error {
	return c.m.SetExternalItemReminded(it.ID, occ)
}

func (c pluginCalendar) ProjectName(string) string { return "" }

func (h *Host) forwardTodo(method, suffix string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := plugins.URLParam(r, "todoId")
		if err != nil || !plugins.ValidExternalID(id) {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("待办 ID 不合法"))
			return
		}
		h.m.Forward(w, r, method, "/api/schedule/todos/"+url.PathEscape(id)+suffix, nil)
	}
}

func (h *Host) hostScheduleList(w http.ResponseWriter, r *http.Request) {
	q := url.Values{}
	q.Set("from", r.URL.Query().Get("from"))
	q.Set("to", r.URL.Query().Get("to"))
	h.m.Forward(w, r, http.MethodGet, "/api/schedule/occurrences", q)
}

// ---------------------------------------------------------------- notes

type noteMeta struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	ParentID string    `json:"parent_id"`
	Locked   bool      `json:"locked"`
	Updated  time.Time `json:"updated_at"`
}

func (h *Host) hostNotesSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	list, err := h.st.NotesStore().ListNotes("")
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	out := []noteMeta{}
	for _, n := range list {
		if q != "" && !strings.Contains(strings.ToLower(n.Title), q) {
			continue
		}
		out = append(out, noteMeta{ID: n.ID, Title: n.Title, ParentID: n.ParentID, Locked: n.Locked, Updated: n.UpdatedAt})
		if len(out) >= 50 {
			break
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"notes": out})
}

func (h *Host) hostNotesCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ParentID string `json:"parent_id"`
		Title    string `json:"title"`
		Markdown string `json:"markdown"`
	}
	if err := plugins.Decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if h.Notes == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("笔记模块不可用"))
		return
	}
	if in.ParentID != "" {
		if anc, err := h.st.NotesStore().FindLockedAncestor(in.ParentID); err == nil && anc != nil {
			httpx.WriteErr(w, http.StatusLocked, errors.New("上级笔记已加密锁定，插件不能在其下写入"))
			return
		}
	}
	n, err := h.Notes.CreateFromMarkdown(in.ParentID, plugins.Clip(strings.TrimSpace(in.Title), 200), in.Markdown)
	if err != nil {
		if errors.Is(err, module.ErrModuleDisabled) {
			httpx.WriteJSON(w, http.StatusConflict, map[string]any{"error": "module_disabled", "module": "notes"})
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, noteMeta{ID: n.ID, Title: n.Title, ParentID: n.ParentID, Locked: n.Locked, Updated: n.UpdatedAt})
}

func (h *Host) hostNotesAppend(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Markdown string `json:"markdown"`
	}
	if err := plugins.Decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if h.Notes == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("笔记模块不可用"))
		return
	}
	id, err := plugins.URLParam(r, "noteId")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	n, err := h.st.NotesStore().GetNote(id)
	if errors.Is(err, modnotes.ErrNotFound) || errors.Is(err, store.ErrNotFound) {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("笔记不存在"))
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if n.DeletedAt != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("笔记在回收站中，插件不能写入"))
		return
	}
	// Never use the browser's unlock session on behalf of a plugin.
	if n.Locked {
		httpx.WriteErr(w, http.StatusLocked, errors.New("笔记已加密锁定，插件不能写入"))
		return
	}
	if anc, err := h.st.NotesStore().FindLockedAncestor(n.ParentID); err == nil && anc != nil {
		httpx.WriteErr(w, http.StatusLocked, errors.New("上级笔记已加密锁定，插件不能写入"))
		return
	}
	out, err := h.Notes.Append(nil, id, in.Markdown)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, noteMeta{ID: out.ID, Title: out.Title, ParentID: out.ParentID, Locked: out.Locked, Updated: out.UpdatedAt})
}

// ---------------------------------------------------------------- Tier 2 structured collections & blobs

func (h *Host) notifyModuleDataChanged(r *http.Request, pluginID, collection, recordID string) {
	if h.Blobs != nil {
		h.Blobs.NotifyRecordChanged(r, pluginID, collection, recordID)
		return
	}
	if h.Events == nil {
		return
	}
	key := collection
	if recordID != "" {
		key = collection + "/" + recordID
	}
	h.Events.Publish(events.Event{
		Type:    events.TypeModuleDataChanged,
		Source:  "plugins",
		Summary: "更新结构化集合 " + pluginID + "/" + collection,
		Payload: events.PluginChange{
			ID:     pluginID,
			Keys:   []string{key},
			Source: "local",
			Origin: r.Header.Get("X-Dashbord-Tab"),
		},
	})
}

func (h *Host) hostDBQuery(w http.ResponseWriter, r *http.Request) {
	p := plugins.PluginFrom(r)
	col, err := plugins.URLParam(r, "collection")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	rq := moduledata.ParseRecordQueryFromHTTP(r, p.ID, col, p.HasPerm(plugins.PermStorageSecret))
	items, total, err := h.st.QueryModuleRecords(rq)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (h *Host) hostDBGet(w http.ResponseWriter, r *http.Request) {
	p := plugins.PluginFrom(r)
	col, err := plugins.URLParam(r, "collection")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	recID, err := plugins.URLParam(r, "recordId")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	rec, err := h.st.GetModuleRecord(p.ID, col, recID, p.HasPerm(plugins.PermStorageSecret))
	if errors.Is(err, store.ErrNotFound) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"exists": false, "record": nil})
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"exists": true, "record": rec})
}

func (h *Host) hostDBPut(w http.ResponseWriter, r *http.Request) {
	p := plugins.PluginFrom(r)
	col, err := plugins.URLParam(r, "collection")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	recID, err := plugins.URLParam(r, "recordId")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	var in store.ModuleRecordInput
	if err := plugins.Decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if len(in.Secrets) > 0 && !p.HasPerm(plugins.PermStorageSecret) {
		httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("插件未获得 %s 权限，不能保存加密字段", plugins.PermStorageSecret))
		return
	}
	in.ModuleID = p.ID
	in.Collection = col
	in.ID = recID
	rec, err := h.st.PutModuleRecord(in, p.HasPerm(plugins.PermStorageSecret))
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, store.ErrModuleRecordQuota) || errors.Is(err, store.ErrModuleRecordTooLarge) {
			code = http.StatusRequestEntityTooLarge
		}
		httpx.WriteErr(w, code, err)
		return
	}
	h.notifyModuleDataChanged(r, p.ID, col, recID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"record": rec})
}

func (h *Host) hostDBPatch(w http.ResponseWriter, r *http.Request) {
	p := plugins.PluginFrom(r)
	col, err := plugins.URLParam(r, "collection")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	recID, err := plugins.URLParam(r, "recordId")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	var in store.ModuleRecordPatch
	if err := plugins.Decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if (len(in.Secrets) > 0 || len(in.ClearSecrets) > 0) && !p.HasPerm(plugins.PermStorageSecret) {
		httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("插件未获得 %s 权限，不能修改加密字段", plugins.PermStorageSecret))
		return
	}
	in.ModuleID = p.ID
	in.Collection = col
	in.ID = recID
	rec, err := h.st.PatchModuleRecord(in, p.HasPerm(plugins.PermStorageSecret))
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, store.ErrModuleRecordQuota) || errors.Is(err, store.ErrModuleRecordTooLarge) {
			code = http.StatusRequestEntityTooLarge
		}
		httpx.WriteErr(w, code, err)
		return
	}
	h.notifyModuleDataChanged(r, p.ID, col, recID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"record": rec})
}

func (h *Host) hostDBDelete(w http.ResponseWriter, r *http.Request) {
	p := plugins.PluginFrom(r)
	col, err := plugins.URLParam(r, "collection")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	recID, err := plugins.URLParam(r, "recordId")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	deleted, err := h.st.DeleteModuleRecord(p.ID, col, recID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if deleted {
		h.notifyModuleDataChanged(r, p.ID, col, recID)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
}

func (h *Host) hostBlobPut(w http.ResponseWriter, r *http.Request) {
	if h.Blobs == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("Blob 存储底座未就绪"))
		return
	}
	h.Blobs.HandleBlobUploadHTTP(w, r, plugins.PluginFrom(r).ID)
}

func (h *Host) hostBlobGet(w http.ResponseWriter, r *http.Request) {
	if h.Blobs == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("Blob 存储底座未就绪"))
		return
	}
	sha, err := plugins.URLParam(r, "sha")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	h.Blobs.HandleBlobGetHTTP(w, r, sha)
}

func (h *Host) hostBlobHead(w http.ResponseWriter, r *http.Request) {
	if h.Blobs == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	sha, err := plugins.URLParam(r, "sha")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	meta, ok := h.Blobs.HasBlob(r.Context(), sha, r.URL.Query().Get("remote") == "1")
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if meta.MIME != "" {
		w.Header().Set("Content-Type", meta.MIME)
	}
	w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
	w.WriteHeader(http.StatusOK)
}

func (h *Host) hostBlobDelete(w http.ResponseWriter, r *http.Request) {
	if h.Blobs == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("Blob 存储底座未就绪"))
		return
	}
	sha, err := plugins.URLParam(r, "sha")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := h.Blobs.DeleteBlob(sha); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}
