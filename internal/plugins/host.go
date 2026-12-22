package plugins

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dashbord/internal/broker"
	"dashbord/internal/events"
	"dashbord/internal/httpx"
	"dashbord/internal/moduledata"
	"dashbord/internal/store"
	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/module"

	modnotes "github.com/tp-life/dashbord/modules/notes"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/dashbord/modules/schedule"
	wbevents "github.com/tp-life/workbench/events"
)

var (
	kvKeyRe   = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	extIDRe   = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,96}$`)
	linkTabRe = regexp.MustCompile(`^[A-Za-z0-9._:/-]{0,200}$`)
)

type ctxKey struct{}

func pluginFrom(r *http.Request) *store.Plugin {
	p, _ := r.Context().Value(ctxKey{}).(*store.Plugin)
	return p
}

// urlParam returns a chi route parameter after percent-decoding (browsers send encodeURIComponent,
// e.g. %3A for ":" in KV keys like "y:<device>:<year>" or task IDs "plugin:<id>:<uuid>", and chi
// leaves params raw whenever r.URL.RawPath is set).
func urlParam(r *http.Request, name string) (string, error) {
	v, err := url.PathUnescape(chi.URLParam(r, name))
	if err != nil {
		return "", errors.New("路径参数编码不合法")
	}
	return v, nil
}

// hostGuard loads the plugin for every host API call: it must exist and be enabled.
func (m *Module) hostGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := urlParam(r, "id")
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		p, err := m.st.GetPlugin(id)
		if errors.Is(err, store.ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("插件不存在"))
			return
		}
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		if !p.Enabled {
			httpx.WriteErr(w, http.StatusForbidden, errors.New("插件已停用"))
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	})
}

// need wraps h so it only runs when every perm is granted.
func need(h http.HandlerFunc, perms ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := pluginFrom(r)
		for _, perm := range perms {
			if !p.HasPerm(perm) {
				httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("插件未获得 %s 权限", perm))
				return
			}
		}
		h(w, r)
	}
}

func (m *Module) mountHost(r chi.Router) {
	r.Use(m.hostGuard)
	r.Get("/settings", m.hostSettings)

	r.Get("/kv", need(m.hostKVList, PermStorage))
	r.Get("/kv/{key}", need(m.hostKVGet, PermStorage))
	r.Put("/kv/{key}", need(m.hostKVPut, PermStorage))
	r.Delete("/kv/{key}", need(m.hostKVDelete, PermStorage))

	r.Get("/db/{collection}", need(m.hostDBQuery, PermCollections))
	r.Get("/db/{collection}/{recordId}", need(m.hostDBGet, PermCollections))
	r.Put("/db/{collection}/{recordId}", need(m.hostDBPut, PermCollections))
	r.Patch("/db/{collection}/{recordId}", need(m.hostDBPatch, PermCollections))
	r.Delete("/db/{collection}/{recordId}", need(m.hostDBDelete, PermCollections))

	r.Post("/blobs", need(m.hostBlobPut, PermCollections))
	r.Get("/blobs/{sha}", need(m.hostBlobGet, PermCollections))
	r.Head("/blobs/{sha}", need(m.hostBlobHead, PermCollections))
	r.Delete("/blobs/{sha}", need(m.hostBlobDelete, PermCollections))

	r.Post("/fetch", m.hostFetch)
	r.Post("/fetch/stream", m.hostFetchStream)

	r.Post("/notify", need(m.hostNotify, PermNotify))
	r.Post("/tasks", need(m.hostTaskStart, PermTasks))
	r.Patch("/tasks/{taskId}", need(m.hostTaskUpdate, PermTasks))
	r.Post("/activity", need(m.hostActivity, PermActivity))

	r.Get("/schedule/events", need(m.hostScheduleList, PermScheduleRead))
	r.Post("/schedule/events", need(m.forwardTo(http.MethodPost, "/api/schedule/events"), PermScheduleWrite))
	r.Put("/schedule/external/{externalId}", need(m.hostExternalPut, PermScheduleWrite))
	r.Delete("/schedule/external/{externalId}", need(m.hostExternalDelete, PermScheduleWrite))

	r.Get("/todos", need(m.forwardTo(http.MethodGet, "/api/schedule/todos"), PermTodosRead))
	r.Post("/todos", need(m.forwardTo(http.MethodPost, "/api/schedule/todos"), PermTodosWrite))
	r.Put("/todos/{todoId}", need(m.forwardTodo(http.MethodPut, ""), PermTodosWrite))
	r.Post("/todos/{todoId}/toggle", need(m.forwardTodo(http.MethodPost, "/toggle"), PermTodosWrite))
	r.Delete("/todos/{todoId}", need(m.forwardTodo(http.MethodDelete, ""), PermTodosWrite))

	r.Get("/notes", need(m.hostNotesSearch, PermNotesRead))
	r.Post("/notes", need(m.hostNotesCreate, PermNotesWrite))
	r.Post("/notes/{noteId}/append", need(m.hostNotesAppend, PermNotesWrite))

	r.Post("/ai/complete", need(m.hostAI, PermAIInvoke))

	r.Get("/capabilities", m.hostCapabilitiesList)
	r.Post("/capabilities/call", m.hostPluginCapabilityCall)
}

// ---------------------------------------------------------------- forwarding to builtin handlers

// forward re-dispatches the request to the panel router at path (same session, so the builtin
// handler's validation, sync hooks and change events apply unchanged).
func (m *Module) forward(w http.ResponseWriter, r *http.Request, method, path string, query url.Values) {
	if m.api == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("宿主接口未就绪"))
		return
	}
	req := r.Clone(context.WithValue(r.Context(), chi.RouteCtxKey, nil))
	req.Method = method
	req.URL = &url.URL{Path: path, RawQuery: query.Encode()}
	req.RequestURI = ""
	if method == http.MethodGet || method == http.MethodDelete {
		req.Body, req.ContentLength = http.NoBody, 0
	}
	m.api.ServeHTTP(w, req)
}

func (m *Module) forwardTo(method, path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { m.forward(w, r, method, path, r.URL.Query()) }
}

func (m *Module) forwardTodo(method, suffix string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := urlParam(r, "todoId")
		if err != nil || !extIDRe.MatchString(id) {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("待办 ID 不合法"))
			return
		}
		m.forward(w, r, method, "/api/schedule/todos/"+url.PathEscape(id)+suffix, nil)
	}
}

func (m *Module) hostScheduleList(w http.ResponseWriter, r *http.Request) {
	q := url.Values{}
	q.Set("from", r.URL.Query().Get("from"))
	q.Set("to", r.URL.Query().Get("to"))
	m.forward(w, r, http.MethodGet, "/api/schedule/occurrences", q)
}

// ---------------------------------------------------------------- settings & KV

func (m *Module) hostSettings(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	mf, err := ParseManifest(p.Manifest)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	vals, _ := m.settingValues(p, mf, true)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"values": vals})
}

func validKey(w http.ResponseWriter, key string) bool {
	if !kvKeyRe.MatchString(key) || strings.HasPrefix(key, "__") {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("键名不合法（1–128 个字母、数字或 ._:-，且不能以 __ 开头）"))
		return false
	}
	return true
}

func (m *Module) hostKVList(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	list, err := m.st.ListPluginKV(p.ID)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	out := []store.PluginKV{}
	for _, kv := range list {
		if strings.HasPrefix(kv.Key, "__") || (kv.Secret && !p.HasPerm(PermStorageSecret)) {
			continue
		}
		out = append(out, kv)
	}
	synced, local, _ := m.st.PluginKVUsage(p.ID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items":      out,
		"used_bytes": synced, "quota_bytes": store.PluginKVMaxTotalBytes,
		"local_used_bytes": local, "local_quota_bytes": store.PluginKVMaxLocalTotalBytes,
	})
}

func (m *Module) hostKVGet(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	key, err := urlParam(r, "key")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if !validKey(w, key) {
		return
	}
	kv, err := m.st.GetPluginKV(p.ID, key)
	if errors.Is(err, store.ErrNotFound) || (err == nil && kv.Secret && !p.HasPerm(PermStorageSecret)) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"key": key, "value": nil, "exists": false})
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"key": key, "value": kv.Value, "exists": true, "secret": kv.Secret, "local_only": kv.LocalOnly})
}

func (m *Module) hostKVPut(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	key, err := urlParam(r, "key")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if !validKey(w, key) {
		return
	}
	var in struct {
		Value     json.RawMessage `json:"value"`
		Secret    bool            `json:"secret"`
		LocalOnly bool            `json:"local_only"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, store.PluginKVMaxLocalValueBytes+4096)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusRequestEntityTooLarge, store.ErrPluginKVTooLarge)
		return
	}
	if in.Secret && !p.HasPerm(PermStorageSecret) {
		httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("插件未获得 %s 权限", PermStorageSecret))
		return
	}
	if err := m.st.SetPluginKV(p.ID, key, in.Value, in.Secret, in.LocalOnly); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, store.ErrPluginKVQuota) || errors.Is(err, store.ErrPluginKVTooLarge) {
			code = http.StatusRequestEntityTooLarge
		}
		httpx.WriteErr(w, code, err)
		return
	}
	m.kvChanged(r, p.ID, []string{key})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) hostKVDelete(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	key, err := urlParam(r, "key")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if !validKey(w, key) {
		return
	}
	if err := m.st.DeletePluginKV(p.ID, key); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.kvChanged(r, p.ID, []string{key})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------------------------------------------------------------- fetch proxy

func (m *Module) hostFetch(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	if len(p.GrantedHosts) == 0 {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("插件未声明或未获授权任何 host_permissions"))
		return
	}
	var in FetchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, fetchMaxReqBody*2)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return
	}
	f := &fetcher{hosts: p.GrantedHosts, allowLocal: p.AllowLocalNetwork, proxy: m.ProxyResolver, transport: m.FetchTransport}
	resp, err := f.do(r.Context(), in)
	if err != nil {
		m.fetchError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// Streaming fetch (ctx.net.fetch): the upstream status/URL/headers travel in X-Plugin-Fetch-*
// response headers and the body is streamed through unchanged, so the SDK can hand the plugin a
// standard Response. A response without X-Plugin-Fetch-Status is a host error (JSON {error}).
const (
	hdrFetchMeta    = "X-Plugin-Fetch"         // request: URL-encoded JSON {url, method, headers, timeout_ms}
	hdrFetchStatus  = "X-Plugin-Fetch-Status"  // response: upstream status code
	hdrFetchURL     = "X-Plugin-Fetch-Url"     // response: final URL after redirects
	hdrFetchHeaders = "X-Plugin-Fetch-Headers" // response: base64(JSON [[name, value], …])
)

func (m *Module) fetchError(w http.ResponseWriter, err error) {
	code := http.StatusBadGateway
	if errors.Is(err, ErrBlockedAddress) || strings.Contains(err.Error(), "白名单") {
		code = http.StatusForbidden
	}
	httpx.WriteErr(w, code, err)
}

func (m *Module) hostFetchStream(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	if len(p.GrantedHosts) == 0 {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("插件未声明或未获授权任何 host_permissions"))
		return
	}
	var meta struct {
		URL       string            `json:"url"`
		Method    string            `json:"method"`
		Headers   map[string]string `json:"headers"`
		TimeoutMs int               `json:"timeout_ms"`
	}
	rawMeta, err := url.PathUnescape(r.Header.Get(hdrFetchMeta))
	if err == nil {
		err = json.Unmarshal([]byte(rawMeta), &meta)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("%s 请求头格式错误", hdrFetchMeta))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, fetchMaxRawReqBody))
	if err != nil {
		httpx.WriteErr(w, http.StatusRequestEntityTooLarge, errors.New("请求体超过 32 MB 上限"))
		return
	}
	f := &fetcher{hosts: p.GrantedHosts, allowLocal: p.AllowLocalNetwork, proxy: m.ProxyResolver, transport: m.FetchTransport}
	pr, err := f.prepare(r.Context(), meta.URL, meta.Method, meta.Headers, body, meta.TimeoutMs)
	if err != nil {
		m.fetchError(w, err)
		return
	}
	resp, release, err := f.open(r.Context(), pr)
	if err != nil {
		m.fetchError(w, err)
		return
	}
	defer release()
	pairs := [][2]string{}
	for k, vs := range responseHeaders(resp) {
		for _, v := range vs {
			pairs = append(pairs, [2]string{strings.ToLower(k), v})
		}
	}
	enc, _ := json.Marshal(pairs)
	h := w.Header()
	h.Set(hdrFetchStatus, strconv.Itoa(resp.StatusCode))
	h.Set(hdrFetchURL, resp.Request.URL.String())
	h.Set(hdrFetchHeaders, base64.StdEncoding.EncodeToString(enc))
	h.Set("Content-Type", "application/octet-stream")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.WriteHeader(http.StatusOK)
	// Flush every chunk so event streams and long polls reach the plugin as they arrive.
	rc := http.NewResponseController(w)
	_ = rc.Flush()
	buf := make([]byte, 32<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = rc.Flush()
		}
		if rerr != nil {
			return
		}
	}
}

