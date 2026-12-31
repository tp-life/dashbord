// 临时宿主通过真实能力总线装配项目和部署，验证请求授权及配置脱敏。
package apphost_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"

	"dashbord/internal/apphost"
	"dashbord/internal/store"
	"dashbord/internal/webui"
	"dashbord/modules/deploy"
	"dashbord/modules/deploy/deployer"
	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/model"
	projects "dashbord/modules/projects"
)

// TestAPIWorkflowAndSecretRedaction 接收 t（*testing.T），无返回值。
// 在临时宿主验证项目和部署操作，权限失败、凭据泄漏或持久化异常均中止测试。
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

	// 先注入宿主总线，再创建部署读取器。只允许查询通过这条总线实际注册的提供者。
	b := broker.New(nil, nil)
	st.SetModuleBroker(b)
	recs := st.DeployRecords()
	eng := &deployer.Engine{Store: recs, ArtifactsDir: filepath.Join(dir, "artifacts")}
	router := apphost.New(st, b, projects.NewWithStore(st.ProjectsStore()), deploy.NewServer(recs, eng)).Router()

	// doReq 以本机地址访问宿主。method、target、body 均为 string，分别表示方法、路径和可选的 JSON 请求体。
	// 返回 *httptest.ResponseRecorder，由各步骤检查错误响应。无效的方法或路径会使 httptest.NewRequest 触发 panic。
	doReq := func(method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Host = "127.0.0.1:9527"
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 发布流程先测试再构建前端。只接受内嵌资源处理器自身返回的缺包响应，
	// 避免绑定内核的提示文案，也避免把首页路由丢失产生的普通 404 当成成功。
	rec := doReq(http.MethodGet, "/", "")
	if rec.Code == http.StatusNotFound {
		want := httptest.NewRecorder()
		webui.Handler().ServeHTTP(want, httptest.NewRequest(http.MethodGet, "/", nil))
		if want.Code != http.StatusNotFound || !bytes.Equal(rec.Body.Bytes(), want.Body.Bytes()) {
			t.Fatalf("GET /: unexpected 404 body=%q, embedded handler status=%d", rec.Body.String(), want.Code)
		}
	} else if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Dashbord") {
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
	var createdHost deploymodel.Host
	if err := json.Unmarshal(rec.Body.Bytes(), &createdHost); err != nil || !createdHost.HasPassword {
		t.Fatalf("expected has_password=true, got %+v", createdHost)
	}

	// 3. Create Project + Deployment + Preview Caddyfile
	projBody := `{"name":"Web Portal","service_type":"frontend","local_dir":"` + dir + `","artifact_mappings":[{"source":".","target":"."}]}`
	rec = doReq(http.MethodPost, "/api/projects", projBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/projects: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var createdProj projects.Project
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
	var createdDep deploymodel.Deployment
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
	var cfCfg model.CloudflareConfig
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
	var batchCreated []deploymodel.Deployment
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
	var privHost deploymodel.Host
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
	authedReq.Host = "127.0.0.1:9527"
	authedReq.AddCookie(loginRec.Result().Cookies()[0])
	authedRec := httptest.NewRecorder()
	router.ServeHTTP(authedRec, authedReq)
	if authedRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with session cookie, got %d", authedRec.Code)
	}

	// 12. Logout invalidates the session server-side (old cookie is rejected afterwards)
	sessCookie := loginRec.Result().Cookies()[0]
	logoutReq := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	logoutReq.Host = "127.0.0.1:9527"
	logoutReq.AddCookie(sessCookie)
	router.ServeHTTP(httptest.NewRecorder(), logoutReq)
	replayReq := httptest.NewRequest(http.MethodGet, "/api/hosts", nil)
	replayReq.Host = "127.0.0.1:9527"
	replayReq.AddCookie(sessCookie)
	replayRec := httptest.NewRecorder()
	router.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for cookie after logout, got %d", replayRec.Code)
	}

	// 13. Repeated wrong passwords are throttled
	var lastCode int
	for i := 0; i < 6; i++ {
		lastCode = doReq(http.MethodPost, "/api/auth/login", `{"password":"wrong"}`).Code
	}
	if lastCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after repeated failed logins, got %d", lastCode)
	}
}

func TestHostHeaderGuardBlocksDNSRebinding(t *testing.T) {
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
	recs := st.DeployRecords()
	srv := apphost.New(st, deploy.NewServer(recs, &deployer.Engine{Store: recs, ArtifactsDir: filepath.Join(dir, "artifacts")}))
	srv.AllowedHosts = []string{"dash.internal"}
	router := srv.Router()

	cases := []struct {
		host, origin string
		want         int
	}{
		{"evil.example:9527", "http://evil.example:9527", http.StatusForbidden}, // rebinding: Origin == Host
		{"evil.example:9527", "", http.StatusForbidden},
		{"127.0.0.1:9527", "", http.StatusOK},
		{"localhost:9527", "http://localhost:9527", http.StatusOK},
		{"[::1]:9527", "", http.StatusOK},
		{"192.168.1.10:9527", "http://192.168.1.10:9527", http.StatusOK},
		{"dash.internal:9527", "http://dash.internal:9527", http.StatusOK},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		req.Host = c.host
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("Host=%s Origin=%s: got %d, want %d", c.host, c.origin, rec.Code, c.want)
		}
	}
}

// TestUploadArtifactFileBeforeFields 接收 t（*testing.T）验证文件先到时的上传流程。无返回值，建库、上传或校验失败即报错。
func TestUploadArtifactFileBeforeFields(t *testing.T) {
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
	// 上传需要查询真实项目，在同一临时工作台显式注册项目能力。
	b := broker.New(nil, nil)
	st.SetModuleBroker(b)
	recs := st.DeployRecords()
	router := apphost.New(st, b, projects.NewWithStore(st.ProjectsStore()), deploy.NewServer(recs, &deployer.Engine{Store: recs, ArtifactsDir: filepath.Join(dir, "artifacts")})).Router()

	proj, err := st.ProjectsStore().CreateProject(projects.Project{Name: "Uploader", ServiceType: "binary"})
	if err != nil {
		t.Fatal(err)
	}

	// The web UI appends the file part BEFORE arch/notes; the streaming parser must handle that order.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "server-bin")
	_, _ = fw.Write([]byte("#!/bin/sh\necho hi\n"))
	_ = mw.WriteField("arch", "arm64")
	_ = mw.WriteField("notes", "uploaded in test")
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/projects/"+proj.ID+"/artifacts/upload", &body)
	req.Host = "127.0.0.1:9527"
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}
	var art deploymodel.Artifact
	if err := json.Unmarshal(rec.Body.Bytes(), &art); err != nil {
		t.Fatal(err)
	}
	if art.Arch != "arm64" || art.Notes != "uploaded in test" || art.SizeBytes == 0 {
		t.Fatalf("fields sent after the file were lost: %+v", art)
	}
}
