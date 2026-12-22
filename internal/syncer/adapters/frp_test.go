package adapters_test

import (
	"context"
	"testing"
	"time"

	"dashbord/internal/store"
	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
	"github.com/tp-life/workbench/syncer"
)

func TestFrpServerDirectorySyncAndClientExclusion(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModFrp: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(newFrpAdapter(devA.st))
	devB.eng.Register(newFrpAdapter(devB.st))

	// 1. Default sync_credentials = false: servers sync without Token/DashboardPass.
	srvManaged := &hostmodel.FrpServer{
		HostID:        "weak-host-1", // weak cross-module ref (host does not exist on B)
		Addr:          "frp.example.com",
		BindPort:      7000,
		SubdomainHost: "t.example.com",
		VhostHTTPPort: 8080,
		AllowPorts:    "6000-7000,8000",
		DashboardPort: 7500,
		DashboardAddr: "127.0.0.1",
		DashboardUser: "admin",
		Version:       "0.61.1",
		Managed:       true,
		Token:         "super-secret-token",
		DashboardPass: "super-secret-pass",
		Options:       `{"bind_port":7000,"custom":"oidc_secret = 123"}`,
	}
	if err := devA.st.FrpStore().UpsertFrpServer(srvManaged); err != nil {
		t.Fatal(err)
	}
	srvExt := &hostmodel.FrpServer{
		HostID:   hostmodel.NewExternalFrpHostID(),
		Addr:     "ext.example.com",
		BindPort: 7001,
		Token:    "ext-token",
	}
	if err := devA.st.FrpStore().UpsertFrpServer(srvExt); err != nil {
		t.Fatal(err)
	}

	// Create local frpc client and tunnels on A — MUST NEVER sync to B.
	cliA := &hostmodel.FrpClient{
		ServerID:  srvManaged.ID,
		HostID:    "",
		Name:      "mac-a",
		AdminPort: 7400,
		AdminUser: "admin",
		AdminPass: "cli-pass",
	}
	if err := devA.st.FrpStore().UpsertFrpClient(cliA); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.FrpStore().SaveFrpProxy(&hostmodel.FrpProxy{
		ClientID: cliA.ID, Name: "ssh", Type: "tcp", LocalIP: "127.0.0.1", LocalPort: 22, RemotePort: 6022, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Verify B received both servers (including weak host ref) with secrets stripped, and ZERO clients/proxies.
	serversB, err := devB.st.FrpStore().ListFrpServers()
	if err != nil {
		t.Fatal(err)
	}
	if len(serversB) != 2 {
		t.Fatalf("expected 2 frp_servers on B, got %d", len(serversB))
	}
	clientsB, _ := devB.st.FrpStore().ListFrpClients()
	proxiesB, _ := devB.st.FrpStore().ListFrpProxies("")
	if len(clientsB) != 0 || len(proxiesB) != 0 {
		t.Fatalf("frpc/proxies must NEVER sync: got %d clients, %d proxies", len(clientsB), len(proxiesB))
	}
	gotManagedB, err := devB.st.FrpStore().GetFrpServerByHost("weak-host-1")
	if err != nil {
		t.Fatalf("managed server with weak host ref missing on B: %v", err)
	}
	if gotManagedB.Token != "" || gotManagedB.DashboardPass != "" {
		t.Fatalf("credentials leaked when sync_credentials=false: token=%q pass=%q", gotManagedB.Token, gotManagedB.DashboardPass)
	}
	if gotManagedB.AllowPorts != "6000-7000,8000" {
		t.Fatalf("unexpected AllowPorts on B: %q", gotManagedB.AllowPorts)
	}

	// 2. Verify 0-byte upload after convergence (no ping-pong).
	be.UploadedBytes = 0
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 uploaded bytes after convergence, got %d", be.UploadedBytes)
	}

	// 3. Enable sync_credentials on both -> secrets now sync cleanly.
	for _, dev := range []*testDevice{devA, devB} {
		cfg, _ := dev.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = dev.st.SaveSyncSettings(cfg)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	gotManagedB, _ = devB.st.FrpStore().GetFrpServerByHost("weak-host-1")
	if gotManagedB.Token != "super-secret-token" || gotManagedB.DashboardPass != "super-secret-pass" {
		t.Fatalf("credentials did not sync when sync_credentials=true: token=%q pass=%q", gotManagedB.Token, gotManagedB.DashboardPass)
	}

	// 4. Offline concurrent conflict: A updates and pushes earlier, B is offline and updates later -> B wins LWW and pushes back to A.
	srvManaged.AllowPorts = "6000-6500"
	if err := devA.st.FrpStore().UpsertFrpServer(srvManaged); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(25 * time.Millisecond)
	gotManagedB.AllowPorts = "7000-7500"
	if err := devB.st.FrpStore().UpsertFrpServer(gotManagedB); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	finalA, _ := devA.st.FrpStore().GetFrpServerByHost("weak-host-1")
	finalB, _ := devB.st.FrpStore().GetFrpServerByHost("weak-host-1")
	if finalA.AllowPorts != "7000-7500" || finalB.AllowPorts != "7000-7500" {
		t.Fatalf("conflict did not converge to newer HLC: A=%q B=%q", finalA.AllowPorts, finalB.AllowPorts)
	}

	// 5. Delete external server on A -> propagates to B; then backup & restore on fresh device C.
	if err := devA.st.FrpStore().DeleteFrpServer(srvExt.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	serversB, _ = devB.st.FrpStore().ListFrpServers()
	if len(serversB) != 1 {
		t.Fatalf("expected deletion to propagate to B (1 server left), got %d", len(serversB))
	}

	// Backup from A and restore onto brand new device C.
	backupInfo, err := devA.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatalf("CreateDeviceBackup: %v", err)
	}
	devC := newTestDevice(t, be, "Restore-C", mods)
	devC.eng.Register(newFrpAdapter(devC.st))
	cfgC, _ := devC.st.GetSyncSettings()
	cfgC.SyncCredentials = true
	_, _ = devC.st.SaveSyncSettings(cfgC)
	if _, err := devC.eng.RestoreDeviceBackup(ctx, backupInfo["key"].(string), []string{store.SyncModFrp}); err != nil {
		t.Fatalf("RestoreDeviceBackup: %v", err)
	}
	restoredC, err := devC.st.FrpStore().GetFrpServerByHost("weak-host-1")
	if err != nil {
		t.Fatalf("restored frp_server missing on C: %v", err)
	}
	if restoredC.Token != "super-secret-token" || restoredC.AllowPorts != "7000-7500" {
		t.Fatalf("restored frp_server mismatch: %+v", restoredC)
	}
}