// ---------------------------------------------------------------- notify / tasks / activity

type feedInput struct {
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Summary  string `json:"summary"`
	Detail   string `json:"detail"`
	Tab      string `json:"tab"`
	Ref      string `json:"ref"`
}

func (in *feedInput) normalize() error {
	if in.Title == "" {
		in.Title = in.Summary
	}
	in.Title = clip(strings.TrimSpace(in.Title), 200)
	in.Detail = clip(strings.TrimSpace(in.Detail), 2000)
	if in.Title == "" {
		return errors.New("缺少标题")
	}
	switch in.Severity {
	case events.SeverityInfo, events.SeverityOK, events.SeverityWarn, events.SeverityError:
	default:
		in.Severity = events.SeverityInfo
	}
	if !linkTabRe.MatchString(in.Tab) || !linkTabRe.MatchString(in.Ref) {
		return errors.New("tab / ref 不合法")
	}
	return nil
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func (m *Module) feed(w http.ResponseWriter, r *http.Request, typ string, popup bool) {
	p := pluginFrom(r)
	var in feedInput
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := in.normalize(); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.Events.Publish(events.Event{
		Type: typ, Source: p.ID, Severity: in.Severity, Summary: p.Name + "：" + in.Title, Detail: in.Detail,
		Link:    &events.Link{Module: p.ID, Tab: in.Tab, Ref: in.Ref},
		Payload: events.PluginChange{ID: p.ID, Popup: popup},
	})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) hostNotify(w http.ResponseWriter, r *http.Request) {
	m.feed(w, r, events.TypePluginNotify, true)
}

func (m *Module) hostActivity(w http.ResponseWriter, r *http.Request) {
	m.feed(w, r, events.TypePluginActivity, false)
}

func (m *Module) hostTaskStart(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	var in struct {
		Title string `json:"title"`
		Stage string `json:"stage"`
		Tab   string `json:"tab"`
		Ref   string `json:"ref"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	in.Title = clip(strings.TrimSpace(in.Title), 120)
	if in.Title == "" || !linkTabRe.MatchString(in.Tab) || !linkTabRe.MatchString(in.Ref) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("任务标题或链接不合法"))
		return
	}
	m.mu.Lock()
	running := 0
	for _, t := range m.tasks {
		if t.plugin == p.ID {
			running++
		}
	}
	m.mu.Unlock()
	if running >= 20 {
		httpx.WriteErr(w, http.StatusTooManyRequests, errors.New("插件运行中的任务过多"))
		return
	}
	t := events.Task{
		ID: "plugin:" + p.ID + ":" + uuid.NewString()[:8], Kind: "plugin", Module: p.ID, Title: in.Title,
		Status: "running", Stage: clip(in.Stage, 120), Link: &events.Link{Module: p.ID, Tab: in.Tab, Ref: in.Ref}, StartedAt: time.Now(),
	}
	m.mu.Lock()
	m.tasks[t.ID] = &pluginTask{plugin: p.ID, task: t, beat: time.Now()}
	m.mu.Unlock()
	m.Events.Publish(events.TaskEvent(t, true))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": t.ID})
}

func (m *Module) hostTaskUpdate(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	var in struct {
		Status  string `json:"status"`
		Stage   string `json:"stage"`
		Message string `json:"message"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	id, err := urlParam(r, "taskId")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.mu.Lock()
	pt := m.tasks[id]
	if pt == nil || pt.plugin != p.ID {
		m.mu.Unlock()
		httpx.WriteErr(w, http.StatusNotFound, errors.New("任务不存在或已结束"))
		return
	}
	t := pt.task
	if in.Stage != "" {
		t.Stage = clip(in.Stage, 120)
	}
	if in.Message != "" {
		t.Message = clip(in.Message, 500)
	}
	finished := false
	switch in.Status {
	case "", "running":
	case "success", "error", "cancelled":
		t.Status, finished = in.Status, true
		now := time.Now()
		t.FinishedAt = &now
	default:
		m.mu.Unlock()
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("status 只能是 running / success / error / cancelled"))
		return
	}
	if finished {
		delete(m.tasks, id)
	} else {
		pt.task, pt.beat = t, time.Now()
	}
	m.mu.Unlock()
	m.Events.Publish(events.TaskEvent(t, false))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// cancelTasks ends a plugin's running tasks (disable / uninstall / reload).
func (m *Module) cancelTasks(pluginID, reason string) {
	m.mu.Lock()
	var ended []events.Task
	for id, pt := range m.tasks {
		if pt.plugin == pluginID {
			t := pt.task
			now := time.Now()
			t.Status, t.Message, t.FinishedAt = "cancelled", reason, &now
			ended = append(ended, t)
			delete(m.tasks, id)
		}
	}
	m.mu.Unlock()
	for _, t := range ended {
		m.Events.Publish(events.TaskEvent(t, false))
	}
}

// reapTasks cancels tasks whose plugin stopped reporting (closed tab, crashed plugin).
func (m *Module) reapTasks(now time.Time) {
	m.mu.Lock()
	var ended []events.Task
	for id, pt := range m.tasks {
		if now.Sub(pt.beat) > taskHeartbeat {
			t := pt.task
			t.Status, t.Message, t.FinishedAt = "cancelled", "插件长时间未上报进度，已自动结束", &now
			ended = append(ended, t)
			delete(m.tasks, id)
		}
	}
	m.mu.Unlock()
	for _, t := range ended {
		m.Events.Publish(events.TaskEvent(t, false))
	}
}

// ---------------------------------------------------------------- external calendar items

func (m *Module) hostExternalPut(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	ext, err := urlParam(r, "externalId")
	if err != nil || !extIDRe.MatchString(ext) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("externalId 不合法"))
		return
	}
	var in struct {
		Title     string `json:"title"`
		StartAt   string `json:"start_at"`
		EndAt     string `json:"end_at"`
		AllDay    bool   `json:"all_day"`
		RemindMin *int   `json:"remind_min"`
		Done      bool   `json:"done"`
		Tab       string `json:"tab"`
		Ref       string `json:"ref"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	start, err1 := time.Parse(time.RFC3339, in.StartAt)
	end, err2 := time.Parse(time.RFC3339, in.EndAt)
	if err1 != nil || (in.EndAt != "" && err2 != nil) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("start_at / end_at 必须是 RFC3339 时间"))
		return
	}
	in.Title = clip(strings.TrimSpace(in.Title), 200)
	if in.Title == "" || !linkTabRe.MatchString(in.Tab) || !linkTabRe.MatchString(in.Ref) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("标题或链接不合法"))
		return
	}
	remind := -1 // no reminder
	if in.RemindMin != nil && *in.RemindMin >= 0 {
		remind = min(*in.RemindMin, 31*24*60)
	}
	it, err := m.st.UpsertPluginScheduleItem(store.PluginScheduleItem{
		PluginID: p.ID, ExternalID: ext, Title: in.Title, StartAt: start, EndAt: end, AllDay: in.AllDay,
		RemindMin: remind, Done: in.Done, LinkTab: in.Tab, LinkRef: in.Ref,
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.Events.Publish(events.Event{Type: events.TypeScheduleChanged, Source: p.ID, Summary: "插件日程项更新"})
	httpx.WriteJSON(w, http.StatusOK, it)
}

func (m *Module) hostExternalDelete(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	ext, err := urlParam(r, "externalId")
	if err != nil || !extIDRe.MatchString(ext) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("externalId 不合法"))
		return
	}
	if err := m.st.DeletePluginScheduleItem(p.ID, ext); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.Events.Publish(events.Event{Type: events.TypeScheduleChanged, Source: p.ID, Summary: "插件日程项删除"})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// CalendarSource exposes plugin calendar items to the schedule (enabled plugins only).
func (m *Module) CalendarSource() schedule.ExternalSource { return pluginCalendar{m} }

type pluginCalendar struct{ m *Module }

func (c pluginCalendar) CalendarItems(from, to time.Time) ([]schedule.ExternalItem, error) {
	items, err := c.m.st.ListPluginScheduleItems(from, to)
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
			Link: &wbevents.Link{Module: it.PluginID, Tab: it.LinkTab, Ref: it.LinkRef},
		})
	}
	return out, nil
}

func (c pluginCalendar) SetItemReminded(it schedule.ExternalItem, occ time.Time) error {
	return c.m.st.SetPluginScheduleItemReminded(it.ID, occ)
}

func (c pluginCalendar) ProjectName(string) string { return "" }

// ---------------------------------------------------------------- notes

type noteMeta struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	ParentID string    `json:"parent_id"`
	Locked   bool      `json:"locked"`
	Updated  time.Time `json:"updated_at"`
}

func (m *Module) hostNotesSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	list, err := m.st.NotesStore().ListNotes("")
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

func (m *Module) hostNotesCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ParentID string `json:"parent_id"`
		Title    string `json:"title"`
		Markdown string `json:"markdown"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if m.Notes == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("笔记模块不可用"))
		return
	}
	if in.ParentID != "" {
		if anc, err := m.st.NotesStore().FindLockedAncestor(in.ParentID); err == nil && anc != nil {
			httpx.WriteErr(w, http.StatusLocked, errors.New("上级笔记已加密锁定，插件不能在其下写入"))
			return
		}
	}
	n, err := m.Notes.CreateFromMarkdown(in.ParentID, clip(strings.TrimSpace(in.Title), 200), in.Markdown)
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

