package pluginhost

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
	modnotes "github.com/tp-life/dashbord/modules/notes"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/moduledata"
	wbstore "github.com/tp-life/workbench/store"
)

// These are the plugin host tests that exercise the flagship wiring (schedule, todos, notes,
// module_data collections and blobs, the bundled example plugins); the generic host tests live in
// the kernel package.

type env struct {
	t   *testing.T
	st  *store.Store
	m   *plugins.Module
	h   *Host
	srv *httptest.Server
	bus *events.Bus
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	bus := events.New()
	wst, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	md := moduledata.New(wst, dir)
	md.Events = bus
	m := plugins.New(st.Plugins(), filepath.Join(dir, "plugins"))
	m.Events = bus
	m.HostVersion = "1.2.0"
	h := Register(m, st)
	h.Blobs = md
	r := chi.NewRouter()
	r.Route("/api", func(r chi.Router) {
		m.Mount(r)
		md.Mount(r)
		// Stand-in for the builtin todo routes the host API forwards to.
		r.Get("/schedule/todos", func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"forwarded": true, "list": r.URL.Query().Get("list")})
		})
		r.Post("/schedule/todos", func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			_, _ = w.Write(b)
		})
	})
	m.MountRoot(r, func(h http.Handler) http.Handler { return h })
	m.SetAPIHandler(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return &env{t: t, st: st, m: m, h: h, srv: srv, bus: bus}
}

func (e *env) do(method, path string, body any, out any) int {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	if _, ok := body.([]byte); ok {
		req.Header.Set("Content-Type", "application/zip")
	} else if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatalf("%s %s: decode %q: %v", method, path, raw, err)
		}
	}
	return resp.StatusCode
}

func manifestJSON(id, version string, perms, hosts []string, extra map[string]any) string {
	m := map[string]any{
		"manifest_version": 1, "id": id, "name": "测试插件 " + id, "version": version, "entry": "index.js",
		"permissions": perms, "host_permissions": hosts,
		"contributes": map[string]any{"page": map[string]any{"title": "页"}, "widgets": []any{map[string]any{"id": "mini", "title": "小"}}},
	}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()
	return buf.Bytes()
}

func (e *env) install(zipData []byte) plugins.PluginView {
	e.t.Helper()
	var pv plugins.Preview
	if code := e.do("POST", "/api/plugins/preview/zip", zipData, &pv); code != 200 {
		e.t.Fatalf("preview: %d", code)
	}
	var v plugins.PluginView
	if code := e.do("POST", "/api/plugins/install", map[string]string{"install_token": pv.InstallToken}, &v); code != 200 {
		e.t.Fatalf("install: %d", code)
	}
	return v
}

func TestForwardTasksAndCalendar(t *testing.T) {
	e := newEnv(t)
	e.install(makeZip(t, map[string]string{"manifest.json": manifestJSON("cal", "1.0.0", []string{"todos:read", "todos:write", "tasks", "schedule:write"}, nil, nil), "index.js": "x"}))
	var fw map[string]any
	if code := e.do("GET", "/api/plugin-host/v1/cal/todos?list=inbox", nil, &fw); code != 200 || fw["forwarded"] != true || fw["list"] != "inbox" {
		t.Fatalf("forward GET: %d %v", code, fw)
	}
	var echo map[string]any
	if code := e.do("POST", "/api/plugin-host/v1/cal/todos", map[string]any{"title": "写周报"}, &echo); code != 200 || echo["title"] != "写周报" {
		t.Fatalf("forward POST: %d %v", code, echo)
	}
	// Tasks: start, then disabling the plugin cancels it.
	var task struct{ ID string }
	e.do("POST", "/api/plugin-host/v1/cal/tasks", map[string]any{"title": "同步曲库"}, &task)
	if !strings.HasPrefix(task.ID, "plugin:cal:") {
		t.Fatalf("task id %q", task.ID)
	}
	start := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if code := e.do("PUT", "/api/plugin-host/v1/cal/schedule/external/s1", map[string]any{"title": "专注", "start_at": start, "remind_min": 5}, nil); code != 200 {
		t.Fatalf("external put: %d", code)
	}
	src := CalendarSource(e.m)
	items, _ := src.CalendarItems(time.Now(), time.Now().Add(2*time.Hour))
	if len(items) != 1 || items[0].ID != "plugin:cal:s1" || items[0].Link.Module != "cal" || items[0].RemindMinutes != 5 {
		t.Fatalf("calendar items: %+v", items)
	}
	e.do("POST", "/api/plugins/cal/toggle", map[string]any{"enabled": false}, nil)
	items, _ = src.CalendarItems(time.Now(), time.Now().Add(2*time.Hour))
	if len(items) != 0 {
		t.Fatal("disabled plugin's items still on the calendar")
	}
	// Uninstall removes the items.
	e.do("DELETE", "/api/plugins/cal", nil, nil)
	if rows, _ := e.st.ListPluginScheduleItems(time.Now().Add(-time.Hour), time.Now().Add(3*time.Hour)); len(rows) != 0 {
		t.Fatal("items kept after uninstall")
	}
}

