package apphost_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dashbord/extension"
	"dashbord/internal/apphost"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// collectProbe stands in for the collect / rss routes a browser-extension token may reach.
type collectProbe struct{ probeMod }

func (collectProbe) ID() string { return "collectprobe" }
func (collectProbe) Mount(r chi.Router) {
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	r.Post("/collect/items", ok)
	r.Get("/collect/items", ok)
	r.Get("/collect/lookup", ok)
	r.Delete("/collect/items/{id}", ok)
	r.Post("/rss/feeds", ok)
	r.Post("/notes/daily/append", ok)
	r.Get("/notes/{id}", ok)
	r.Post("/collect/synthesize-note", ok)
	r.Post("/collect/ai/chat", ok)
	r.Post("/collect/items/{id}/chat", ok)
	r.Get("/probe", ok)
}

func TestScopedTokens(t *testing.T) {
	t.Setenv("DASHBORD_TOKEN", "")
	st := openStore(t)
	if _, err := st.SavePanelSettings(store.PanelSettingsInput{NewPassword: "correct horse battery"}, false); err != nil {
		t.Fatal(err)
	}
	h := apphost.New(st, collectProbe{}).Router()
	_, ext, _ := st.Tokens().Create("ext", []string{store.ScopeCollectWrite})
	_, push, _ := st.Tokens().Create("push", []string{"inbound:x"})
	_, notes, _ := st.Tokens().Create("notes", []string{store.ScopeCollectWrite, store.ScopeNotesAppend})
	_, aiTok, _ := st.Tokens().Create("ai", []string{store.ScopeCollectWrite, store.ScopeAICompanion})
	_, rssTok, _ := st.Tokens().Create("rss", []string{store.ScopeRSSSubscribe})

	try := func(method, path, tok, origin string) int {
		req := httptest.NewRequest(method, "http://127.0.0.1:9527"+path, strings.NewReader("{}"))
		req.Host = "127.0.0.1:9527"
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
			req.Header.Set("Sec-Fetch-Site", "cross-site")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	const extOrigin = "chrome-extension://abcdefghijklmnop"
	cases := []struct {
		name, method, path, tok, origin string
		want                            int
	}{
		{"save with collect token", http.MethodPost, "/api/collect/items", ext, extOrigin, 200},
		{"lookup with collect token", http.MethodGet, "/api/collect/lookup?url=x", ext, extOrigin, 200},
		{"self", http.MethodGet, "/api/token/self", push, "", 200},
		{"listing is not whitelisted", http.MethodGet, "/api/collect/items", ext, extOrigin, 403},
		{"delete an excerpt / highlight", http.MethodDelete, "/api/collect/items/1", ext, extOrigin, 200},
		{"old token cannot append to daily note", http.MethodPost, "/api/notes/daily/append", ext, extOrigin, 403},
		{"old token cannot synthesize a note", http.MethodPost, "/api/collect/synthesize-note", ext, extOrigin, 403},
		{"notes token appends to daily note", http.MethodPost, "/api/notes/daily/append", notes, extOrigin, 200},
		{"notes token synthesizes a note", http.MethodPost, "/api/collect/synthesize-note", notes, extOrigin, 200},
		{"notes token cannot read notes", http.MethodGet, "/api/notes/abc", notes, extOrigin, 403},
		{"collect token cannot ask AI", http.MethodPost, "/api/collect/ai/chat", ext, extOrigin, 403},
		{"AI token asks about the page", http.MethodPost, "/api/collect/ai/chat", aiTok, extOrigin, 200},
		{"saved-item chat stays panel-only", http.MethodPost, "/api/collect/items/1/chat", aiTok, extOrigin, 403},
		// The rss module is not mounted here: 404 means the token passed the scope check.
		{"rss token sends a link to 转写学习", http.MethodPost, "/api/rss/media/study", rssTok, extOrigin, 404},
		{"rss token uploads page subtitles", http.MethodPost, "/api/rss/articles/1/video/subtitles", rssTok, extOrigin, 404},
		{"old collect token cannot use 转写学习", http.MethodPost, "/api/rss/media/study", ext, extOrigin, 403},
		{"podcast picker stays panel-only", http.MethodGet, "/api/rss/media/podcasts", rssTok, extOrigin, 403},
		{"episode list stays panel-only", http.MethodGet, "/api/rss/media/episodes?url=x", rssTok, extOrigin, 403},
		{"speech-to-text stays panel-only", http.MethodPost, "/api/rss/articles/1/video/transcribe", rssTok, extOrigin, 403},
		{"subtitle translation stays panel-only", http.MethodPost, "/api/rss/articles/1/video/translate", rssTok, extOrigin, 403},
		{"other modules closed", http.MethodGet, "/api/probe", ext, "", 403},
		{"token management closed", http.MethodGet, "/api/api-tokens", ext, "", 403},
		{"missing scope", http.MethodPost, "/api/rss/feeds", ext, extOrigin, 403},
		{"push token cannot collect", http.MethodPost, "/api/collect/items", push, "", 403},
		{"unknown token", http.MethodPost, "/api/collect/items", "dbt_nope", extOrigin, 401},
		{"extension origin without token", http.MethodGet, "/api/probe", "", extOrigin, 403},
		{"other sites still blocked", http.MethodPost, "/api/collect/items", ext, "https://evil.example", 403},
		{"no token, password panel", http.MethodGet, "/api/probe", "", "", 401},
		{"preflight", http.MethodOptions, "/api/collect/items", "", extOrigin, 204},
	}
	for _, c := range cases {
		if got := try(c.method, c.path, c.tok, c.origin); got != c.want {
			t.Errorf("%s: %s %s = %d, want %d", c.name, c.method, c.path, got, c.want)
		}
	}

	// /api/token/self tells the extension its scopes and the bundled extension version.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9527/api/token/self", nil)
	req.Host = "127.0.0.1:9527"
	req.Header.Set("Authorization", "Bearer "+notes)
	req.Header.Set("Origin", extOrigin)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var self struct {
		Name             string   `json:"name"`
		Scopes           []string `json:"scopes"`
		ExtensionVersion string   `json:"extension_version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &self); err != nil || rec.Code != 200 {
		t.Fatalf("self: %d %s", rec.Code, rec.Body.String())
	}
	if self.Name != "notes" || len(self.Scopes) != 2 || self.ExtensionVersion != extension.Version() || self.ExtensionVersion == "" {
		t.Fatalf("self = %+v", self)
	}
}

// TestExtensionClipPreflight 通过真实宿主核对离线剪藏预检的边界。
// 参数 t 为测试上下文，无返回值。新增请求头未被允许、扩散到其他接口或允许携带 Cookie 时测试失败。
func TestExtensionClipPreflight(t *testing.T) {
	h := apphost.New(openStore(t), collectProbe{}).Router()
	const origin = "chrome-extension://abcdefghijklmnop"
	for _, tc := range []struct {
		path, method string
		allow        bool
	}{
		{"/api/collect/items", "POST", true},
		{"/api/collect/items", "GET", false},
		{"/api/collect/lookup", "POST", false},
		{"/api/api-tokens", "POST", false},
	} {
		req := httptest.NewRequest(http.MethodOptions, "http://127.0.0.1:9527"+tc.path, nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", tc.method)
		req.Header.Set("Access-Control-Request-Headers", "authorization,content-type,idempotency-key")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		headers := rec.Header()
		allowed := strings.ToLower(strings.Join(headers.Values("Access-Control-Allow-Headers"), ","))
		if rec.Code != 204 || headers.Get("Access-Control-Allow-Origin") != origin ||
			headers.Get("Access-Control-Allow-Credentials") != "" || !strings.Contains(allowed, "authorization") ||
			strings.Contains(allowed, "idempotency-key") != tc.allow {
			t.Errorf("%s %s 预检结果不符 %d %v", tc.method, tc.path, rec.Code, headers)
		}
	}
}