func (m *Module) hostNotesAppend(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Markdown string `json:"markdown"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if m.Notes == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("笔记模块不可用"))
		return
	}
	id, err := urlParam(r, "noteId")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	n, err := m.st.NotesStore().GetNote(id)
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
	if anc, err := m.st.NotesStore().FindLockedAncestor(n.ParentID); err == nil && anc != nil {
		httpx.WriteErr(w, http.StatusLocked, errors.New("上级笔记已加密锁定，插件不能写入"))
		return
	}
	out, err := m.Notes.Append(nil, id, in.Markdown)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, noteMeta{ID: out.ID, Title: out.Title, ParentID: out.ParentID, Locked: out.Locked, Updated: out.UpdatedAt})
}

// ---------------------------------------------------------------- AI

func (m *Module) hostAI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		System    string       `json:"system"`
		Prompt    string       `json:"prompt"`
		Messages  []ai.Message `json:"messages"`
		MaxTokens int          `json:"max_tokens"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if m.AI == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("AI 服务不可用"))
		return
	}
	msgs := in.Messages
	if strings.TrimSpace(in.Prompt) != "" {
		msgs = append(msgs, ai.Message{Role: "user", Content: in.Prompt})
	}
	if len(msgs) == 0 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("缺少 prompt"))
		return
	}
	for _, msg := range msgs {
		if msg.Role != "user" && msg.Role != "assistant" {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("messages.role 只能是 user / assistant"))
			return
		}
	}
	if in.MaxTokens <= 0 || in.MaxTokens > 16000 {
		in.MaxTokens = 4096
	}
	var buf bytes.Buffer
	res, err := m.AI.Stream(r.Context(), ai.Request{System: in.System, Messages: msgs, MaxTokens: in.MaxTokens}, func(s string) { buf.WriteString(s) })
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	text := res.Text
	if text == "" {
		text = buf.String()
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"text": text, "model": res.Model})
}