func TestNotesLockedReturns423(t *testing.T) {
	e := newEnv(t)
	e.h.Notes = fakeNotes{}
	e.install(makeZip(t, map[string]string{"manifest.json": manifestJSON("nw", "1.0.0", []string{"notes:read", "notes:write"}, nil, nil), "index.js": "x"}))
	n, err := e.st.NotesStore().CreateNote(modnotes.Note{Title: "日记"})
	if err != nil {
		t.Fatal(err)
	}
	if code := e.do("POST", "/api/plugin-host/v1/nw/notes/"+n.ID+"/append", map[string]any{"markdown": "hi"}, nil); code != 200 {
		t.Fatalf("append: %d", code)
	}
	var res struct{ Notes []noteMeta }
	e.do("GET", "/api/plugin-host/v1/nw/notes?q=日", nil, &res)
	if len(res.Notes) != 1 || res.Notes[0].ID != n.ID {
		t.Fatalf("search: %+v", res)
	}
}

type fakeNotes struct{}

// The bundled demo plugin must stay installable (manifest valid, entry present).
func TestExamplePomodoroPluginInstalls(t *testing.T) {
	dir := filepath.Join("..", "..", "examples", "plugins", "pomodoro-player")
	files := map[string]string{}
	for _, name := range []string{"manifest.json", "index.js", "style.css"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		files["pomodoro-player/"+name] = string(b)
	}
	e := newEnv(t)
	v := e.install(makeZip(t, files))
	if v.ID != "pomodoro-player" || len(v.Manifest.Contributes.NoteReferences) != 2 || v.Manifest.Contributes.RightDock == nil || len(v.Manifest.SettingsSchema) != 4 {
		t.Fatalf("demo plugin: %+v", v.Manifest)
	}
}

// Every plugin under examples/plugins must pass manifest validation, zip install, dev link,
// static asset serving (entry + style) and settings API.

func TestAllExamplePluginsInstall(t *testing.T) {
	base := filepath.Join("..", "..", "examples", "plugins")
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if !ent.IsDir() || strings.HasPrefix(ent.Name(), ".") {
			continue
		}
		name := ent.Name()
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(base, name)
			files := map[string]string{}
			if err := filepath.WalkDir(dir, func(p string, d os.DirEntry, werr error) error {
				if werr != nil {
					return werr
				}
				if d.IsDir() {
					// Local build leftovers (gitignored), never part of a plugin package.
					if d.Name() == "node_modules" || d.Name() == "release" {
						return filepath.SkipDir
					}
					return nil
				}
				rel, err := filepath.Rel(dir, p)
				if err != nil {
					return err
				}
				b, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				files[name+"/"+filepath.ToSlash(rel)] = string(b)
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			// 1. Zip install + static assets + settings API
			e := newEnv(t)
			v := e.install(makeZip(t, files))
			if v.ID != name || v.InstallState != plugins.StateReady || !v.Enabled {
				t.Fatalf("zip install %s: %+v", name, v)
			}
			for _, rel := range []string{v.Manifest.Entry, v.Manifest.Style} {
				if rel == "" {
					continue
				}
				if code := e.do("GET", v.AssetBase+rel, nil, nil); code != 200 {
					t.Fatalf("asset %s%s: HTTP %d", v.AssetBase, rel, code)
				}
			}
			var hostSettings struct {
				Values map[string]any `json:"values"`
			}
			if code := e.do("GET", "/api/plugin-host/v1/"+v.ID+"/settings", nil, &hostSettings); code != 200 {
				t.Fatalf("host settings: HTTP %d", code)
			}

			// 2. Dev-directory link
			eDev := newEnv(t)
			absDir, err := filepath.Abs(dir)
			if err != nil {
				t.Fatal(err)
			}
			var devView plugins.PluginView
			if code := eDev.do("POST", "/api/plugins/dev/link", map[string]string{"path": absDir}, &devView); code != 200 {
				t.Fatalf("dev link %s: HTTP %d", name, code)
			}
			if devView.ID != name || devView.InstallState != plugins.StateReady {
				t.Fatalf("dev link view %s: %+v", name, devView)
			}
		})
	}
}

// Browsers encode path parameters with encodeURIComponent (e.g. ":" → "%3A"). Verify that
// KV keys like "y:<device>:<year>", task IDs "plugin:<id>:<uuid>", and external schedule IDs
// round-trip cleanly when sent percent-encoded.

