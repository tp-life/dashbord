package adapters_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	wbai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/events"
	"dashbord/internal/store"
	deploymodel "dashbord/modules/deploy/model"
	deploystore "dashbord/modules/deploy/store"
	hostmodel "dashbord/modules/hostkit/model"
	modnotes "dashbord/modules/notes"
)

func newPrefsTestDevice(t *testing.T, be syncer.Backend, name string, mods map[string]bool) *testDevice {
	t.Helper()
	d := newTestDevice(t, be, name, mods)
	d.eng.Register(newPrefsAdapter(d.st))
	return d
}

func TestPreferencesSyncCredentialsBoundaryTypographyIsolationAndBackup(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModPreferences: true}
	devA := newPrefsTestDevice(t, be, "Mac-A", mods)
	devB := newPrefsTestDevice(t, be, "Linux-B", mods)
	ctx := context.Background()

	busB := events.New()
	var prefEvents int
	busB.Tap(func(ev events.Event) {
		if ev.Type == events.TypePreferencesChanged {
			prefEvents++
		}
	})
	devB.eng.Events = busB

	// Pre-set B's local notes typography (must NOT be touched by notes_image_store sync)
	// and B's own local Cloudflare token (must be preserved when sync_credentials=false).
	nsB, _ := devB.st.NotesStore().GetNotesSettings()
	nsB.Theme = "serif"
	if err := devB.st.NotesStore().SaveNotesSettings(nsB); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.SaveCloudflareConfig(hostmodel.CloudflareConfigInput{
		APIToken:        "cf_local_B_keep",
		DefaultZoneID:   "zone-old-b",
		DefaultZoneName: "old.b.example",
	}); err != nil {
		t.Fatal(err)
	}

	// Ensure A's edits are strictly newer than B's initial setup so A wins on first merge.
	time.Sleep(25 * time.Millisecond)

	// A configures all 6 preference entities (including secrets).
	if _, err := devA.st.SaveCloudflareConfig(hostmodel.CloudflareConfigInput{
		APIToken:        "cf_secret_A",
		DefaultZoneID:   "zone-123",
		DefaultZoneName: "example.com",
		DefaultProxied:  true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.SaveAISettings(wbai.Settings{
		Provider: wbai.ProviderOpenAI,
		BaseURL:  "https://api.deepseek.com/v1",
		Model:    "deepseek-chat",
		Effort:   "high",
		ViaProxy: true,
		APIKey:   "sk_secret_A",
	}, false); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.SaveGitHubSettings(store.GitHubSettings{
		Token:       "ghp_secret_A",
		PreferToken: true,
	}, false); err != nil {
		t.Fatal(err)
	}
	nsA, _ := devA.st.NotesStore().GetNotesSettings()
	nsA.Theme = "mono"
	nsA.ImageStore = modnotes.ImageStore{
		Type:       modnotes.ImageStoreS3,
		Provider:   "r2",
		Endpoint:   "https://img.r2.example",
		Region:     "auto",
		Bucket:     "notes-public",
		AccessKey:  "ak-pub",
		SecretKey:  "s3_secret_A",
		Prefix:     "notes/{yyyy}/{mm}/",
		PublicBase: "https://cdn.example.com",
		PathStyle:  true,
	}
	if err := devA.st.NotesStore().SaveNotesSettings(nsA); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.SaveWorkbenchLayout(store.WorkbenchLayout{
		Order:  []string{"schedule", "notes", "projects"},
		Hidden: []string{"github-trending"},
		Spans:  map[string]int{"schedule": 6, "notes": 6},
		Side:   []string{"tasks", "activity"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.SaveSidebarOrder(store.WorkbenchLayout{
		Order:  []string{"projects", "schedule", "notes", "rss", "market", "plugin:demo", "connector:shelf"},
		Hidden: []string{"market", "plugin:demo"},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Sync with SyncCredentials=false.
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if prefEvents == 0 {
		t.Fatal("expected preferences.changed SSE event on B")
	}

	cfB, _ := devB.st.GetCloudflareConfig()
	if cfB.DefaultZoneID != "zone-123" || cfB.DefaultZoneName != "example.com" || !cfB.DefaultProxied || cfB.APIToken != "cf_local_B_keep" {
		t.Fatalf("cloudflare sync with credentials=false mismatch: %+v", cfB)
	}
	aiB, _ := devB.st.GetAISettings()
	if aiB.Model != "deepseek-chat" || !aiB.ViaProxy || aiB.APIKey != "" {
		t.Fatalf("ai sync with credentials=false mismatch: %+v", aiB)
	}
	ghB, _ := devB.st.GetGitHubSettings()
	if !ghB.PreferToken || ghB.Token != "" {
		t.Fatalf("github sync with credentials=false mismatch: %+v", ghB)
	}
	nsBAfter, _ := devB.st.NotesStore().GetNotesSettings()
	if nsBAfter.ImageStore.Bucket != "notes-public" || nsBAfter.ImageStore.SecretKey != "" || nsBAfter.Theme != "serif" {
		t.Fatalf("notes_image_store sync corrupted typography or leaked secret: %+v", nsBAfter)
	}
	wlB, _ := devB.st.GetWorkbenchLayout()
	if len(wlB.Order) != 3 || wlB.Order[0] != "schedule" || wlB.Spans["notes"] != 6 {
		t.Fatalf("workbench_layout did not sync: %+v", wlB)
	}
	sbB, _ := devB.st.GetSidebarOrder()
	if len(sbB.Order) != 7 || sbB.Order[0] != "projects" || len(sbB.Hidden) != 2 || sbB.Hidden[0] != "connector:market-v2" || sbB.Hidden[1] != "plugin:demo" {
		t.Fatalf("sidebar_order (with hidden) did not sync: %+v", sbB)
	}

	// Zero-ping-pong verification (credentials=false).
	be.ResetStats()
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after preferences convergence (creds=false), got %d", be.UploadedBytes)
	}

	// 2. Enable SyncCredentials=true -> all 4 secrets sync cleanly and converge to 0 bytes.
	for _, d := range []*testDevice{devA, devB} {
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = d.st.SaveSyncSettings(cfg)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	cfB, _ = devB.st.GetCloudflareConfig()
	aiB, _ = devB.st.GetAISettings()
	ghB, _ = devB.st.GetGitHubSettings()
	nsBAfter, _ = devB.st.NotesStore().GetNotesSettings()
	if cfB.APIToken != "cf_secret_A" || aiB.APIKey != "sk_secret_A" || ghB.Token != "ghp_secret_A" || nsBAfter.ImageStore.SecretKey != "s3_secret_A" {
		t.Fatalf("expected all 4 integration secrets synced with creds=true, got cf=%q ai=%q gh=%q img=%q",
			cfB.APIToken, aiB.APIKey, ghB.Token, nsBAfter.ImageStore.SecretKey)
	}

	be.ResetStats()
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after preferences convergence (creds=true), got %d", be.UploadedBytes)
	}

	// 3. Full device backup & selective restore onto brand-new Device C.
	bk, err := devA.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	devC := newPrefsTestDevice(t, be, "Mac-C", mods)
	cfgC, _ := devC.st.GetSyncSettings()
	cfgC.SyncCredentials = true
	_, _ = devC.st.SaveSyncSettings(cfgC)
	if _, err := devC.eng.RestoreDeviceBackup(ctx, bk["key"].(string), []string{store.SyncModPreferences}); err != nil {
		t.Fatal(err)
	}
	cfC, _ := devC.st.GetCloudflareConfig()
	aiC, _ := devC.st.GetAISettings()
	sbC, _ := devC.st.GetSidebarOrder()
	if cfC.APIToken != "cf_secret_A" || aiC.APIKey != "sk_secret_A" || len(sbC.Order) != 7 || len(sbC.Hidden) != 2 || sbC.Hidden[1] != "plugin:demo" {
		t.Fatalf("backup restore mismatch on C: cf=%+v ai=%+v sb=%+v", cfC, aiC, sbC)
	}
}

func TestPreferencesUnconfiguredDeviceDoesNotClobberAndOfflineNewerWins(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModPreferences: true}
	devA := newPrefsTestDevice(t, be, "Mac-A", mods)
	devB := newPrefsTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	// A only configures AI and notes typography (NOT cloudflare or notes_image_store).
	if _, err := devA.st.SaveAISettings(wbai.Settings{
		Provider: wbai.ProviderAnthropic,
		Model:    "claude-sonnet-5-5",
		Effort:   "medium",
	}, false); err != nil {
		t.Fatal(err)
	}
	nsA, _ := devA.st.NotesStore().GetNotesSettings()
	nsA.Theme = "serif"
	_ = devA.st.NotesStore().SaveNotesSettings(nsA)

	// B only configures Cloudflare and notes S3 image_store (NOT AI).
	if _, err := devB.st.SaveCloudflareConfig(hostmodel.CloudflareConfigInput{
		DefaultZoneID:   "zone-b",
		DefaultZoneName: "b.example.com",
	}); err != nil {
		t.Fatal(err)
	}
	nsB, _ := devB.st.NotesStore().GetNotesSettings()
	nsB.ImageStore = modnotes.ImageStore{Type: modnotes.ImageStoreS3, Bucket: "b-bucket", Endpoint: "https://s3.b.example"}
	_ = devB.st.NotesStore().SaveNotesSettings(nsB)

	// Sync A -> B -> A: neither side's unconfigured defaults may clobber the other's configured settings!
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	cfA, _ := devA.st.GetCloudflareConfig()
	aiB, _ := devB.st.GetAISettings()
	nsAAfter, _ := devA.st.NotesStore().GetNotesSettings()
	if cfA.DefaultZoneName != "b.example.com" || aiB.Model != "claude-sonnet-5-5" || nsAAfter.ImageStore.Bucket != "b-bucket" {
		t.Fatalf("cold-start cross-merge failed: cfA=%+v aiB=%+v imgA=%+v", cfA, aiB, nsAAfter.ImageStore)
	}

	// Offline conflict: A edits earlier and pushes; B edits offline later -> B's newer edit must win!
	if _, err := devA.st.SaveCloudflareConfig(hostmodel.CloudflareConfigInput{
		DefaultZoneID:   "zone-a",
		DefaultZoneName: "old-a.example.com",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	time.Sleep(25 * time.Millisecond)
	if _, err := devB.st.SaveCloudflareConfig(hostmodel.CloudflareConfigInput{
		DefaultZoneID:   "zone-b2",
		DefaultZoneName: "new-b.example.com",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	cfA, _ = devA.st.GetCloudflareConfig()
	cfB, _ := devB.st.GetCloudflareConfig()
	if cfA.DefaultZoneName != "new-b.example.com" || cfB.DefaultZoneName != "new-b.example.com" {
		t.Fatalf("expected convergence to new-b.example.com, got A=%q B=%q", cfA.DefaultZoneName, cfB.DefaultZoneName)
	}

	be.ResetStats()
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after preferences conflict convergence, got %d", be.UploadedBytes)
	}
}

func TestPreferencesNotesImageStoreAssetSourceSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModPreferences: true}
	devA := newPrefsTestDevice(t, be, "Mac-A", mods)
	devB := newPrefsTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	// Device A points notes image_store to an Assets OSS source (weak cross-module ref).
	nsA, _ := devA.st.NotesStore().GetNotesSettings()
	nsA.ImageStore = modnotes.ImageStore{
		Type:          modnotes.ImageStoreAssetSource,
		AssetSourceID: "weak-asset-source-id-123",
		Prefix:        "notes/{yyyy}/{mm}/",
	}
	if err := devA.st.NotesStore().SaveNotesSettings(nsA); err != nil {
		t.Fatal(err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	nsB, err := devB.st.NotesStore().GetNotesSettings()
	if err != nil {
		t.Fatal(err)
	}
	if nsB.ImageStore.Type != modnotes.ImageStoreAssetSource || nsB.ImageStore.AssetSourceID != "weak-asset-source-id-123" {
		t.Fatalf("device B did not receive asset_source notes image_store: %+v", nsB.ImageStore)
	}

	// Second sync must upload 0 bytes (no re-emit).
	be.ResetStats()
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes on second sync, got %d", be.UploadedBytes)
	}
}

func TestPreferencesSSHKeysGitAccountsAndLegacyModuleIgnore(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModPreferences: true, store.SyncModHosts: true, store.SyncModProjects: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	for _, d := range []*testDevice{devA, devB} {
		d.eng.Register(newPrefsAdapter(d.st))
		d.eng.Register(deploystore.NewHostsAdapter(d.st.DeployStore()))
		d.eng.Register(newProjectsAdapter(t, d.st))
	}
	ctx := context.Background()

	pemKey := generateTestEd25519PEM(t)
	sk, err := devA.st.CreateSSHKey(store.SSHKeyInput{Name: "全局 SSH 密钥", PrivateKey: pemKey})
	if err != nil {
		t.Fatal(err)
	}
	acc, err := devA.st.CreateGitAccount(store.GitAccountInput{
		Name:            "公司 GitLab",
		Provider:        store.GitProviderGitLab,
		BaseURL:         "https://gitlab.example.com",
		Username:        "alice",
		Token:           "glpat_secret_A",
		DefaultProtocol: "ssh",
		SSHKeyID:        sk.ID,
		ViaProxy:        true,
	})
	if err != nil {
		t.Fatal(err)
	}
	hostA, err := devA.st.DeployStore().CreateHost(deploymodel.HostInput{
		Name: "Edge-1", Host: "10.0.1.1", Port: 22, Username: "ubuntu",
		AuthType: "managed_key", SSHKeyID: sk.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Sync with SyncCredentials=false: metadata syncs under preferences, secrets stay blank.
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	skB, err := devB.st.GetSSHKey(sk.ID)
	if err != nil || skB.Name != "全局 SSH 密钥" || skB.PrivateKey != "" {
		t.Fatalf("ssh_key sync (creds=false) mismatch: err=%v sk=%+v", err, skB)
	}
	accB, err := devB.st.GetGitAccount(acc.ID)
	if err != nil || accB.SSHKeyID != sk.ID || accB.Token != "" {
		t.Fatalf("git_account sync (creds=false) mismatch: err=%v acc=%+v", err, accB)
	}

	// 2. Enable SyncCredentials=true -> private key & PAT sync cleanly and converge to 0 bytes.
	for _, d := range []*testDevice{devA, devB} {
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = d.st.SaveSyncSettings(cfg)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	skB, _ = devB.st.GetSSHKey(sk.ID)
	accB, _ = devB.st.GetGitAccount(acc.ID)
	if skB.PrivateKey != strings.TrimSpace(pemKey) || accB.Token != "glpat_secret_A" {
		t.Fatalf("expected secrets synced under preferences: hasKey=%v tok=%q", skB.PrivateKey != "", accB.Token)
	}
	be.ResetStats()
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after convergence, got %d", be.UploadedBytes)
	}

	// 3. Full device backup & restore with hosts/projects listed BEFORE preferences must still
	// prioritize preferences so managed_key host hydrates cleanly.
	bk, err := devA.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	devC := newTestDevice(t, be, "Mac-C", mods)
	devC.eng.Register(newPrefsAdapter(devC.st))
	devC.eng.Register(deploystore.NewHostsAdapter(devC.st.DeployStore()))
	devC.eng.Register(newProjectsAdapter(t, devC.st))
	cfgC, _ := devC.st.GetSyncSettings()
	cfgC.SyncCredentials = true
	_, _ = devC.st.SaveSyncSettings(cfgC)
	if _, err := devC.eng.RestoreDeviceBackup(ctx, bk["key"].(string), []string{store.SyncModHosts, store.SyncModProjects, store.SyncModPreferences}); err != nil {
		t.Fatal(err)
	}
	hostC, err := devC.st.DeployStore().GetHost(hostA.ID)
	if err != nil || hostC.KeyContent != strings.TrimSpace(pemKey) {
		t.Fatalf("restored managed_key host did not hydrate key from preferences: err=%v hasKey=%v", err, hostC != nil && hostC.HasKeyContent)
	}

	// 4. Legacy compatibility: HostsAdapter silently ignores remote/snapshot ssh_key records,
	// and ProjectsAdapter silently ignores remote/snapshot git_account records.
	hostsAd := deploystore.NewHostsAdapter(devC.st.DeployStore())
	legacyKeyPayload, _ := json.Marshal(map[string]any{"name": "Legacy", "fingerprint": "SHA256:old"})
	resH, err := hostsAd.ApplyRemote(ctx, syncer.ChangeRecord{
		EntityType: "ssh_key",
		EntityID:   "legacy-key-id",
		HLC:        "9999999999999-0001-olddev",
		Payload:    legacyKeyPayload,
	}, nil, syncer.ApplyOpts{IncludeCredentials: true})
	if err != nil || resH.Applied || resH.Conflict != nil {
		t.Fatalf("HostsAdapter must silently ignore legacy ssh_key, got res=%+v err=%v", resH, err)
	}
	if _, err := devC.st.GetSSHKey("legacy-key-id"); err == nil {
		t.Fatal("legacy ssh_key record should not have been written by HostsAdapter")
	}
	snapH, err := hostsAd.RestoreSnapshot(ctx, []syncer.ChangeRecord{{EntityType: "ssh_key", EntityID: "legacy-key-id", Payload: legacyKeyPayload}}, syncer.ApplyOpts{IncludeCredentials: true})
	if err != nil || snapH.Restored != 0 {
		t.Fatalf("HostsAdapter RestoreSnapshot must ignore legacy ssh_key, got %+v err=%v", snapH, err)
	}

	projAd := newProjectsAdapter(t, devC.st)
	legacyAccPayload, _ := json.Marshal(map[string]any{"name": "LegacyGit", "provider": "gitlab", "base_url": "https://old.example"})
	resP, err := projAd.ApplyRemote(ctx, syncer.ChangeRecord{
		EntityType: "git_account",
		EntityID:   "legacy-acc-id",
		HLC:        "9999999999999-0001-olddev",
		Payload:    legacyAccPayload,
	}, nil, syncer.ApplyOpts{IncludeCredentials: true})
	if err != nil || resP.Applied || resP.Conflict != nil {
		t.Fatalf("ProjectsAdapter must silently ignore legacy git_account, got res=%+v err=%v", resP, err)
	}
	if _, err := devC.st.GetGitAccount("legacy-acc-id"); err == nil {
		t.Fatal("legacy git_account record should not have been written by ProjectsAdapter")
	}
	snapP, err := projAd.RestoreSnapshot(ctx, []syncer.ChangeRecord{{EntityType: "git_account", EntityID: "legacy-acc-id", Payload: legacyAccPayload}}, syncer.ApplyOpts{IncludeCredentials: true})
	if err != nil || snapP.Restored != 0 {
		t.Fatalf("ProjectsAdapter RestoreSnapshot must ignore legacy git_account, got %+v err=%v", snapP, err)
	}
}

func TestPreferencesMCPPrefsSyncAndLocalIsolation(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModPreferences: true}
	devA := newPrefsTestDevice(t, be, "Mac-A", mods)
	devB := newPrefsTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	// Device A enables MCP locally (must NOT sync), logs an audit entry (must NOT sync),
	// and configures disabled_modules (MUST sync via preferences).
	if err := devA.st.SaveMCPLocalSettings(store.MCPLocalSettings{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	devA.st.RecordMCPAudit(store.MCPAuditEntry{ToolName: "workbench_search", Status: "ok", Risk: "read"})
	if err := devA.st.SaveMCPPrefs(store.MCPPrefs{DisabledModules: []string{"market", "devtools", "market"}}); err != nil {
		t.Fatal(err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Device B receives normalized disabled_modules, but keeps mcp.enabled=false and 0 audit entries.
	prefsB, err := devB.st.GetMCPPrefs()
	if err != nil {
		t.Fatal(err)
	}
	if len(prefsB.DisabledModules) != 2 || prefsB.DisabledModules[0] != "devtools" || prefsB.DisabledModules[1] != "market" {
		t.Fatalf("expected synced normalized disabled_modules [devtools market], got %v", prefsB.DisabledModules)
	}
	localB, _ := devB.st.GetMCPLocalSettings()
	if localB.Enabled {
		t.Fatal("mcp_local.enabled must NOT sync across devices")
	}
	auditB, _ := devB.st.ListMCPAudit(10)
	if len(auditB) != 0 {
		t.Fatalf("mcp_audit_logs must NOT sync across devices, got %d entries", len(auditB))
	}

	// Second sync uploads 0 bytes (anti-loop convergence).
	be.ResetStats()
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 uploaded bytes after convergence, got %d", be.UploadedBytes)
	}

	// Device backup & restore roundtrip onto Device C.
	bk, err := devA.eng.CreateDeviceBackup(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	devC := newPrefsTestDevice(t, be, "Mac-C", mods)
	if _, err := devC.eng.RestoreDeviceBackup(ctx, bk["key"].(string), []string{store.SyncModPreferences}); err != nil {
		t.Fatal(err)
	}
	prefsC, _ := devC.st.GetMCPPrefs()
	if len(prefsC.DisabledModules) != 2 || prefsC.DisabledModules[0] != "devtools" {
		t.Fatalf("expected restored mcp_prefs on C, got %v", prefsC.DisabledModules)
	}
}
