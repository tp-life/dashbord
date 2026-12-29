package deployer_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/crypto"

	"dashbord/modules/deploy"
	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/deploytest"
	deploystore "dashbord/modules/deploy/store"
	"dashbord/modules/hostkit/model"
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

	proj, err := st.CreateProject(records.Project{
		Name:             "Local Demo API",
		Slug:             "local-demo-api",
		ServiceType:      "binary",
		DefaultRemoteDir: "/opt/dashbord/apps/local-demo-api",
		DefaultExecStart: "./server",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	// Creating a local deployment without specifying RemoteDir/ProcessMode defaults to user-space ~/.dashbord/apps/<slug> and "process"
	dep, err := st.CreateDeployment(deploymodel.Deployment{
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
	if _, err := st.UpdateHost(model.LocalHostID, deploymodel.HostInput{Name: "x", Host: "1.2.3.4", Username: "root"}); err == nil {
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

func TestLocalDeployServerProfileGuard(t *testing.T) {
	st := openTestStore(t)
	guardErr := errors.New("服务器模式默认关闭本机执行，需设置 DASHBORD_ALLOW_EXEC=1")

	proj, err := st.CreateProject(records.Project{
		Name:        "Guarded App",
		Slug:        "guarded-app",
		ServiceType: "binary",
	})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(deploymodel.Deployment{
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