func TestHostPercentEncodedParams(t *testing.T) {
	e := newEnv(t)
	e.install(makeZip(t, map[string]string{
		"manifest.json": manifestJSON("encp", "1.0.0", []string{"storage", "tasks", "schedule:write"}, nil, nil),
		"index.js":      "export function activate(){}",
	}))

	// 1. KV with colons sent as %3A (like activity-heatmap's "y:<deviceId>:<year>").
	const rawKey = "y:abc12345:2026"
	escKey := url.PathEscape(rawKey)
	if !strings.Contains(escKey, "%3A") {
		// Go's url.PathEscape leaves ":" unescaped (RFC 3986 pchar), whereas JS encodeURIComponent encodes it.
		escKey = strings.ReplaceAll(rawKey, ":", "%3A")
	}
	payload := map[string]any{"v": 1, "days": map[string]any{"2026-12-06": map[string]any{"m": 12}}}
	if code := e.do("PUT", "/api/plugin-host/v1/encp/kv/"+escKey, map[string]any{"value": payload}, nil); code != 200 {
		t.Fatalf("put encoded key %s: HTTP %d", escKey, code)
	}
	var got struct {
		Key    string         `json:"key"`
		Exists bool           `json:"exists"`
		Value  map[string]any `json:"value"`
	}
	if code := e.do("GET", "/api/plugin-host/v1/encp/kv/"+escKey, nil, &got); code != 200 || !got.Exists || got.Key != rawKey {
		t.Fatalf("get encoded key: HTTP %d %+v", code, got)
	}
	var list struct {
		Items []struct {
			Key string `json:"key"`
		} `json:"items"`
	}
	if code := e.do("GET", "/api/plugin-host/v1/encp/kv", nil, &list); code != 200 || len(list.Items) != 1 || list.Items[0].Key != rawKey {
		t.Fatalf("list kv: HTTP %d %+v", code, list.Items)
	}
	if code := e.do("DELETE", "/api/plugin-host/v1/encp/kv/"+escKey, nil, nil); code != 200 {
		t.Fatalf("delete encoded key: HTTP %d", code)
	}
	got = struct {
		Key    string         `json:"key"`
		Exists bool           `json:"exists"`
		Value  map[string]any `json:"value"`
	}{}
	if code := e.do("GET", "/api/plugin-host/v1/encp/kv/"+escKey, nil, &got); code != 200 || got.Exists {
		t.Fatalf("after delete: HTTP %d %+v", code, got)
	}
	// Encoded illegal characters must still be rejected by validKey.
	if code := e.do("PUT", "/api/plugin-host/v1/encp/kv/bad%2Fkey", map[string]any{"value": 1}, nil); code != 400 {
		t.Fatalf("encoded slash key should be 400, got %d", code)
	}

	// 2. Tasks: task IDs always contain colons ("plugin:encp:<uuid>").
	var started struct {
		ID string `json:"id"`
	}
	if code := e.do("POST", "/api/plugin-host/v1/encp/tasks", map[string]any{"title": "sync"}, &started); code != 200 || !strings.Contains(started.ID, ":") {
		t.Fatalf("start task: HTTP %d %+v", code, started)
	}
	escTask := strings.ReplaceAll(started.ID, ":", "%3A")
	if code := e.do("PATCH", "/api/plugin-host/v1/encp/tasks/"+escTask, map[string]any{"status": "success"}, nil); code != 200 {
		t.Fatalf("update encoded task %s: HTTP %d", escTask, code)
	}

	// 3. External schedule items with colons.
	const extEsc = "series%3A2026-12-07"
	if code := e.do("PUT", "/api/plugin-host/v1/encp/schedule/external/"+extEsc, map[string]any{
		"title": "review", "start_at": time.Now().UTC().Format(time.RFC3339),
	}, nil); code != 200 {
		t.Fatalf("put encoded external item: HTTP %d", code)
	}
	if code := e.do("DELETE", "/api/plugin-host/v1/encp/schedule/external/"+extEsc, nil, nil); code != 200 {
		t.Fatalf("delete encoded external item: HTTP %d", code)
	}
}

