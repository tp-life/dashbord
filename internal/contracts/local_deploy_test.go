package contracts_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"

	"dashbord/internal/store"
	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/localsvc"
)

// Deploying a process to this machine runs it as a 本机服务 managed service: deploy (the deployer
// and the monitor's start/stop) and localsvc meet only through the host's deployment records, so
// the test runs on the host store (moved here from modules/deploy/deployer in Phase 2D).

func openHostStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestLocalDeploySupervisedProcessAndRollback(t *testing.T) {
	host := openHostStore(t)
	st := host.DeployRecords()
	dataDir := t.TempDir()

	localMod, err := localsvc.NewWithStore(host.LocalServicesStore(), filepath.Join(dataDir, "local"))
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

	proj, err := st.CreateProject(model.Project{
		Name:             "Local Supervised App",
		Slug:             "local-sup-app",
		ServiceType:      "binary",
		LocalDir:         srcDir,
		BuildCommand:     "go build -o server .",
		ArtifactMappings: []model.ArtifactMapping{{Source: "server", Target: "server", Executable: true}},
		DefaultExecStart: "./server",
		DefaultEnvVars:   []model.EnvVar{{Key: "APP_GREETING", Value: "from-project"}},
		Kind:             model.ProjectKindDeploy,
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
	svc, err := host.LocalServicesStore().GetLocalService(depAfterV1.LocalServiceID)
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