// ---------------------------------------------------------------- capability broker bridge

func (m *Module) hostCapabilitiesList(w http.ResponseWriter, _ *http.Request) {
	if m.Broker == nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"capabilities": []any{}})
		return
	}
	all := m.Broker.ListCapabilities()
	pub := make([]broker.CapabilityStatus, 0, len(all))
	for _, c := range all {
		if c.Visibility != "compiled_only" {
			pub = append(pub, c)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"capabilities": pub})
}

func (m *Module) hostPluginCapabilityCall(w http.ResponseWriter, r *http.Request) {
	m.handleCapabilityCallAs(w, r, module.KindPlugin)
}

func (m *Module) hostConnectorCapabilityCall(w http.ResponseWriter, r *http.Request) {
	m.handleCapabilityCallAs(w, r, module.KindConnector)
}

func (m *Module) handleCapabilityCallAs(w http.ResponseWriter, r *http.Request, callerKind string) {
	if m.Broker == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("能力总线未就绪"))
		return
	}
	p := pluginFrom(r)
	var in struct {
		Capability string          `json:"capability"`
		Input      json.RawMessage `json:"input"`
		TimeoutMs  int             `json:"timeout_ms,omitempty"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	timeout := broker.DefaultTimeout
	if in.TimeoutMs > 0 {
		timeout = time.Duration(in.TimeoutMs) * time.Millisecond
		if timeout > broker.MaxTimeout {
			timeout = broker.MaxTimeout
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	res, err := m.Broker.Call(ctx, broker.Caller{
		ID:       p.ID,
		Kind:     callerKind,
		Grants:   p.GrantedPerms,
		Internal: false,
	}, strings.TrimSpace(in.Capability), in.Input)
	if err != nil {
		broker.WriteBrokerError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

// ---------------------------------------------------------------- Tier 2 structured collections & blobs

func (m *Module) notifyModuleDataChanged(r *http.Request, pluginID, collection, recordID string) {
	if m.Blobs != nil {
		m.Blobs.NotifyRecordChanged(r, pluginID, collection, recordID)
		return
	}
	if m.Events == nil {
		return
	}
	key := collection
	if recordID != "" {
		key = collection + "/" + recordID
	}
	m.Events.Publish(events.Event{
		Type:    events.TypeModuleDataChanged,
		Source:  m.ID(),
		Summary: "更新结构化集合 " + pluginID + "/" + collection,
		Payload: events.PluginChange{
			ID:     pluginID,
			Keys:   []string{key},
			Source: "local",
			Origin: r.Header.Get("X-Dashbord-Tab"),
		},
	})
}

func (m *Module) hostDBQuery(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	col, err := urlParam(r, "collection")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	rq := moduledata.ParseRecordQueryFromHTTP(r, p.ID, col, p.HasPerm(PermStorageSecret))
	items, total, err := m.st.QueryModuleRecords(rq)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (m *Module) hostDBGet(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	col, err := urlParam(r, "collection")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	recID, err := urlParam(r, "recordId")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	rec, err := m.st.GetModuleRecord(p.ID, col, recID, p.HasPerm(PermStorageSecret))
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

func (m *Module) hostDBPut(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	col, err := urlParam(r, "collection")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	recID, err := urlParam(r, "recordId")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	var in store.ModuleRecordInput
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if len(in.Secrets) > 0 && !p.HasPerm(PermStorageSecret) {
		httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("插件未获得 %s 权限，不能保存加密字段", PermStorageSecret))
		return
	}
	in.ModuleID = p.ID
	in.Collection = col
	in.ID = recID
	rec, err := m.st.PutModuleRecord(in, p.HasPerm(PermStorageSecret))
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, store.ErrModuleRecordQuota) || errors.Is(err, store.ErrModuleRecordTooLarge) {
			code = http.StatusRequestEntityTooLarge
		}
		httpx.WriteErr(w, code, err)
		return
	}
	m.notifyModuleDataChanged(r, p.ID, col, recID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"record": rec})
}

func (m *Module) hostDBPatch(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	col, err := urlParam(r, "collection")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	recID, err := urlParam(r, "recordId")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	var in store.ModuleRecordPatch
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if (len(in.Secrets) > 0 || len(in.ClearSecrets) > 0) && !p.HasPerm(PermStorageSecret) {
		httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("插件未获得 %s 权限，不能修改加密字段", PermStorageSecret))
		return
	}
	in.ModuleID = p.ID
	in.Collection = col
	in.ID = recID
	rec, err := m.st.PatchModuleRecord(in, p.HasPerm(PermStorageSecret))
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, store.ErrModuleRecordQuota) || errors.Is(err, store.ErrModuleRecordTooLarge) {
			code = http.StatusRequestEntityTooLarge
		}
		httpx.WriteErr(w, code, err)
		return
	}
	m.notifyModuleDataChanged(r, p.ID, col, recID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"record": rec})
}

func (m *Module) hostDBDelete(w http.ResponseWriter, r *http.Request) {
	p := pluginFrom(r)
	col, err := urlParam(r, "collection")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	recID, err := urlParam(r, "recordId")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	deleted, err := m.st.DeleteModuleRecord(p.ID, col, recID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if deleted {
		m.notifyModuleDataChanged(r, p.ID, col, recID)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
}

func (m *Module) hostBlobPut(w http.ResponseWriter, r *http.Request) {
	if m.Blobs == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("Blob 存储底座未就绪"))
		return
	}
	m.Blobs.HandleBlobUploadHTTP(w, r, pluginFrom(r).ID)
}

func (m *Module) hostBlobGet(w http.ResponseWriter, r *http.Request) {
	if m.Blobs == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("Blob 存储底座未就绪"))
		return
	}
	sha, err := urlParam(r, "sha")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.Blobs.HandleBlobGetHTTP(w, r, sha)
}

func (m *Module) hostBlobHead(w http.ResponseWriter, r *http.Request) {
	if m.Blobs == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	sha, err := urlParam(r, "sha")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	meta, ok := m.Blobs.HasBlob(r.Context(), sha, r.URL.Query().Get("remote") == "1")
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

func (m *Module) hostBlobDelete(w http.ResponseWriter, r *http.Request) {
	if m.Blobs == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("Blob 存储底座未就绪"))
		return
	}
	sha, err := urlParam(r, "sha")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.Blobs.DeleteBlob(sha); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}