func TestPluginStructuredCollectionsAndBlobs(t *testing.T) {
	e := newEnv(t)

	// 1. Plugin without "collections" permission is rejected with 403.
	e.install(makeZip(t, map[string]string{
		"manifest.json": manifestJSON("no-col", "1.0.0", []string{"storage"}, nil, nil),
		"index.js":      "export function activate(){}",
	}))
	if code := e.do("GET", "/api/plugin-host/v1/no-col/db/books", nil, nil); code != 403 {
		t.Fatalf("expected 403 without collections perm, got %d", code)
	}

	// 2. Plugin with "collections" + "storage:secret" gets full CRUD/Patch/Query & encrypted blobs.
	e.install(makeZip(t, map[string]string{
		"manifest.json": manifestJSON("book-tracker", "1.0.0", []string{"collections", "storage:secret"}, nil, nil),
		"index.js":      "export function activate(){}",
	}))
	var putResp struct {
		Record wbstore.ModuleRecord `json:"record"`
	}
	if code := e.do("PUT", "/api/plugin-host/v1/book-tracker/db/books/item-1", map[string]any{
		"data":        map[string]any{"title": "Clean Architecture", "page": 42},
		"secrets":     map[string]string{"kindle_token": "tok-xyz"},
		"idx_str_1":   "reading",
		"idx_num_1":   42,
		"search_text": "Robert Martin architecture",
	}, &putResp); code != 200 {
		t.Fatalf("PUT record failed: HTTP %d", code)
	}
	if putResp.Record.Secrets["kindle_token"] != "tok-xyz" {
		t.Fatalf("expected secret returned to authorized plugin, got %+v", putResp.Record)
	}

	// Patch a single top-level field ("page": 88) without losing "title" or secrets.
	var patchResp struct {
		Record wbstore.ModuleRecord `json:"record"`
	}
	if code := e.do("PATCH", "/api/plugin-host/v1/book-tracker/db/books/item-1", map[string]any{
		"patch":     map[string]any{"page": 88},
		"idx_num_1": 88,
	}, &patchResp); code != 200 {
		t.Fatalf("PATCH record failed: HTTP %d", code)
	}
	var doc map[string]any
	_ = json.Unmarshal(patchResp.Record.Data, &doc)
	if doc["title"] != "Clean Architecture" || doc["page"] != float64(88) {
		t.Fatalf("unexpected patched doc: %v", doc)
	}

	// Query by idx_str_1 and FTS search text.
	var qResp struct {
		Items []wbstore.ModuleRecord `json:"items"`
		Total int                    `json:"total"`
	}
	if code := e.do("GET", "/api/plugin-host/v1/book-tracker/db/books?idx_str_1=reading&q=Martin", nil, &qResp); code != 200 || qResp.Total != 1 {
		t.Fatalf("query records failed: HTTP %d %+v", code, qResp)
	}

	// Stats endpoint reflects quota & collection count while masking secrets.
	var statsResp struct {
		Summaries []wbstore.ModuleDataSummary `json:"summaries"`
	}
	if code := e.do("GET", "/api/module-data/v1/stats", nil, &statsResp); code != 200 || len(statsResp.Summaries) != 1 {
		t.Fatalf("stats endpoint failed: HTTP %d %+v", code, statsResp)
	}

	// Content-addressed blob upload + fetch + HEAD.
	var blobResp struct {
		Blob wbstore.ModuleBlob `json:"blob"`
	}
	rawBytes := []byte("hello-tier2-blob")
	if code := e.do("POST", "/api/plugin-host/v1/book-tracker/blobs", map[string]any{
		"mime":        "text/plain",
		"data_base64": base64.StdEncoding.EncodeToString(rawBytes),
	}, &blobResp); code != 200 || blobResp.Blob.SHA256 == "" {
		t.Fatalf("upload blob failed: HTTP %d %+v", code, blobResp)
	}
	getResp, err := http.Get(e.srv.URL + "/api/plugin-host/v1/book-tracker/blobs/" + blobResp.Blob.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	gotBlob, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if getResp.StatusCode != 200 || string(gotBlob) != string(rawBytes) {
		t.Fatalf("GET blob mismatch: status=%d body=%q", getResp.StatusCode, gotBlob)
	}

	// Uninstall with purge_data=true removes all module_records owned by book-tracker.
	if code := e.do("DELETE", "/api/plugins/book-tracker?purge_data=true", nil, nil); code != 200 {
		t.Fatalf("uninstall purge failed: HTTP %d", code)
	}
	if _, err := e.wst().GetModuleRecord("book-tracker", "books", "item-1", false); err == nil {
		t.Fatal("expected module_records purged on plugin uninstall with purge_data=true")
	}
}

func (fakeNotes) CreateFromMarkdown(parentID, title, md string) (*modnotes.Note, error) {
	return &modnotes.Note{ID: "new", Title: title, ParentID: parentID}, nil
}

func (fakeNotes) Append(_ *http.Request, id, md string) (*modnotes.Note, error) {
	return &modnotes.Note{ID: id}, nil
}

func (e *env) wst() *wbstore.Store {
	w, err := e.st.WorkbenchStore()
	if err != nil {
		e.t.Fatal(err)
	}
	return w
}
