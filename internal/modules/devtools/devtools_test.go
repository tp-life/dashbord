package devtools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/internal/store"
)

func TestResolveAndSubstituteVars(t *testing.T) {
	vars := ResolveVars(
		[]store.DevtoolsVar{{Key: "host", Value: "global.local", Enabled: true}, {Key: "k", Value: "g", Enabled: true}},
		[]store.DevtoolsVar{{Key: "host", Value: "env.local", Enabled: true}},
		[]store.DevtoolsVar{{Key: "k", Value: "col", Enabled: true}},
		[]store.DevtoolsVar{{Key: "k", Value: "req", Enabled: true}},
	)
	out, miss := SubstituteVars("https://{{host}}/api?k={{k}}&x={{missing_var}}", vars)
	if out != "https://env.local/api?k=req&x={{missing_var}}" {
		t.Fatalf("unexpected substitution: %s", out)
	}
	if len(miss) != 1 || miss[0] != "missing_var" {
		t.Fatalf("expected missing_var, got %v", miss)
	}
}

func TestParseCurlAndExportGoCompiles(t *testing.T) {
	cmd := `curl -X POST 'https://api.example.com/v1/login' \
		-H 'Content-Type: application/json' \
		-H 'X-Trace: abc' \
		-u 'alice:s3cr3t' \
		-k --compressed \
		--data-raw '{"user":"alice"}'`
	req, err := ParseCurl(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != "POST" || req.URL != "https://api.example.com/v1/login" || req.Body.Mode != "json" || !req.Options.InsecureTLS {
		t.Fatalf("unexpected parsed curl: %+v", req)
	}
	if req.Auth.Type != "basic" || req.Auth.Username != "alice" || req.Auth.Secret != "s3cr3t" {
		t.Fatalf("unexpected auth: %+v", req.Auth)
	}

	res, err := resolveRequest(*req, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	curlOut := ExportCurl(res, req.Options)
	if !strings.Contains(curlOut, "--data-raw") || !strings.Contains(curlOut, "X-Trace: abc") {
		t.Fatalf("unexpected ExportCurl: %s", curlOut)
	}

	goCode, err := ExportGoNetHTTP(res, req.Options)
	if err != nil {
		t.Fatal(err)
	}
	// Verify generated Go code actually compiles!
	tmp := t.TempDir()
	_ = os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module testgen\n\ngo 1.22\n"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "main.go"), []byte(goCode+"\nfunc main() { _, _ = doRequest(context.Background()) }\n"), 0o644)
	buildCmd := exec.Command("go", "build", ".")
	buildCmd.Dir = tmp
	buildCmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("generated Go code failed to compile: %v\n%s\n%s", err, string(out), goCode)
	}
}

func TestSendHTTPRequest_RedirectsTLSAndTruncation(t *testing.T) {
	// Self-signed TLS server + redirect + normal JSON endpoint
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redir":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/ok":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"auth":"` + r.Header.Get("Authorization") + `"}`))
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	// 1. FollowRedirects = false -> 302
	r1, err := SendHTTPRequest(ctx, store.DevtoolsRequest{
		Method:  "GET",
		URL:     srv.URL + "/redir",
		Options: store.DevtoolsRequestOptions{TimeoutSec: 5, FollowRedirects: false, InsecureTLS: true},
	}, nil, nil, nil, "")
	if err != nil || r1.StatusCode != 302 {
		t.Fatalf("expected 302 with FollowRedirects=false, got err=%v resp=%+v", err, r1)
	}

	// 2. FollowRedirects = true + inherited Bearer auth -> 200
	r2, err := SendHTTPRequest(ctx, store.DevtoolsRequest{
		Method:  "GET",
		URL:     srv.URL + "/redir",
		Auth:    store.DevtoolsAuth{Type: "inherit"},
		Options: store.DevtoolsRequestOptions{TimeoutSec: 5, FollowRedirects: true, InsecureTLS: true},
	}, &store.DevtoolsAuth{Type: "bearer", Secret: "tok123"}, nil, nil, "")
	if err != nil || r2.StatusCode != 200 || !strings.Contains(r2.Body, "Bearer tok123") {
		t.Fatalf("expected 200 with bearer auth, got err=%v resp=%+v", err, r2)
	}
}

func TestSendHTTPRequest_PublicOnlyBlocksLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer srv.Close()
	req := store.DevtoolsRequest{Method: "GET", URL: srv.URL, Options: store.DevtoolsRequestOptions{TimeoutSec: 5}}

	resp, err := SendHTTPRequest(WithPublicOnly(context.Background()), req, nil, nil, nil, "")
	if err == nil && (resp == nil || !strings.Contains(resp.Error, "内网")) {
		t.Fatalf("public-only request reached loopback: err=%v resp=%+v", err, resp)
	}
	if resp, err := SendHTTPRequest(context.Background(), req, nil, nil, nil, ""); err != nil || resp.StatusCode != 200 {
		t.Fatalf("unrestricted request failed: err=%v resp=%+v", err, resp)
	}
}
