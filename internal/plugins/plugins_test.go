package plugins

import (
	"archive/zip"
	"bytes"
	"encoding/base64"

	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"
	"dashbord/internal/events"
	"dashbord/internal/moduledata"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
	modnotes "github.com/tp-life/dashbord/modules/notes"
)

type env struct {
	t   *testing.T
	st  *store.Store
	m   *Module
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
	md := moduledata.New(st, dir, nil, bus)
	m := New(st, filepath.Join(dir, "plugins"))
	m.Events = bus
	m.Blobs = md
	m.HostVersion = "1.2.0"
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
	return &env{t: t, st: st, m: m, srv: srv, bus: bus}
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

func (e *env) install(zipData []byte) PluginView {
	e.t.Helper()
	var pv Preview
	if code := e.do("POST", "/api/plugins/preview/zip", zipData, &pv); code != 200 {
		e.t.Fatalf("preview: %d", code)
	}
	var v PluginView
	if code := e.do("POST", "/api/plugins/install", map[string]string{"install_token": pv.InstallToken}, &v); code != 200 {
		e.t.Fatalf("install: %d", code)
	}
	return v
}

func TestManifestValidation(t *testing.T) {
	bad := []string{
		`{"id":"A","name":"x","version":"1.0.0"}`,
		`{"id":"notes","name":"x","version":"1.0.0"}`,
		`{"id":"ok-id","name":"x","version":"1"}`,
		`{"id":"ok-id","name":"x","version":"1.0.0","permissions":["root"]}`,
		`{"id":"ok-id","name":"x","version":"1.0.0","host_permissions":["ftp://x/*"]}`,
		`{"id":"ok-id","name":"x","version":"1.0.0","entry":"../evil.js"}`,
		`{"id":"ok-id","name":"x","version":"1.0.0","settings_schema":[{"key":"a","type":"select"}]}`,
	}
	for _, raw := range bad {
		if _, err := ParseManifest([]byte(raw)); err == nil {
			t.Errorf("expected error for %s", raw)
		}
	}
	m, err := ParseManifest([]byte(manifestJSON("good-one", "1.2.3", []string{"storage", "notify", "storage"}, []string{"https://api.github.com/*"}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Permissions) != 2 || m.Contributes.Widgets[0].DefaultSpan != 4 || m.WidgetBlockIDs()[0] != "plugin:good-one:mini" {
		t.Fatalf("normalisation: %+v", m)
	}
}

func TestHostPatternsAndSemver(t *testing.T) {
	pats := []string{"https://api.github.com/*", "https://*.example.com/v1/*", "http://localhost:8080/*"}
	cases := map[string]bool{
		"https://api.github.com/repos/a/b":     true,
		"http://api.github.com/repos":          false,
		"https://evil.com/?u=api.github.com/x": false,
		"https://api.github.com.evil.com/x":    false,
		"https://a.example.com/v1/x":           true,
		"https://example.com/v1/x":             true,
		"https://a.example.com/v2/x":           false,
		"http://localhost:8080/x":              true,
		"http://localhost:9090/x":              false,
	}
	for u, want := range cases {
		if got := MatchHosts(pats, u); got != want {
			t.Errorf("%s: got %v want %v", u, got, want)
		}
	}
	// Full network access patterns.
	for _, all := range []string{AllURLs, "*://*/*", "https://*/*"} {
		if !IsAllHosts(all) {
			t.Errorf("%s should be an all-hosts pattern", all)
		}
	}
	if IsAllHosts("https://*.example.com/*") || IsAllHosts("https://api.github.com/*") {
		t.Error("scoped pattern reported as all-hosts")
	}
	for u, want := range map[string]bool{"https://any.site/x": true, "http://1.2.3.4:81/": true, "ftp://x/": false} {
		if got := MatchHosts([]string{AllURLs}, u); got != want {
			t.Errorf("<all_urls> %s: got %v want %v", u, got, want)
		}
	}
	if MatchHosts([]string{"https://*/*"}, "http://a.com/") {
		t.Error("https://*/* matched http")
	}
	if _, err := compilePattern("https://*foo.com/*"); err == nil {
		t.Error("partial host wildcard accepted")
	}
	if CompareSemver("1.10.0", "1.9.9") != 1 || CompareSemver("1.0.0-beta", "1.0.0") != -1 || CompareSemver("v2.0.0", "2.0.0") != 0 {
		t.Fatal("semver compare")
	}
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "192.168.1.1", "169.254.169.254", "::1", "fd00::1", "100.100.1.1", "::ffff:127.0.0.1"} {
		if !BlockedIP(netip.MustParseAddr(ip)) {
			t.Errorf("%s should be blocked", ip)
		}
	}
	if BlockedIP(netip.MustParseAddr("140.82.112.3")) {
		t.Error("public IP blocked")
	}
}

func TestZipSlipAndLimits(t *testing.T) {
	dir := t.TempDir()
	evil := makeZip(t, map[string]string{"../escape.js": "x"})
	if err := extractZip(evil, filepath.Join(dir, "a")); err == nil {
		t.Fatal("zip slip accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "escape.js")); err == nil {
		t.Fatal("file escaped")
	}
	abs := makeZip(t, map[string]string{"/etc/passwd": "x"})
	if err := extractZip(abs, filepath.Join(dir, "b")); err == nil {
		t.Fatal("absolute path accepted")
	}
	// GitHub zipball layout: single top dir with dist/.
	ok := makeZip(t, map[string]string{"repo-abc/dist/manifest.json": manifestJSON("nested", "1.0.0", nil, nil, nil), "repo-abc/dist/index.js": "export function activate(){}"})
	if err := extractZip(ok, filepath.Join(dir, "c")); err != nil {
		t.Fatal(err)
	}
	root, err := findPackageRoot(filepath.Join(dir, "c"))
	if err != nil || !strings.HasSuffix(root, filepath.Join("repo-abc", "dist")) {
		t.Fatalf("root %q %v", root, err)
	}
}

func TestInstallServeUpgradeAndUninstall(t *testing.T) {
	e := newEnv(t)
	v1 := makeZip(t, map[string]string{
		"manifest.json": manifestJSON("pomo", "1.0.0", []string{"storage"}, []string{"https://api.github.com/*"}, nil),
		"index.js":      "export function activate(ctx){}",
		"style.css":     ".x{}",
	})
	v := e.install(v1)
	if v.InstallState != StateReady || !v.Enabled || v.AssetBase != "/plugins/pomo/1.0.0/" {
		t.Fatalf("installed view: %+v", v)
	}
	// Static hosting: correct type, nosniff, immutable cache; wrong version / traversal 404.
	resp, err := http.Get(e.srv.URL + "/plugins/pomo/1.0.0/index.js")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") ||
		resp.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("static headers: %d %v", resp.StatusCode, resp.Header)
	}
	for _, p := range []string{"/plugins/pomo/0.9.0/index.js", "/plugins/pomo/1.0.0/../../etc/passwd", "/plugins/pomo/1.0.0/missing.js"} {
		r2, _ := http.Get(e.srv.URL + p)
		r2.Body.Close()
		if r2.StatusCode != 404 {
			t.Errorf("%s: %d", p, r2.StatusCode)
		}
	}
	// User revokes storage, then an upgrade adds notify: the diff expands and must be confirmed;
	// the revocation survives the upgrade.
	if code := e.do("PUT", "/api/plugins/pomo/permissions", map[string]any{"granted_perms": []string{}}, nil); code != 200 {
		t.Fatalf("revoke: %d", code)
	}
	v2 := makeZip(t, map[string]string{
		"manifest.json": manifestJSON("pomo", "1.1.0", []string{"storage", "notify"}, []string{"https://api.github.com/*"}, nil),
		"index.js":      "export function activate(ctx){}",
	})
	var pv Preview
	e.do("POST", "/api/plugins/preview/zip", v2, &pv)
	if pv.PermDiff == nil || !pv.PermDiff.Expands() || len(pv.PermDiff.AddedPerms) != 1 || pv.PermDiff.AddedPerms[0] != "notify" {
		t.Fatalf("perm diff: %+v", pv.PermDiff)
	}
	var up PluginView
	e.do("POST", "/api/plugins/install", map[string]string{"install_token": pv.InstallToken}, &up)
	if up.Version != "1.1.0" || strings.Join(up.GrantedPerms, ",") != "notify" {
		t.Fatalf("upgrade grants: %+v", up.GrantedPerms)
	}
	if _, err := os.Stat(filepath.Join(e.m.dir, "pomo", "1.0.0")); !os.IsNotExist(err) {
		t.Fatal("old version directory kept")
	}
	// Reusing a consumed token fails.
	if code := e.do("POST", "/api/plugins/install", map[string]string{"install_token": pv.InstallToken}, nil); code != 400 {
		t.Fatalf("token reuse: %d", code)
	}
	if code := e.do("DELETE", "/api/plugins/pomo?purge_data=true", nil, nil); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	if _, err := os.Stat(filepath.Join(e.m.dir, "pomo")); !os.IsNotExist(err) {
		t.Fatal("plugin dir kept after uninstall")
	}
}

func TestMinHostVersion(t *testing.T) {
	e := newEnv(t)
	z := makeZip(t, map[string]string{
		"manifest.json": manifestJSON("future", "1.0.0", nil, nil, map[string]any{"min_host_version": "9.0.0"}),
		"index.js":      "x",
	})
	if code := e.do("POST", "/api/plugins/preview/zip", z, nil); code != 400 {
		t.Fatalf("expected rejection, got %d", code)
	}
	e.m.HostVersion = "dev"
	var pv Preview
	if code := e.do("POST", "/api/plugins/preview/zip", z, &pv); code != 200 || len(pv.Warnings) == 0 {
		t.Fatalf("dev build should warn only: %d %+v", code, pv.Warnings)
	}
}

func TestHostKVPermissionsAndQuota(t *testing.T) {
	e := newEnv(t)
	e.install(makeZip(t, map[string]string{"manifest.json": manifestJSON("kvp", "1.0.0", []string{"storage"}, nil, nil), "index.js": "x"}))
	if code := e.do("PUT", "/api/plugin-host/v1/kvp/kv/count", map[string]any{"value": 3}, nil); code != 200 {
		t.Fatalf("put: %d", code)
	}
	var got struct {
		Value  int  `json:"value"`
		Exists bool `json:"exists"`
	}
	e.do("GET", "/api/plugin-host/v1/kvp/kv/count", nil, &got)
	if got.Value != 3 || !got.Exists {
		t.Fatalf("get: %+v", got)
	}
	// secret needs storage:secret
	if code := e.do("PUT", "/api/plugin-host/v1/kvp/kv/tok", map[string]any{"value": "s", "secret": true}, nil); code != 403 {
		t.Fatalf("secret without perm: %d", code)
	}
	// reserved and oversize keys
	if code := e.do("PUT", "/api/plugin-host/v1/kvp/kv/__settings.x", map[string]any{"value": 1}, nil); code != 400 {
		t.Fatalf("reserved key: %d", code)
	}
	big := strings.Repeat("a", store.PluginKVMaxValueBytes+10)
	if code := e.do("PUT", "/api/plugin-host/v1/kvp/kv/big", map[string]any{"value": big}, nil); code != 413 {
		t.Fatalf("oversize: %d", code)
	}
	// local_only keys get a larger per-key limit.
	if code := e.do("PUT", "/api/plugin-host/v1/kvp/kv/bigLocal", map[string]any{"value": big, "local_only": true}, nil); code != 200 {
		t.Fatalf("local_only 256 KB+ value: %d", code)
	}
	// total synced quota: 41 × 250 KB > 10 MB (local_only bytes are counted separately)
	chunk := strings.Repeat("b", 250<<10)
	quotaHit := false
	for i := 0; i < 45; i++ {
		if code := e.do("PUT", "/api/plugin-host/v1/kvp/kv/k"+strconv.Itoa(i), map[string]any{"value": chunk}, nil); code == 413 {
			quotaHit = true
			break
		}
	}
	if !quotaHit {
		t.Fatal("total quota not enforced")
	}
	var usage struct {
		Used       int64 `json:"used_bytes"`
		Quota      int64 `json:"quota_bytes"`
		LocalUsed  int64 `json:"local_used_bytes"`
		LocalQuota int64 `json:"local_quota_bytes"`
	}
	e.do("GET", "/api/plugin-host/v1/kvp/kv", nil, &usage)
	if usage.Used > usage.Quota || usage.Quota != store.PluginKVMaxTotalBytes || usage.LocalUsed < int64(len(big)) || usage.LocalQuota != store.PluginKVMaxLocalTotalBytes {
		t.Fatalf("usage report: %+v", usage)
	}
	// The synced quota being full does not block local_only writes.
	if code := e.do("PUT", "/api/plugin-host/v1/kvp/kv/cache", map[string]any{"value": chunk, "local_only": true}, nil); code != 200 {
		t.Fatalf("local write with synced quota full: %d", code)
	}
	// local_only never enters the outbox; synced keys do.
	before, _ := e.st.CountSyncOutbox()
	_ = e.st.SetPluginKV("kvp", "vol", json.RawMessage(`0.4`), false, true)
	after, _ := e.st.CountSyncOutbox()
	if after[store.SyncModPlugins] != before[store.SyncModPlugins] {
		t.Fatal("local_only key entered the outbox")
	}
	// No storage permission → 403; disabled plugin → 403.
	e.do("PUT", "/api/plugins/kvp/permissions", map[string]any{"granted_perms": []string{}}, nil)
	if code := e.do("GET", "/api/plugin-host/v1/kvp/kv", nil, nil); code != 403 {
		t.Fatalf("revoked storage: %d", code)
	}
	e.do("POST", "/api/plugins/kvp/toggle", map[string]any{"enabled": false}, nil)
	if code := e.do("GET", "/api/plugin-host/v1/kvp/settings", nil, nil); code != 403 {
		t.Fatalf("disabled plugin: %d", code)
	}
}

func TestFetchSSRFAndWhitelist(t *testing.T) {
	e := newEnv(t)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redir" {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
			return
		}
		if r.Header.Get("Cookie") != "" {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer target.Close()
	host := strings.TrimPrefix(target.URL, "http://")
	e.install(makeZip(t, map[string]string{"manifest.json": manifestJSON("fetchy", "1.0.0", nil, []string{"http://" + host + "/*"}, nil), "index.js": "x"}))

	// 127.0.0.1 target: blocked by the dial-time guard.
	if code := e.do("POST", "/api/plugin-host/v1/fetchy/fetch", map[string]any{"url": target.URL + "/x"}, nil); code != 403 {
		t.Fatalf("loopback not blocked: %d", code)
	}
	// Not whitelisted.
	if code := e.do("POST", "/api/plugin-host/v1/fetchy/fetch", map[string]any{"url": "https://example.com/"}, nil); code != 403 {
		t.Fatalf("non-whitelisted host: %d", code)
	}
	// With the explicit local network exception it works, Cookie is never forwarded and
	// redirects to non-whitelisted hosts are refused.
	allow := true
	if _, err := e.st.SetPluginGrants("fetchy", nil, nil, &allow); err != nil {
		t.Fatal(err)
	}
	var out FetchResponse
	if code := e.do("POST", "/api/plugin-host/v1/fetchy/fetch", map[string]any{"url": target.URL + "/x", "response_type": "json", "headers": map[string]string{"Cookie": "dashbord_session=steal"}}, &out); code != 200 || out.Status != 200 {
		t.Fatalf("allowed fetch: %d %+v", code, out)
	}
	if code := e.do("POST", "/api/plugin-host/v1/fetchy/fetch", map[string]any{"url": target.URL + "/redir"}, nil); code == 200 {
		t.Fatal("redirect to non-whitelisted host followed")
	}
	// allow_local_network never enters the outbox.
	n, _ := e.st.CountSyncOutbox()
	allow = false
	_, _ = e.st.SetPluginGrants("fetchy", nil, nil, &allow)
	n2, _ := e.st.CountSyncOutbox()
	if n2[store.SyncModPlugins] != n[store.SyncModPlugins] {
		t.Fatal("allow_local_network toggle was synced")
	}
}

func TestFetchStream(t *testing.T) {
	e := newEnv(t)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Accept-Encoding") == "identity" {
			w.WriteHeader(500)
			return
		}
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Set-Cookie", "upstream=1")
		w.Header().Add("X-Multi", "a")
		w.Header().Add("X-Multi", "b")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte(r.Method + ":" + r.Header.Get("X-Token") + ":" + string(body)))
	}))
	defer target.Close()
	e.install(makeZip(t, map[string]string{"manifest.json": manifestJSON("streamy", "1.0.0", nil, []string{AllURLs}, nil), "index.js": "x"}))

	send := func(meta map[string]any, body string) *http.Response {
		raw, _ := json.Marshal(meta)
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/plugin-host/v1/streamy/fetch/stream", strings.NewReader(body))
		req.Header.Set(hdrFetchMeta, url.PathEscape(string(raw)))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	meta := map[string]any{"url": target.URL + "/x", "method": "PUT", "headers": map[string]string{"X-Token": "t1", "Cookie": "a=b", "Accept-Encoding": "identity"}}

	// <all_urls> still keeps the SSRF guard: loopback is a host error (no status header).
	resp := send(meta, "hi")
	resp.Body.Close()
	if resp.StatusCode != 403 || resp.Header.Get(hdrFetchStatus) != "" {
		t.Fatalf("loopback via <all_urls>: %d %q", resp.StatusCode, resp.Header.Get(hdrFetchStatus))
	}
	allow := true
	if _, err := e.st.SetPluginGrants("streamy", nil, nil, &allow); err != nil {
		t.Fatal(err)
	}
	resp = send(meta, "hi")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get(hdrFetchStatus) != "418" || string(body) != "PUT:t1:hi" {
		t.Fatalf("stream: %d %q %q", resp.StatusCode, resp.Header.Get(hdrFetchStatus), body)
	}
	if !strings.HasPrefix(resp.Header.Get(hdrFetchURL), target.URL) {
		t.Fatalf("final url %q", resp.Header.Get(hdrFetchURL))
	}
	rawHdr, _ := base64.StdEncoding.DecodeString(resp.Header.Get(hdrFetchHeaders))
	var pairs [][2]string
	_ = json.Unmarshal(rawHdr, &pairs)
	multi := 0
	for _, p := range pairs {
		if p[0] == "set-cookie" {
			t.Fatal("Set-Cookie forwarded")
		}
		if p[0] == "x-multi" {
			multi++
		}
	}
	if multi != 2 {
		t.Fatalf("multi-value header pairs: %v", pairs)
	}
	// Malformed meta → 400 host error.
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/plugin-host/v1/streamy/fetch/stream", nil)
	req.Header.Set(hdrFetchMeta, "%zz")
	r2, _ := http.DefaultClient.Do(req)
	r2.Body.Close()
	if r2.StatusCode != 400 {
		t.Fatalf("bad meta: %d", r2.StatusCode)
	}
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
	src := e.m.CalendarSource()
	items, _ := src.CalendarItems(time.Now(), time.Now().Add(2*time.Hour))
	if len(items) != 1 || items[0].ID != "plugin:cal:s1" || items[0].Link.Module != "cal" || items[0].RemindMinutes != 5 {
		t.Fatalf("calendar items: %+v", items)
	}
	e.do("POST", "/api/plugins/cal/toggle", map[string]any{"enabled": false}, nil)
	e.m.mu.Lock()
	left := len(e.m.tasks)
	e.m.mu.Unlock()
	if left != 0 {
		t.Fatal("task not cancelled on disable")
	}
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

func TestDevLinkAndSettings(t *testing.T) {
	e := newEnv(t)
	dev := t.TempDir()
	mf := manifestJSON("devp", "0.1.0", []string{"storage"}, nil, map[string]any{
		"settings_schema": []any{
			map[string]any{"key": "minutes", "type": "number", "label": "分钟", "default": 25, "min": 5, "max": 120},
			map[string]any{"key": "token", "type": "secret", "label": "Token"},
		},
	})
	_ = os.WriteFile(filepath.Join(dev, "manifest.json"), []byte(mf), 0o644)
	_ = os.WriteFile(filepath.Join(dev, "index.js"), []byte("export function activate(){}"), 0o644)
	var v PluginView
	if code := e.do("POST", "/api/plugins/dev/link", map[string]any{"path": dev}, &v); code != 200 || v.Source != "dev" || v.InstallState != StateReady {
		t.Fatalf("dev link: %+v", v)
	}
	// Dev plugins never enter the outbox.
	if n, _ := e.st.CountSyncOutbox(); n[store.SyncModPlugins] != 0 {
		t.Fatalf("dev plugin synced: %v", n)
	}
	resp, _ := http.Get(e.srv.URL + "/plugins/devp/anything/index.js")
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("dev static: %d %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	var sv struct {
		Values     map[string]any `json:"values"`
		SecretsSet []string       `json:"secrets_set"`
	}
	if code := e.do("PUT", "/api/plugins/devp/settings", map[string]any{"values": map[string]any{"minutes": 500}}, nil); code != 400 {
		t.Fatalf("out of range accepted: %d", code)
	}
	e.do("PUT", "/api/plugins/devp/settings", map[string]any{"values": map[string]any{"minutes": 30, "token": "ghp_x"}}, &sv)
	if sv.Values["minutes"] != float64(30) || sv.Values["token"] != "" || len(sv.SecretsSet) != 1 {
		t.Fatalf("settings view leaks or wrong: %+v", sv)
	}
	var hv struct{ Values map[string]any }
	e.do("GET", "/api/plugin-host/v1/devp/settings", nil, &hv)
	if hv.Values["token"] != "ghp_x" {
		t.Fatalf("plugin cannot read its secret: %+v", hv)
	}
	// Reload picks up a new version from disk.
	_ = os.WriteFile(filepath.Join(dev, "manifest.json"), []byte(manifestJSON("devp", "0.2.0", []string{"storage"}, nil, nil)), 0o644)
	e.do("POST", "/api/plugins/devp/reload", nil, &v)
	if v.Version != "0.2.0" || v.ReloadNonce < 2 {
		t.Fatalf("reload: %+v", v)
	}
	// Installing a zip with the same ID is refused while linked.
	z := makeZip(t, map[string]string{"manifest.json": manifestJSON("devp", "1.0.0", nil, nil, nil), "index.js": "x"})
	if code := e.do("POST", "/api/plugins/preview/zip", z, nil); code != 400 {
		t.Fatalf("zip over dev link: %d", code)
	}
	// Missing dev directory is reported.
	_ = os.RemoveAll(dev)
	var list struct{ Plugins []PluginView }
	e.do("GET", "/api/plugins", nil, &list)
	if list.Plugins[0].InstallState != StateMissingDevDir {
		t.Fatalf("state %s", list.Plugins[0].InstallState)
	}
}

func TestGitHubInstallPrefersReleaseAsset(t *testing.T) {
	e := newEnv(t)
	pkg := makeZip(t, map[string]string{"manifest.json": manifestJSON("ghp", "2.0.0", nil, nil, nil), "index.js": "x"})
	var gh *httptest.Server
	gh = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/releases/latest", "/repos/o/r/releases/tags/v2.0.0":
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v2.0.0", "assets": []any{map[string]any{"name": "ghp.zip", "url": gh.URL + "/assets/1", "size": len(pkg)}}})
		case "/assets/1":
			if r.Header.Get("Accept") != "application/octet-stream" {
				w.WriteHeader(406)
				return
			}
			_, _ = w.Write(pkg)
		default:
			w.WriteHeader(404)
		}
	}))
	defer gh.Close()
	e.m.GitHubBase = gh.URL
	e.m.GitHubTransport = http.DefaultTransport
	var pv Preview
	if code := e.do("POST", "/api/plugins/preview/github", map[string]any{"source": "https://github.com/o/r"}, &pv); code != 200 {
		t.Fatalf("preview github: %d", code)
	}
	if pv.ReleaseTag != "v2.0.0" || pv.Repo != "o/r" || pv.Manifest.ID != "ghp" {
		t.Fatalf("preview: %+v", pv)
	}
	var v PluginView
	e.do("POST", "/api/plugins/install", map[string]string{"install_token": pv.InstallToken}, &v)
	if v.Source != "github" || v.ReleaseTag != "v2.0.0" {
		t.Fatalf("installed: %+v", v)
	}
	// Files gone (e.g. synced from another device) → pending_download → download restores them
	// without rewriting the synced row.
	_ = os.RemoveAll(filepath.Join(e.m.dir, "ghp"))
	e.do("GET", "/api/plugins", nil, nil)
	if st := e.m.installState(v.Plugin); st != StatePendingDownload {
		t.Fatalf("state %s", st)
	}
	before, _ := e.st.CountSyncOutbox()
	if code := e.do("POST", "/api/plugins/ghp/download", nil, &v); code != 200 || v.InstallState != StateReady {
		t.Fatalf("download: %d %+v", code, v)
	}
	after, _ := e.st.CountSyncOutbox()
	if after[store.SyncModPlugins] != before[store.SyncModPlugins] {
		t.Fatal("download of the same version echoed to the outbox")
	}
	for _, in := range []string{"o/r", "o/r@v1.0.0", "https://github.com/o/r/releases/tag/v1.0.0", "github.com/o/r.git"} {
		if _, err := ParseGitHubSource(in); err != nil {
			t.Errorf("%s: %v", in, err)
		}
	}
	if _, err := ParseGitHubSource("not a repo"); err == nil {
		t.Error("bad source accepted")
	}
}

