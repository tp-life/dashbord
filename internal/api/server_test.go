package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/internal/api"
	"dashbord/internal/crypto"
	"dashbord/internal/deployer"
	"dashbord/internal/store"
)

func TestAPIWorkflowAndSecretRedaction(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	eng := &deployer.Engine{Store: st, ArtifactsDir: filepath.Join(dir, "artifacts")}
	router := api.NewServer(st, eng).Router()

	doReq := func(method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Embedded SPA HTML served
	rec := doReq(http.MethodGet, "/", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Dashbord") {
		t.Fatalf("GET /: status=%d body=%q", rec.Code, rec.Body.String())
	}

	// 2. Create Host and ensure raw password is NEVER returned in JSON
	hostBody := `{"name":"Test Ubuntu","host":"10.0.0.5","port":22,"username":"ubuntu","auth_type":"password","password":"top-secret-password","use_ssh_pass_for_sudo":true}`
	rec = doReq(http.MethodPost, "/api/hosts", hostBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/hosts: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "top-secret-password") {
		t.Fatalf("raw password leaked in API response: %s", rec.Body.String())
	}
	var createdHost store.Host
	if err := json.Unmarshal(rec.Body.Bytes(), &createdHost); err != nil || !createdHost.HasPassword {
		t.Fatalf("expected has_password=true, got %+v", createdHost)
	}

	// 3. Create Project + Deployment + Preview Caddyfile
	projBody := `{"name":"Web Portal","service_type":"frontend","local_dir":"` + dir + `","artifact_mappings":[{"source":".","target":"."}]}`
	rec = doReq(http.MethodPost, "/api/projects", projBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/projects: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var createdProj store.Project
	_ = json.Unmarshal(rec.Body.Bytes(), &createdProj)

	depPayload, _ := json.Marshal(map[string]any{
		"project_id":    createdProj.ID,
		"host_id":       createdHost.ID,
		"process_mode":  "static",
		"caddy_enabled": true,
	})
	rec = doReq(http.MethodPost, "/api/deployments", string(depPayload))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/deployments: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var createdDep store.Deployment
	_ = json.Unmarshal(rec.Body.Bytes(), &createdDep)

	caddyReq := `{"caddy_config":{"mode":"port","listen_addr":":9000","serve_static":true,"spa_fallback":true,"upstreams":[{"path":"/api/*","target":"127.0.0.1:8080","strip_prefix":true}]}}`
	rec = doReq(http.MethodPost, "/api/deployments/"+createdDep.ID+"/caddy/preview", caddyReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("caddy preview: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var preview struct {
		Snippet string `json:"snippet"`
	}
	_ = json.NewDecoder(bytes.NewReader(rec.Body.Bytes())).Decode(&preview)
	if !strings.Contains(preview.Snippet, "handle_path /api/*") || !strings.Contains(preview.Snippet, "try_files {path} /index.html") {
		t.Fatalf("unexpected caddy preview:\n%s", preview.Snippet)
	}

	// 4. Local FS list works
	rec = doReq(http.MethodGet, "/api/fs/list?path="+dir, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/fs/list: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 5. Direct local folder import (no manual compression, no build command needed)
	importPayload, _ := json.Marshal(map[string]any{"path": dir, "arch": "any", "notes": "direct folder"})
	rec = doReq(http.MethodPost, "/api/projects/"+createdProj.ID+"/artifacts/import-local", string(importPayload))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST import-local: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 6. Cloudflare encrypted config never leaks raw API token
	cfBody := `{"api_token":"cf_secret_token_9876543210","default_zone_id":"z1","default_zone_name":"tping.life","default_proxied":true}`
	rec = doReq(http.MethodPut, "/api/cloudflare/config", cfBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/cloudflare/config: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "cf_secret_token_9876543210") {
		t.Fatalf("raw Cloudflare token leaked in API response: %s", rec.Body.String())
	}
	var cfCfg store.CloudflareConfig
	if err := json.Unmarshal(rec.Body.Bytes(), &cfCfg); err != nil || !cfCfg.Configured || !cfCfg.DefaultProxied {
		t.Fatalf("unexpected cfCfg: %+v", cfCfg)
	}

	// 7. Init tasks listing returns JSON array
	rec = doReq(http.MethodGet, "/api/init-tasks", "")
	if rec.Code != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(rec.Body.String()), "[") {
		t.Fatalf("GET /api/init-tasks: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 8. Batch multi-instance deployment creation (2 replicas on same host)
	batchBody, _ := json.Marshal(map[string]any{
		"project_id":        createdProj.ID,
		"host_ids":          []string{createdHost.ID},
		"replicas_per_host": 2,
		"instance_prefix":   "edge",
		"template": map[string]any{
			"process_mode": "docker",
			"docker_config": map[string]any{
				"deploy_mode": "image",
				"image":       "nginx:alpine",
			},
		},
	})
	rec = doReq(http.MethodPost, "/api/deployments/batch", string(batchBody))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/deployments/batch: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var batchCreated []store.Deployment
	if err := json.Unmarshal(rec.Body.Bytes(), &batchCreated); err != nil || len(batchCreated) != 2 {
		t.Fatalf("expected 2 batch deployments, got %d (%s)", len(batchCreated), rec.Body.String())
	}
	if batchCreated[0].InstanceName == batchCreated[1].InstanceName || batchCreated[0].ProcessMode != "docker" {
		t.Fatalf("unexpected batch instances: %+v", batchCreated)
	}

	// 9. Cross-Origin CSRF Guard blocks requests from external Origin
	csrfReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9527/api/hosts", strings.NewReader(`{}`))
	csrfReq.Host = "127.0.0.1:9527"
	csrfReq.Header.Set("Origin", "https://malicious-site.example")
	csrfRec := httptest.NewRecorder()
	router.ServeHTTP(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for cross-origin request, got %d (%s)", csrfRec.Code, csrfRec.Body.String())
	}

	// 10. Private IP host via jump host warns when syncing Cloudflare DNS without use_jump_ip
	privHostBody := `{"name":"VPC Inner","host":"10.0.1.99","port":22,"username":"ubuntu","auth_type":"password","password":"p","jump_host_id":"` + createdHost.ID + `"}`
	rec = doReq(http.MethodPost, "/api/hosts", privHostBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create private host: %d %s", rec.Code, rec.Body.String())
	}
	var privHost store.Host
	_ = json.Unmarshal(rec.Body.Bytes(), &privHost)

	dnsPrivate := `{"domain":"inner.tping.life","host_id":"` + privHost.ID + `"}`
	rec = doReq(http.MethodPost, "/api/cloudflare/records/upsert", dnsPrivate)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "内网私有地址") {
		t.Fatalf("expected private IP DNS guard error, got %d: %s", rec.Code, rec.Body.String())
	}

	// 11. Panel password lock enforces 401 until logged in
	rec = doReq(http.MethodPut, "/api/settings/panel", `{"new_password":"my-panel-lock-pass"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings/panel: %d %s", rec.Code, rec.Body.String())
	}
	// Request without cookie/bearer is now 401
	rec = doReq(http.MethodGet, "/api/hosts", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when panel password enabled, got %d", rec.Code)
	}
	// Login sets session cookie and unlocks API
	loginRec := doReq(http.MethodPost, "/api/auth/login", `{"password":"my-panel-lock-pass"}`)
	if loginRec.Code != http.StatusOK || len(loginRec.Result().Cookies()) == 0 {
		t.Fatalf("POST /api/auth/login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	authedReq := httptest.NewRequest(http.MethodGet, "/api/hosts", nil)
	authedReq.AddCookie(loginRec.Result().Cookies()[0])
	authedRec := httptest.NewRecorder()
	router.ServeHTTP(authedRec, authedReq)
	if authedRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with session cookie, got %d", authedRec.Code)
	}
}
