// Package pluginhost wires the flagship's modules into the kernel plugin host
// (github.com/tp-life/workbench/extensions/plugins): host API routes into schedule, todos and notes,
// the kernel's Tier 2 structured collections and blobs (extensions.DataRoutes), the permissions
// guarding them, reserved module IDs, and the plugin calendar source for the schedule.
package pluginhost

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/extensions"
	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/module"
	wbmoduledata "github.com/tp-life/workbench/moduledata"

	"dashbord/internal/events"
	"dashbord/internal/httpx"
	"dashbord/internal/store"
	modnotes "dashbord/modules/notes"
	schedulecontract "dashbord/modules/schedule/contract"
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
	"assets", "books", "codelab", "collect", "devtools", "github", "hot", "practice", "warnings", "push",
}

// NotesAPI is the part of the notes module plugins write through.
type NotesAPI interface {
	CreateFromMarkdown(parentID, title, md string) (*modnotes.Note, error)
	Append(r *http.Request, id, md string) (*modnotes.Note, error)
}

// Host carries the flagship services the host routes use.
type Host struct {
	m     *plugins.Module
	st    *store.Store
	Notes NotesAPI
	// Blobs is the kernel records service behind the plugin /db and /blobs routes.
	Blobs  *wbmoduledata.Service
	Events *events.Bus
}

// Register declares the flagship permissions and reserved IDs, installs the host routes on m and
// returns the Host so callers can set Notes / Blobs later (before requests arrive). m.Broker must be
// set first: plugin calendar items reach the schedule through it.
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
	if wst, err := st.WorkbenchStore(); err == nil {
		m.OnPurgeData = wst.PurgeModuleRecords
	}
	contributeCalendar(m, m.Broker)
	m.AddHostRoutes(h.routes()...)
	m.AddHostRoutes(extensions.DataRoutes(func() *wbmoduledata.Service { return h.Blobs })...)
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
	}
}

// contributeCalendar puts enabled plugins' items on the schedule calendar
// (schedule.calendar_items.v1) and records their reminders (schedule.calendar_reminded.v1).
func contributeCalendar(m *plugins.Module, b *broker.Broker) {
	if b == nil {
		return
	}
	_ = schedulecontract.CalendarItemsV1.Contribute(b, m.ID(), func(_ context.Context, _ broker.Caller, req schedulecontract.CalendarRange) (schedulecontract.CalendarItems, error) {
		items, err := calendarItems(m, req.From, req.To)
		return schedulecontract.CalendarItems{Items: items}, err
	})
	_ = schedulecontract.CalendarRemindedV1.Contribute(b, m.ID(), func(_ context.Context, _ broker.Caller, req schedulecontract.CalendarReminded) (schedulecontract.CalendarRemindedRes, error) {
		if req.Owner != m.ID() {
			return schedulecontract.CalendarRemindedRes{}, nil
		}
		return schedulecontract.CalendarRemindedRes{}, m.SetExternalItemReminded(req.ID, req.Occurrence)
	})
}

// calendarItems lists enabled plugins' calendar items in [from, to).
func calendarItems(m *plugins.Module, from, to time.Time) ([]schedulecontract.CalendarItem, error) {
	items, err := m.ExternalItems(from, to)
	if err != nil {
		return nil, err
	}
	out := make([]schedulecontract.CalendarItem, 0, len(items))
	for _, it := range items {
		out = append(out, schedulecontract.CalendarItem{
			ID: it.ID, Title: it.Title, StartAt: it.StartAt, EndAt: it.EndAt, AllDay: it.AllDay,
			RemindMinutes: it.RemindMin, RemindedAt: it.RemindedAt, CreatedAt: it.UpdatedAt, UpdatedAt: it.UpdatedAt,
			Source: "plugin", Ref: it.ID, Done: it.Done,
			Link: &schedulecontract.Link{Module: it.PluginID, Tab: it.LinkTab, Ref: it.LinkRef},
		})
	}
	return out, nil
}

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