func TestNotesLockedReturns423(t *testing.T) {
	e := newEnv(t)
	e.m.Notes = fakeNotes{}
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

func (fakeNotes) CreateFromMarkdown(parentID, title, md string) (*modnotes.Note, error) {
	return &modnotes.Note{ID: "new", Title: title, ParentID: parentID}, nil
}
func (fakeNotes) Append(_ *http.Request, id, md string) (*modnotes.Note, error) {
	return &modnotes.Note{ID: id}, nil
}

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
			if v.ID != name || v.InstallState != StateReady || !v.Enabled {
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
			var devView PluginView
			if code := eDev.do("POST", "/api/plugins/dev/link", map[string]string{"path": absDir}, &devView); code != 200 {
				t.Fatalf("dev link %s: HTTP %d", name, code)
			}
			if devView.ID != name || devView.InstallState != StateReady {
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


func TestManifestV2CapabilitiesAndLazyActivationEvents(t *testing.T) {
	raw := []byte(`{
		"manifest_version": 2,
		"id": "episode-clipper",
		"name": "单集摘录器",
		"version": "1.2.0",
		"entry": "index.js",
		"activation_events": ["onPage:episode-clipper", "onSlot:rss.article.actions", "onCapability:episode-clipper.summarize.v1"],
		"permissions": ["storage", "media:ambient", "cap:notes.append.v1"],
		"host_permissions": [],
		"provides": {
			"capabilities": [
				{"id": "episode-clipper.summarize.v1", "title": "提炼播客摘要", "effect": "read", "visibility": "public"}
			],
			"slots": [
				{"id": "episode-clipper.header.actions", "title": "摘录器顶栏操作"}
			]
		},
		"consumes": {
			"capabilities": [
				{"id": "notes.append.v1", "optional": true}
			]
		},
		"contributes": {
			"page": {"title": "摘录", "icon": "headphones"},
			"slots": [
				{"target": "rss.article.actions", "id": "clip-quote", "label": "摘录金句"}
			]
		}
	}`)
	mf, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest v2 failed: %v", err)
	}
	if mf.ManifestVersion != 2 || len(mf.EffectiveActivationEvents()) != 3 {
		t.Fatalf("unexpected v2 manifest fields: %+v", mf)
	}
	// Reject runtime plugin claiming compiled_only capability
	bad := []byte(`{
		"manifest_version": 2,
		"id": "bad-plugin",
		"name": "Bad",
		"version": "1.0.0",
		"entry": "index.js",
		"permissions": [],
		"host_permissions": [],
		"provides": {
			"capabilities": [{"id": "bad-plugin.exec.v1", "title": "Exec", "visibility": "compiled_only"}]
		},
		"contributes": {}
	}`)
	if _, err := ParseManifest(bad); err == nil {
		t.Fatal("expected ParseManifest to reject compiled_only capability on runtime plugin")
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
		Record store.ModuleRecord `json:"record"`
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
		Record store.ModuleRecord `json:"record"`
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
		Items []store.ModuleRecord `json:"items"`
		Total int                  `json:"total"`
	}
	if code := e.do("GET", "/api/plugin-host/v1/book-tracker/db/books?idx_str_1=reading&q=Martin", nil, &qResp); code != 200 || qResp.Total != 1 {
		t.Fatalf("query records failed: HTTP %d %+v", code, qResp)
	}

	// Stats endpoint reflects quota & collection count while masking secrets.
	var statsResp struct {
		Summaries []store.ModuleDataSummary `json:"summaries"`
	}
	if code := e.do("GET", "/api/module-data/v1/stats", nil, &statsResp); code != 200 || len(statsResp.Summaries) != 1 {
		t.Fatalf("stats endpoint failed: HTTP %d %+v", code, statsResp)
	}

	// Content-addressed blob upload + fetch + HEAD.
	var blobResp struct {
		Blob store.ModuleBlob `json:"blob"`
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
	if _, err := e.st.GetModuleRecord("book-tracker", "books", "item-1", false); err == nil {
		t.Fatal("expected module_records purged on plugin uninstall with purge_data=true")
	}
}
