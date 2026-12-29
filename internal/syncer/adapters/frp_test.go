// 以独立设备验证穿透目录的同步、凭据策略和备份恢复。
package adapters_test

import (
	"context"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	frpmod "dashbord/modules/frp"
)

// TestFrpServerDirectorySyncAndClientExclusion 使用 t（测试上下文）验证服务端同步与本机隔离，无返回值。
// 各设备使用独立临时库和内存后端，凭据泄漏、冲突未收敛、恢复缺项或回环上传都使测试失败。
func TestFrpServerDirectorySyncAndClientExclusion(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModFrp: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(newFrpAdapter(devA.st))
	devB.eng.Register(newFrpAdapter(devB.st))

	// 默认关闭凭据，服务端目录不应导出令牌和管理密码。
	srvManaged := &frpmod.FrpServer{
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
	srvExt := &frpmod.FrpServer{
		HostID:   frpmod.NewExternalFrpHostID(),
		Addr:     "ext.example.com",
		BindPort: 7001,
		Token:    "ext-token",
	}
	if err := devA.st.FrpStore().UpsertFrpServer(srvExt); err != nil {
		t.Fatal(err)
	}

	// 客户端与隧道仅运行在设备甲，若传播到设备乙将争用端口。
	cliA := &frpmod.FrpClient{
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
	if err := devA.st.FrpStore().SaveFrpProxy(&frpmod.FrpProxy{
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

	// 核对设备乙收到两个服务端并保留主机弱引用，凭据和本地隧道均不应出现。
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
		t.Fatal("credentials leaked when sync_credentials=false: check failed")
	}
	if gotManagedB.AllowPorts != "6000-7000,8000" {
		t.Fatalf("unexpected AllowPorts on B: %q", gotManagedB.AllowPorts)
	}

	// 两端收敛后再次同步，防止远端合入重新写入出站队列。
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

	// 双方都允许同步凭据后才传输令牌和管理密码。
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
		t.Fatal("credentials did not sync when sync_credentials=true: check failed")
	}

	// 设备甲先推送，设备乙在离线期间稍后修改，按逻辑时钟保留乙的值并回传。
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

	// 删除外部服务端后，设备乙应按归一化地址与端口识别墓碑。
	if err := devA.st.FrpStore().DeleteFrpServer(srvExt.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	serversB, _ = devB.st.FrpStore().ListFrpServers()
	if len(serversB) != 1 {
		t.Fatalf("expected deletion to propagate to B (1 server left), got %d", len(serversB))
	}

	// 使用整机备份把穿透模块恢复到没有任何主机记录的第三台设备。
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
