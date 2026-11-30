package proxyd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dashbord/internal/connector"

	"github.com/go-chi/chi/v5"
)

func TestRelayAllowlistAndParams(t *testing.T) {
	var got []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.EscapedPath()+"?"+r.URL.RawQuery)
		if r.URL.Path == "/api/config/import" {
			b, _ := io.ReadAll(r.Body)
			if string(b) != "mode: rule\n" || r.Header.Get("X-Proxyd-Config-Digest") != "abc" || r.Header.Get("Content-Type") != "application/yaml" {
				w.WriteHeader(http.StatusTeapot)
				return
			}
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(`{"x":1}`))
	}))
	defer up.Close()
	p := New()
	p.Configure(connector.Config{Enabled: true, Settings: map[string]string{"url": up.URL}})
	r := chi.NewRouter()
	p.Mount(r)

	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/yaml")
		req.Header.Set("X-Proxyd-Config-Digest", "abc")
		r.ServeHTTP(w, req)
		return w
	}
	if w := do("POST", "/subscriptions/%E6%9C%BA%E5%9C%BA%2Fa/refresh", ""); w.Code != 200 {
		t.Fatalf("refresh: %d %s", w.Code, w.Body)
	}
	if w := do("DELETE", "/rules/3", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "ok") {
		t.Fatalf("delete rule: %d %s", w.Code, w.Body)
	}
	if w := do("DELETE", "/rules/-1", ""); w.Code != 400 {
		t.Fatalf("negative index must be rejected: %d", w.Code)
	}
	if w := do("DELETE", "/connections/a%20b", ""); w.Code != 400 {
		t.Fatalf("bad id must be rejected: %d", w.Code)
	}
	if w := do("POST", "/rules", `["x"]`); w.Code != 400 {
		t.Fatalf("non-object body must be rejected: %d", w.Code)
	}
	if w := do("GET", "/logs?tail=50&secret=1", ""); w.Code != 200 {
		t.Fatalf("logs: %d", w.Code)
	}
	for _, u := range []string{"/remote/session/pipe", "/proxy/openvpn/preview", "/config/raw"} {
		if w := do("GET", u, ""); w.Code != 404 && w.Code != 405 {
			t.Fatalf("unlisted route %s must not be relayed: %d", u, w.Code)
		}
	}
	if w := do("POST", "/desktop/services/ssh", `{"exposed":true}`); w.Code != 400 {
		t.Fatalf("unknown desktop protocol must be rejected: %d", w.Code)
	}
	if w := do("POST", "/modules/evil", `{"enabled":true}`); w.Code != 400 {
		t.Fatalf("unknown module must be rejected: %d", w.Code)
	}
	if w := do("POST", "/config/import", "mode: rule\n"); w.Code != 200 {
		t.Fatalf("raw import: %d %s", w.Code, w.Body)
	}
	want := []string{
		"POST /api/subscriptions/%E6%9C%BA%E5%9C%BA%2Fa/refresh?",
		"DELETE /api/rules/3?",
		"GET /api/logs?tail=50",
		"POST /api/config/import?",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("upstream calls = %v", got)
	}
}

// File transfers stream both ways: the multipart body reaches proxyd unchanged (content type and
// boundary included, beyond the 2 MiB raw cap) and the download is copied back with its headers.
func TestRelayStreamsFileTransfers(t *testing.T) {
	big := strings.Repeat("x", 3<<20)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/remote/files/upload":
			b, _ := io.ReadAll(r.Body)
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data; boundary=") || len(b) != len(big) {
				w.WriteHeader(http.StatusTeapot)
				return
			}
			_, _ = w.Write([]byte(`{"written":1}`))
		case "/api/remote/files/download":
			w.Header().Set("Content-Disposition", `attachment; filename="a.bin"`)
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte(big))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer up.Close()
	p := New()
	p.Configure(connector.Config{Enabled: true, Settings: map[string]string{"url": up.URL}})
	r := chi.NewRouter()
	p.Mount(r)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/remote/files/upload", strings.NewReader(big))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=abc")
	r.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String()[:min(200, w.Body.Len())])
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/remote/files/download", strings.NewReader(`{"remote":"a","path":"/a.bin"}`)))
	if w.Code != 200 || w.Body.Len() != len(big) || w.Header().Get("Content-Disposition") == "" {
		t.Fatalf("download: %d len=%d", w.Code, w.Body.Len())
	}
}
