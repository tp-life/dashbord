package adapters_test

import (
	"context"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	"dashbord/internal/syncer/adapters"
	"dashbord/modules/remoteaccess"
	"dashbord/modules/remoteaccess/domain"
)

func newRemoteAccessStore(t *testing.T, dev *testDevice) *remoteaccess.Store {
	t.Helper()
	wb, err := dev.st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule(remoteaccess.SyncModRemoteAccess, remoteaccess.Migrations()); err != nil {
		t.Fatal(err)
	}
	st := remoteaccess.NewStore(wb)
	dev.eng.Register(remoteaccess.NewSyncAdapter(st))
	return st
}

// TestRemoteAccessDualDeviceSyncAndBackupRestore 覆盖方案 §5.2 #8 / 验收项 A07：
// 双向增改删、排序、分组与成员、默认档案、跨模块弱引用、离线并发冲突、凭据开关隔离、
// 二次同步 0 字节防回环、本地策略/历史不泄露、以及整机按模块恢复往返。
func TestRemoteAccessDualDeviceSyncAndBackupRestore(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModRemoteAccess: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	raA := newRemoteAccessStore(t, devA)
	raB := newRemoteAccessStore(t, devB)

	// 1. 设备 A 写入设备、档案（含跨模块弱引用与本机密文）、默认档案、分组、成员、自定义快捷命令与本机策略/历史。
	dev1, err := raA.SaveDevice(&domain.RemoteDevice{
		Identity: domain.DeviceIdentity{
			ControlURL:   "https://controlplane.tailscale.com",
			NetworkID:    "tailnet-home",
			AccountScope: "alice@example.com",
			TargetKind:   domain.TargetKindNode,
			TargetKey:    "node-ubuntu-home",
		},
		Alias:     "家中 Ubuntu",
		Favorite:  true,
		SortOrder: 1,
		OSHint:    "linux",
	}, 0)
	if err != nil {
		t.Fatal(err)
	}

	prof1, err := raA.SaveProfile(&domain.ConnectionProfile{
		DeviceID:       dev1.ID,
		Name:           "运维账号",
		Purpose:        domain.PurposeTerminal,
		Protocol:       domain.ProtocolSSH,
		Username:       "ops",
		Port:           2222,
		AuthType:       domain.AuthPassword,
		HostRefID:      "weak-host-does-not-exist-on-b",
		OpenMode:       domain.OpenModeEmbedded,
		UseTmux:        true,
		SaveCredential: true,
	}, &domain.ProfileSecret{
		CredentialType: domain.AuthPassword,
		Password:       "super-secret-ssh-pass",
	}, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raA.SetDefaultProfile(dev1.ID, domain.PurposeTerminal, prof1.ID); err != nil {
		t.Fatal(err)
	}
	grp1, err := raA.SaveGroup(&domain.DeviceGroup{Kind: "device", Name: "家庭实验机", SortOrder: 1}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raA.UpsertMember(&domain.GroupMember{GroupID: grp1.ID, ItemType: "device", ItemID: dev1.ID, SortOrder: 1}); err != nil {
		t.Fatal(err)
	}
	cmd1, err := raA.SaveCommand(&domain.QuickCommand{
		Name:      "查看温度",
		GroupName: "硬件",
		Template:  "sensors",
		ReadOnly:  true,
		Favorite:  true,
	}, 0)
	if err != nil {
		t.Fatal(err)
	}

	// 本机中转授权与连接历史：绝不可同步到 B。
	polA, _ := raA.GetPolicy()
	polA.RelayEnabled = true
	polA.RelayGrants = []domain.RelayGrant{{TargetKey: "node-ubuntu-home", Protocols: []string{"ssh"}}}
	_, _ = raA.SavePolicy(polA)
	_ = raA.InsertHistoryStart(domain.HistoryEntry{
		SessionID: "hist-a-1", DeviceID: dev1.ID, DeviceName: "家中 Ubuntu",
		Protocol: "ssh", Purpose: "terminal", Username: "ops", SourcePath: "本机 → 100.64.0.10:2222",
	})

	ctx := context.Background()
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// 校验 B 收到所有便携数据（含弱引用），但未收到密文、未开启中转、未同步历史。
	devB1, err := raB.GetDevice(dev1.ID)
	if err != nil || devB1.Alias != "家中 Ubuntu" || !devB1.Favorite {
		t.Fatalf("device missing or mismatch on B: %+v, %v", devB1, err)
	}
	profB1, err := raB.GetProfile(prof1.ID)
	if err != nil || profB1.HostRefID != "weak-host-does-not-exist-on-b" {
		t.Fatalf("profile/weak-ref mismatch on B: %+v, %v", profB1, err)
	}
	if profB1.HasSavedSecret {
		t.Fatal("credential leaked to B when sync_credentials=false")
	}
	polB, _ := raB.GetPolicy()
	if polB.RelayEnabled || len(polB.RelayGrants) != 0 {
		t.Fatalf("local relay policy must NEVER sync to B: %+v", polB)
	}
	histB, _, _ := raB.ListHistory("", "", "", 20, 0)
	if len(histB) != 0 {
		t.Fatalf("local history must NEVER sync to B, got %d", len(histB))
	}
	memsB, _ := raB.ListMembers(grp1.ID)
	defsB, _ := raB.ListDefaults()
	cmdsB, _ := raB.ListStoredCommands()
	if len(memsB) != 1 || len(defsB) != 1 || len(cmdsB) != 1 || cmdsB[0].ID != cmd1.ID {
		t.Fatalf("sub-entities missing on B: members=%d defaults=%d cmds=%d", len(memsB), len(defsB), len(cmdsB))
	}

	// 2. 验证收敛后二次同步上传 0 字节（严格防回环）。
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

	// 3. 在 B 本机单独保存自己的凭据；当 sync_credentials=false 时，A 更新档案名称同步到 B 不得覆盖 B 本机凭据。
	if _, err := raB.SaveProfile(profB1, &domain.ProfileSecret{CredentialType: "password", Password: "local-b-secret"}, 0, true); err != nil {
		t.Fatal(err)
	}
	// 使 A 的档案改动时间晚于 B 并推到云端，测试关闭凭据同步时保留本机密文。
	time.Sleep(20 * time.Millisecond)
	prof1.Name = "运维账号-重命名"
	if _, err := raA.SaveProfile(prof1, nil, 0, true); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	secB, clearedB, err := raB.GetProfileSecret(prof1.ID)
	if err != nil || clearedB || secB == nil || secB.Password != "local-b-secret" {
		t.Fatalf("local credential on B must be preserved when sync_credentials=false: sec=%+v cleared=%v err=%v", secB, clearedB, err)
	}

	// 4. 双端开启 sync_credentials -> A 的凭据及单独清除操作均可按契约同步。
	for _, dev := range []*testDevice{devA, devB} {
		cfg, _ := dev.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = dev.st.SaveSyncSettings(cfg)
	}
	time.Sleep(20 * time.Millisecond)
	prof1, _ = raA.GetProfile(prof1.ID)
	if _, err := raA.SaveProfile(prof1, &domain.ProfileSecret{CredentialType: "password", Password: "shared-secret-v2"}, 0, true); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	secB, _, _ = raB.GetProfileSecret(prof1.ID)
	if secB == nil || secB.Password != "shared-secret-v2" {
		t.Fatalf("expected synced credential on B when sync_credentials=true, got %+v", secB)
	}

	// 5. 离线并发编辑设备不同字段（A 改 Notes，B 改 SortOrder），验证合并保留独立改动。
	devAcur, _ := raA.GetDevice(dev1.ID)
	devAcur.Notes = "A 设备备注"
	if _, err := raA.SaveDevice(devAcur, 0); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	devBcur, _ := raB.GetDevice(dev1.ID)
	devBcur.SortOrder = 9
	if _, err := raB.SaveDevice(devBcur, 0); err != nil {
		t.Fatal(err)
	}
	// 在首次上传前读回两端的独立改动，区分写入失败与同步覆盖。
	beforeA, err := raA.GetDevice(dev1.ID)
	if err != nil || beforeA.Notes != "A 设备备注" || beforeA.SortOrder != 1 {
		t.Fatalf("甲端写入异常 %v", err)
	}
	beforeB, err := raB.GetDevice(dev1.ID)
	if err != nil || beforeB.SortOrder != 9 {
		t.Fatalf("乙端写入异常 %v", err)
	}
	t.Logf("同步前已读回 A=%s/%d B=%s/%d", beforeA.Notes, beforeA.SortOrder, beforeB.Notes, beforeB.SortOrder)
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// 追加四轮双向同步，排除状态尚未收敛造成的短暂差异，并逐次检查同步是否返回错误。
	for round := 0; round < 4; round++ {
		if _, err := devA.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := devB.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	finalA, _ := raA.GetDevice(dev1.ID)
	finalB, _ := raB.GetDevice(dev1.ID)
	if finalA.SortOrder != 9 || finalB.SortOrder != 9 || finalA.Notes != "A 设备备注" || finalB.Notes != "A 设备备注" {
		t.Fatalf("合并未保留双端修改 A=%s/%d B=%s/%d", finalA.Notes, finalA.SortOrder, finalB.Notes, finalB.SortOrder)
	}

	// 6. 整机备份并恢复到全新设备 C，验证子项齐全、凭据完整且不会自动开启中转授权。
	backupInfo, err := devA.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatalf("CreateDeviceBackup: %v", err)
	}
	devC := newTestDevice(t, be, "Restore-C", mods)
	raC := newRemoteAccessStore(t, devC)
	cfgC, _ := devC.st.GetSyncSettings()
	cfgC.SyncCredentials = true
	_, _ = devC.st.SaveSyncSettings(cfgC)
	if _, err := devC.eng.RestoreDeviceBackup(ctx, backupInfo["key"].(string), []string{store.SyncModRemoteAccess}); err != nil {
		t.Fatalf("RestoreDeviceBackup: %v", err)
	}

	devC1, err := raC.GetDevice(dev1.ID)
	if err != nil || devC1.Alias != "家中 Ubuntu" || devC1.SortOrder != 9 || devC1.Notes != "A 设备备注" {
		t.Fatalf("restored device missing on C: %+v, %v", devC1, err)
	}
	secC, _, _ := raC.GetProfileSecret(prof1.ID)
	if secC == nil || secC.Password != "shared-secret-v2" {
		t.Fatalf("restored credential missing on C: %+v", secC)
	}
	polC, _ := raC.GetPolicy()
	if polC.RelayEnabled {
		t.Fatal("restore must NEVER automatically enable server relay on C")
	}
	memsC, _ := raC.ListMembers(grp1.ID)
	defsC, _ := raC.ListDefaults()
	if len(memsC) != 1 || len(defsC) != 1 {
		t.Fatalf("restored sub-items incomplete on C: members=%d defaults=%d", len(memsC), len(defsC))
	}
	// 验证双端删除和时间点恢复。先从已经收敛的 A 导出，再从 B 删除并同步回 A。
	adapter := remoteaccess.NewSyncAdapter(raA)
	records, err := adapter.ExportAll(ctx, syncer.ExportOpts{IncludeCredentials: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := raB.DeleteCommand(cmd1.ID); err != nil {
		t.Fatal(err)
	}
	for _, dev := range []*testDevice{devB, devA, devB, devA} {
		if _, err := dev.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, st := range []*remoteaccess.Store{raA, raB} {
		if got, err := st.ListStoredCommands(); err != nil || len(got) != 0 {
			t.Fatalf("删除未收敛 %d %v", len(got), err)
		}
	}
	be.UploadedBytes = 0
	for _, dev := range []*testDevice{devA, devB} {
		if _, err := dev.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("删除后出现回环上传 %d", be.UploadedBytes)
	}
	if _, err := adapter.RestoreSnapshot(ctx, records, syncer.ApplyOpts{IncludeCredentials: true}); err != nil {
		t.Fatal(err)
	}
	if restored, err := raA.GetStoredCommand(cmd1.ID); err != nil || restored.Name != cmd1.Name {
		t.Fatalf("时间点恢复缺少命令 %v", err)
	}
	if members, err := raA.ListMembers(grp1.ID); err != nil || len(members) != 1 {
		t.Fatalf("时间点恢复缺少分组成员 %v", err)
	}
	if secret, _, err := raA.GetProfileSecret(prof1.ID); err != nil || secret == nil || secret.Password != "shared-secret-v2" {
		t.Fatal("时间点恢复缺少凭据")
	}

}

func TestRemoteAccessPreferencesDualDeviceSync(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModPreferences: true}

	devA := newTestDevice(t, be, "Prefs-A", mods)
	devB := newTestDevice(t, be, "Prefs-B", mods)
	wbA, _ := devA.st.WorkbenchStore()
	wbB, _ := devB.st.WorkbenchStore()
	raA := remoteaccess.NewStore(wbA)
	raB := remoteaccess.NewStore(wbB)

	devA.eng.Register(adapters.NewPreferencesAdapter(devA.st, raA.PrefSpecs()...))
	devB.eng.Register(adapters.NewPreferencesAdapter(devB.st, raB.PrefSpecs()...))

	// A 保存远程访问全局偏好 -> 同步到 B
	in := remoteaccess.DefaultRemoteAccessPreferences()
	in.Terminal.Theme = "monokai"
	in.Terminal.FontSize = 15
	in.Desktop.Quality = "hd"
	in.Desktop.ClipboardMode = "auto"
	if _, err := raA.SavePreferences(in); err != nil {
		t.Fatalf("SavePreferences on A: %v", err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync A->cloud: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("sync cloud->B: %v", err)
	}

	gotB, err := raB.GetPreferences()
	if err != nil {
		t.Fatalf("GetPreferences on B: %v", err)
	}
	if gotB.Terminal.Theme != "monokai" || gotB.Terminal.FontSize != 15 || gotB.Desktop.Quality != "hd" || gotB.Desktop.ClipboardMode != "auto" {
		t.Fatalf("synced preferences mismatch on B: %+v", gotB)
	}

	// 二次同步防回环（0 字节上传）
	be.UploadedBytes = 0
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("second sync A: %v", err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("second sync B: %v", err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 uploaded bytes on converged preferences sync, got %d", be.UploadedBytes)
	}
}

func TestRemoteAccessConflictMergeAndSnapshotPrune(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModRemoteAccess: true}

	devA := newTestDevice(t, be, "Conf-A", mods)
	devB := newTestDevice(t, be, "Conf-B", mods)
	raA := newRemoteAccessStore(t, devA)
	raB := newRemoteAccessStore(t, devB)

	for _, d := range []*testDevice{devA, devB} {
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = d.st.SaveSyncSettings(cfg)
	}

	// 建立基线设备与两个不同协议档案（SSH + VNC），同步收敛。
	d1, err := raA.SaveDevice(&domain.RemoteDevice{
		Identity: domain.DeviceIdentity{
			ControlURL: "https://controlplane.tailscale.com", NetworkID: "corp.ts.net", AccountScope: "u@corp",
			TargetKind: domain.TargetKindNode, TargetKey: "node-conf",
		},
		Alias: "ConfNode",
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	pSSH, err := raA.SaveProfile(&domain.ConnectionProfile{
		DeviceID: d1.ID, Name: "SSH", Purpose: domain.PurposeTerminal, Protocol: domain.ProtocolSSH,
		Username: "root", Port: 22, AuthType: domain.AuthPassword, SaveCredential: true,
	}, &domain.ProfileSecret{CredentialType: "password", Password: "pw-v0"}, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	pVNC, err := raA.SaveProfile(&domain.ConnectionProfile{
		DeviceID: d1.ID, Name: "VNC", Purpose: domain.PurposeDesktop, Protocol: domain.ProtocolVNC,
		Port: 5900, AuthType: domain.AuthPassword, SaveCredential: true,
	}, &domain.ProfileSecret{CredentialType: "password", Password: "vnc-v0"}, 0, true)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 双端同步收敛后记录备份，再测试快照回滚清理后建实体。
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	snapBackup, err := devA.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatalf("CreateDeviceBackup: %v", err)
	}

	// 2. 双端离线修改同一 SSH 档案为不同密码 -> 应检出 credential_conflict、封存 SSH 档案但不误封存 VNC 档案。
	pSSHa, _ := raA.GetProfile(pSSH.ID)
	_, _ = raA.SaveProfile(pSSHa, &domain.ProfileSecret{CredentialType: "password", Password: "pw-from-A"}, 0, true)
	time.Sleep(20 * time.Millisecond)
	pSSHb, _ := raB.GetProfile(pSSH.ID)
	_, _ = raB.SaveProfile(pSSHb, &domain.ProfileSecret{CredentialType: "password", Password: "pw-from-B"}, 0, true)

	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	gotSSHb, _ := raB.GetProfile(pSSH.ID)
	gotVNCb, _ := raB.GetProfile(pVNC.ID)
	if !gotSSHb.CredentialSealed {
		t.Fatal("expected conflicting SSH profile sealed on concurrent password edit")
	}
	if gotVNCb.CredentialSealed {
		t.Fatal("unrelated VNC profile on same device must NOT be sealed")
	}
	if !raB.HasUnresolvedSyncConflict(d1.ID, pSSH.ID) {
		t.Fatal("expected HasUnresolvedSyncConflict=true for conflicting profile")
	}

	// 3. 在设备 A 上新建快照之后的额外设备，随后从旧备份恢复 -> 后建设备必须被清理。
	extraDev, err := raA.SaveDevice(&domain.RemoteDevice{
		Identity: domain.DeviceIdentity{
			ControlURL: "https://controlplane.tailscale.com", NetworkID: "corp.ts.net", AccountScope: "u@corp",
			TargetKind: domain.TargetKindNode, TargetKey: "node-post-snapshot",
		},
		Alias: "PostSnap",
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RestoreDeviceBackup(ctx, snapBackup["key"].(string), []string{store.SyncModRemoteAccess}); err != nil {
		t.Fatalf("RestoreDeviceBackup: %v", err)
	}
	if _, err := raA.GetDevice(extraDev.ID); err == nil {
		t.Fatal("expected post-snapshot device to be pruned after snapshot restore")
	}
	if _, err := raA.GetDevice(d1.ID); err != nil {
		t.Fatalf("expected snapshot device to remain after restore: %v", err)
	}
}

func TestRemoteAccessBatch4SyncEdgeCases(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModRemoteAccess: true}

	devA := newTestDevice(t, be, "Edge-A", mods)
	devB := newTestDevice(t, be, "Edge-B", mods)
	raA := newRemoteAccessStore(t, devA)
	raB := newRemoteAccessStore(t, devB)

	// 1. ClearProfileCredential：SyncCredentials=false 不传播清除（保留 B 本机凭据）；开启后传播清除。
	d1, err := raA.SaveDevice(&domain.RemoteDevice{
		Identity: domain.DeviceIdentity{
			ControlURL: "https://controlplane.tailscale.com", NetworkID: "corp.ts.net", AccountScope: "u@corp",
			TargetKind: domain.TargetKindNode, TargetKey: "node-edge-1",
		},
		Alias: "EdgeNode",
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := raA.SaveProfile(&domain.ConnectionProfile{
		DeviceID: d1.ID, Name: "EdgeSSH", Purpose: domain.PurposeTerminal, Protocol: domain.ProtocolSSH,
		Username: "ops", Port: 22, AuthType: domain.AuthPassword, SaveCredential: true,
	}, &domain.ProfileSecret{CredentialType: "password", Password: "a-secret"}, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	// B 本地写入自己密码（此时 SyncCredentials=false）。
	p1B, _ := raB.GetProfile(p1.ID)
	_, _ = raB.SaveProfile(p1B, &domain.ProfileSecret{CredentialType: "password", Password: "b-local-secret"}, 0, true)

	// A 清除凭据并同步 -> 因 SyncCredentials=false，B 应保留本机凭据。
	time.Sleep(20 * time.Millisecond)
	if err := raA.ClearProfileCredential(p1.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	secB, clearedB, _ := raB.GetProfileSecret(p1.ID)
	if clearedB || secB == nil || secB.Password != "b-local-secret" {
		t.Fatalf("expected B local secret preserved when SyncCredentials=false, got sec=%+v cleared=%v", secB, clearedB)
	}

	// 开启双端 SyncCredentials=true 后，A 再次明确清除 -> B 收到清除状态。
	for _, d := range []*testDevice{devA, devB} {
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = d.st.SaveSyncSettings(cfg)
	}
	time.Sleep(20 * time.Millisecond)
	if err := raA.ClearProfileCredential(p1.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	secB2, clearedB2, _ := raB.GetProfileSecret(p1.ID)
	if !clearedB2 && secB2 != nil && secB2.Password != "" {
		t.Fatalf("expected B secret cleared when SyncCredentials=true, got sec=%+v cleared=%v", secB2, clearedB2)
	}

	// 2. 敏感命令模板隔离：A（开凭据）推送敏感命令，B（关凭据）本地有自己的模板，不应被远端非空模板覆盖。
	cfgB, _ := devB.st.GetSyncSettings()
	cfgB.SyncCredentials = false
	_, _ = devB.st.SaveSyncSettings(cfgB)

	cmdA, err := raA.SaveCommand(&domain.QuickCommand{
		Name: "AuthCurl", GroupName: "自定义", Template: "curl -H 'Token: REMOTE_SECRET'", Sensitive: true,
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	// 先把该命令同步到 B，并在 B 本地填入自己的敏感模板。
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	cmdB, err := raB.GetStoredCommand(cmdA.ID)
	if err != nil {
		t.Fatalf("expected sensitive command metadata synced to B: %v", err)
	}
	if cmdB.Template != "" {
		t.Fatalf("expected empty sensitive template on B when SyncCredentials=false, got %q", cmdB.Template)
	}
	cmdB.Template = "curl -H 'Token: LOCAL_B_SECRET'"
	_, _ = raB.SaveCommand(cmdB, 0)
	time.Sleep(20 * time.Millisecond)
	cmdA.Description = "updated desc from A"
	_, _ = raA.SaveCommand(cmdA, 0)
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	cmdBFinal, _ := raB.GetStoredCommand(cmdA.ID)
	if cmdBFinal.Template != "curl -H 'Token: LOCAL_B_SECRET'" {
		t.Fatalf("sensitive template on B must NOT be overwritten when SyncCredentials=false, got %q", cmdBFinal.Template)
	}

	// 3. RestoreSnapshot 损坏载荷整体回滚：原设备记录不得被清空或部分改写。
	adapterA := remoteaccess.NewSyncAdapter(raA)
	_, restoreErr := adapterA.RestoreSnapshot(ctx, []syncer.ChangeRecord{
		{EntityType: remoteaccess.EntityDevice, EntityID: d1.ID, Payload: []byte(`{invalid-json`)},
	}, syncer.ApplyOpts{})
	if restoreErr == nil {
		t.Fatal("expected RestoreSnapshot to fail on corrupt JSON payload")
	}
	if _, err := raA.GetDevice(d1.ID); err != nil {
		t.Fatalf("expected transaction rollback preserving existing device on RestoreSnapshot error: %v", err)
	}
}
