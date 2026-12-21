package deployer_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	deploystore "github.com/tp-life/dashbord/modules/deploy/store"
	"github.com/tp-life/dashbord/modules/hostkit/model"
	projects "github.com/tp-life/dashbord/modules/projects"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/dashbord/modules/deploy"
	"github.com/tp-life/dashbord/modules/deploy/deployer"
	"github.com/tp-life/dashbord/modules/deploy/deploytest"
	"github.com/tp-life/dashbord/modules/deploy/monitor"
	"github.com/tp-life/dashbord/modules/localsvc"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"

	"github.com/go-chi/chi/v5"
)

func openTestStore(t *testing.T) *deploytest.Records {
	t.Helper()
	dbDir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dbDir, "master.key"))
	if err != nil {
		t.Fatalf("LoadOrCreate cipher: %v", err)
	}
	st, err := deploytest.OpenE(t, filepath.Join(dbDir, "test.db"), cipher)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func freeLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func writeGoHTTPServerSource(t *testing.T, dir, version string, port int) {
	t.Helper()
	goMod := "module localdemo\n\ngo 1.22\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	src := fmt.Sprintf(`package main

import (
	"fmt"
	"net/http"
	"os"
	"strings"
)

func main() {
	cfgBytes, _ := os.ReadFile("config.txt")
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, "%s|%%s|%%s", os.Getenv("APP_GREETING"), strings.TrimSpace(string(cfgBytes)))
	})
	_ = http.ListenAndServe("127.0.0.1:%d", mux)
}
`, version, port)
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLocalDeploymentStoreAndSyncIsolation(t *testing.T) {
	st := openTestStore(t)

	// Zero remote SSH hosts configured
	hosts, err := st.ListHosts()
	if err != nil {
		t.Fatalf("ListHosts: %v", err)
	}
	if len(hosts) != 0 {
		t.Fatalf("expected 0 hosts initially, got %d", len(hosts))
	}

	// Synthesized local host is always available via GetHost(model.LocalHostID)
	lh, err := st.GetHost(model.LocalHostID)
	if err != nil {
		t.Fatalf("GetHost(LocalHostID): %v", err)
	}
	if lh.ID != model.LocalHostID || lh.Name != "本机" || lh.Host != "127.0.0.1" || lh.Status != "online" {
		t.Fatalf("unexpected LocalHost: %+v", lh)
	}

	proj, err := st.CreateProject(projects.Project{
		Name:             "Local Demo API",
		Slug:             "local-demo-api",
		ServiceType:      "binary",
		DefaultRemoteDir: "/opt/dashbord/apps/local-demo-api",
		DefaultExecStart: "./server",
		Kind:             projects.ProjectKindDeploy,
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	// Creating a local deployment without specifying RemoteDir/ProcessMode defaults to user-space ~/.dashbord/apps/<slug> and "process"
	dep, err := st.CreateDeployment(model.Deployment{
		ProjectID: proj.ID,
		HostID:    model.LocalHostID,
		ExecStart: "./server",
		AutoStart: true,
	})
	if err != nil {
		t.Fatalf("CreateDeployment(__local__): %v", err)
	}
	if dep.ProcessMode != "process" {
		t.Fatalf("expected default ProcessMode='process' for local binary, got %q", dep.ProcessMode)
	}
	if dep.RemoteDir != "~/.dashbord/apps/local-demo-api" {
		t.Fatalf("expected default RemoteDir='~/.dashbord/apps/local-demo-api', got %q", dep.RemoteDir)
	}
	if strings.HasPrefix(dep.EffectiveRemoteDir(), "~/") {
		t.Fatalf("EffectiveRemoteDir should expand '~/' for __local__, got %q", dep.EffectiveRemoteDir())
	}
	if dep.HostName != "本机" || dep.HostAddress != "127.0.0.1" {
		t.Fatalf("unexpected synthesized host fields on deployment: name=%q addr=%q", dep.HostName, dep.HostAddress)
	}

	// Mutating __local__ as a real host row must be rejected and never pollute hosts or sync_outbox (AGENTS.md §1)
	if _, err := st.UpdateHost(model.LocalHostID, model.HostInput{Name: "x", Host: "1.2.3.4", Username: "root"}); err == nil {
		t.Fatalf("UpdateHost(__local__) should fail")
	}
	if err := st.DeleteHost(model.LocalHostID); err == nil {
		t.Fatalf("DeleteHost(__local__) should fail")
	}
	hostsAfter, err := st.ListHosts()
	if err != nil || len(hostsAfter) != 0 {
		t.Fatalf("hosts table must stay empty, got len=%d err=%v", len(hostsAfter), err)
	}
	outbox, err := st.Kernel.PendingOutboxCount(deploystore.SyncModHosts)
	if err != nil {
		t.Fatalf("PendingOutboxCount(hosts): %v", err)
	}
	if outbox != 0 {
		t.Fatalf("expected 0 sync_outbox items for hosts module, got %d", outbox)
	}
}

func TestLocalDeploySupervisedProcessAndRollback(t *testing.T) {
	st := openTestStore(t)
	dataDir := t.TempDir()

	localMod, err := localsvc.NewWithStore(st.LocalServices(), filepath.Join(dataDir, "local"))
	if err != nil {
		t.Fatalf("localsvc.New: %v", err)
	}
	localMod.Deployments = st
	localMod.Start()
	t.Cleanup(func() { _ = localMod.Close() })

	eng := &deployer.Engine{
		Store:        st,
		ArtifactsDir: filepath.Join(dataDir, "artifacts"),
		ProcessCtrl:  localMod,
	}

	port := freeLocalPort(t)
	srcDir := filepath.Join(t.TempDir(), "src-app")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeGoHTTPServerSource(t, srcDir, "v1", port)

	proj, err := st.CreateProject(projects.Project{
		Name:             "Local Supervised App",
		Slug:             "local-sup-app",
		ServiceType:      "binary",
		LocalDir:         srcDir,
		BuildCommand:     "go build -o server .",
		ArtifactMappings: []model.ArtifactMapping{{Source: "server", Target: "server", Executable: true}},
		DefaultExecStart: "./server",
		DefaultEnvVars:   []model.EnvVar{{Key: "APP_GREETING", Value: "from-project"}},
		Kind:             projects.ProjectKindDeploy,
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	deployRoot := filepath.Join(dataDir, "apps", "local-sup-app")
	healthURL := fmt.Sprintf("http://127.0.0.1:%d/health", port)
	dep, err := st.CreateDeployment(model.Deployment{
		ProjectID:          proj.ID,
		HostID:             model.LocalHostID,
		RemoteDir:          deployRoot,
		ProcessMode:        "process",
		ServiceName:        "dashbord-local-sup-app",
		ExecStart:          "./server",
		AutoStart:          true,
		EnvVars:            []model.EnvVar{{Key: "APP_GREETING", Value: "hello-local"}},
		ConfigFiles:        []model.ConfigFile{{Path: "config.txt", Content: "cfg-alpha\n"}},
		HealthCheckType:    "http",
		HealthCheckTarget:  healthURL,
		HealthCheckTimeout: 10,
	})
	if err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// 1. Initial build & rootless local deploy
	rel1, err := eng.Deploy(ctx, dep.ID, deployer.DeployOptions{
		BuildNow: true,
		Action:   "deploy",
	}, nil)
	if err != nil {
		t.Fatalf("Deploy v1 failed: %v (logs:\n%s)", err, rel1Log(rel1))
	}
	if rel1.Status != "success" {
		t.Fatalf("expected success release, got %+v", rel1)
	}

	depAfterV1, err := st.GetDeployment(dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if depAfterV1.LocalServiceID == "" {
		t.Fatalf("expected LocalServiceID to be linked after process deploy")
	}
	svc, err := st.LocalServices().GetLocalService(depAfterV1.LocalServiceID)
	if err != nil {
		t.Fatalf("GetLocalService(%s): %v", depAfterV1.LocalServiceID, err)
	}
	if svc.ProjectID != proj.ID || svc.GroupName != "本地部署" {
		t.Fatalf("unexpected linked LocalService metadata: %+v", svc)
	}

	bodyV1 := mustHTTPGet(t, healthURL)
	if bodyV1 != "v1|hello-local|cfg-alpha" {
		t.Fatalf("unexpected v1 HTTP response: %q", bodyV1)
	}

	// 2. Modify source to v2 and run incremental redeploy
	time.Sleep(1100 * time.Millisecond) // ensure distinct timestamp version
	writeGoHTTPServerSource(t, srcDir, "v2", port)
	rel2, err := eng.Deploy(ctx, dep.ID, deployer.DeployOptions{
		BuildNow:    true,
		Incremental: true,
		Action:      "deploy",
	}, nil)
	if err != nil {
		t.Fatalf("Deploy v2 failed: %v (logs:\n%s)", err, rel1Log(rel2))
	}
	if bodyV2 := mustHTTPGet(t, healthURL); bodyV2 != "v2|hello-local|cfg-alpha" {
		t.Fatalf("unexpected v2 HTTP response: %q", bodyV2)
	}

	vers, err := eng.ListRemoteReleases(ctx, dep.ID)
	if err != nil {
		t.Fatalf("ListRemoteReleases: %v", err)
	}
	if len(vers) < 2 {
		t.Fatalf("expected at least 2 local release versions, got %v", vers)
	}

	// 3. Instant rollback back to v1
	if _, err := eng.Rollback(ctx, dep.ID, rel1.Version, nil); err != nil {
		t.Fatalf("Rollback to %s failed: %v", rel1.Version, err)
	}
	if bodyRolled := mustHTTPGet(t, healthURL); bodyRolled != "v1|hello-local|cfg-alpha" {
		t.Fatalf("unexpected HTTP response after rollback: %q", bodyRolled)
	}

	// 4. Stop & start via monitor controller
	depStopped, _, err := monitor.ControlDeploymentWithController(ctx, st, localMod, dep.ID, "stop")
	if err != nil {
		t.Fatalf("ControlDeployment stop: %v", err)
	}
	if depStopped.RuntimeStatus != "stopped" {
		t.Fatalf("expected RuntimeStatus='stopped', got %q", depStopped.RuntimeStatus)
	}
	if _, _, err := monitor.ControlDeploymentWithController(ctx, st, localMod, dep.ID, "start"); err != nil {
		t.Fatalf("ControlDeployment start: %v", err)
	}
	if bodyRestarted := mustHTTPGet(t, healthURL); bodyRestarted != "v1|hello-local|cfg-alpha" {
		t.Fatalf("unexpected HTTP response after restart: %q", bodyRestarted)
	}

	// 5. Cleanup local deployment resources (must remove deployRoot & LocalService, while keeping srcDir intact)
	depFinal, _ := st.GetDeployment(dep.ID)
	if _, err := eng.CleanupRemoteResources(ctx, depFinal, deployer.CleanupOptions{
		CleanupService: true,
		CleanupFiles:   true,
	}); err != nil {
		t.Fatalf("CleanupRemoteResources: %v", err)
	}
	if _, err := os.Stat(deployRoot); !os.IsNotExist(err) {
		t.Fatalf("expected deployRoot %s to be removed, stat err=%v", deployRoot, err)
	}
	if _, err := os.Stat(filepath.Join(srcDir, "main.go")); err != nil {
		t.Fatalf("source directory %s must never be deleted during deployment cleanup: %v", srcDir, err)
	}
}

func TestLocalDeployServerProfileGuard(t *testing.T) {
	st := openTestStore(t)
	guardErr := errors.New("服务器模式默认关闭本机执行，需设置 DASHBORD_ALLOW_EXEC=1")

	proj, err := st.CreateProject(projects.Project{
		Name:        "Guarded App",
		Slug:        "guarded-app",
		ServiceType: "binary",
		Kind:        projects.ProjectKindDeploy,
	})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(model.Deployment{
		ProjectID:   proj.ID,
		HostID:      model.LocalHostID,
		RemoteDir:   filepath.Join(t.TempDir(), "guarded"),
		ProcessMode: "process",
		ExecStart:   "./app",
	})
	if err != nil {
		t.Fatal(err)
	}

	eng := &deployer.Engine{
		Store:        st,
		ArtifactsDir: filepath.Join(t.TempDir(), "artifacts"),
		LocalGuard:   func() error { return guardErr },
	}
	if _, err := eng.Deploy(context.Background(), dep.ID, deployer.DeployOptions{BuildNow: true}, nil); !errors.Is(err, guardErr) {
		t.Fatalf("expected Deploy to fail with LocalGuard error, got %v", err)
	}

	srv := deploy.NewServer(st, eng)
	srv.LocalGuard = func() error { return guardErr }
	r := chi.NewRouter()
	r.Route("/api", srv.Mount)
	req := httptest.NewRequest(http.MethodPost, "/api/deployments", bytes.NewBufferString(fmt.Sprintf(`{"project_id":%q,"host_id":%q,"exec_start":"./app"}`, proj.ID, model.LocalHostID)))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected HTTP 403 when LocalGuard blocks __local__, got %d (%s)", rec.Code, rec.Body.String())
	}
}

func rel1Log(rel *model.Release) string {
	if rel == nil {
		return "<nil release>"
	}
	return rel.LogOutput
}

func mustHTTPGet(t *testing.T, url string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return string(b)
			}
			lastErr = fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(b))
		} else {
			lastErr = err
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("GET %s failed: %v", url, lastErr)
	return ""
}
