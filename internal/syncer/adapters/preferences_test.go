package adapters_test

import (
	"context"
	"testing"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/store"
	"dashbord/internal/syncer"
	"dashbord/internal/syncer/adapters"
)

func newPrefsTestDevice(t *testing.T, be syncer.Backend, name string, mods store.SyncModules) *testDevice {
	t.Helper()
	d := newTestDevice(t, be, name, mods)
	d.eng.Register(adapters.NewPreferencesAdapter(d.st))
	return d
}

func TestPreferencesSyncCredentialsBoundaryTypographyIsolationAndBackup(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Preferences: true}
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
	nsB, _ := devB.st.GetNotesSettings()
	nsB.Theme = "serif"
	if err := devB.st.SaveNotesSettings(nsB); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.SaveCloudflareConfig(store.CloudflareConfigInput{
		APIToken:        "cf_local_B_keep",
		DefaultZoneID:   "zone-old-b",
		DefaultZoneName: "old.b.example",
	}); err != nil {
		t.Fatal(err)
	}

	// Ensure A's edits are strictly newer than B's initial setup so A wins on first merge.
	time.Sleep(25 * time.Millisecond)

	// A configures all 6 preference entities (including secrets).
	if _, err := devA.st.SaveCloudflareConfig(store.CloudflareConfigInput{
		APIToken:        "cf_secret_A",
		DefaultZoneID:   "zone-123",
		DefaultZoneName: "example.com",
		DefaultProxied:  true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.SaveAISettings(store.AISettings{
		Provider: store.AIProviderOpenAI,
		BaseURL:  "https://api.deepseek.com/v1",
		Model:    "deepseek-chat",
		Effort:   "high",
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
	nsA, _ := devA.st.GetNotesSettings()
	nsA.Theme = "mono"
	nsA.ImageStore = store.ImageStore{
		Type:       store.ImageStoreS3,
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
	if err := devA.st.SaveNotesSettings(nsA); err != nil {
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
		Order: []string{"projects", "schedule", "notes", "rss", "market"},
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
	if aiB.Model != "deepseek-chat" || aiB.APIKey != "" {
		t.Fatalf("ai sync with credentials=false mismatch: %+v", aiB)
	}
	ghB, _ := devB.st.GetGitHubSettings()
	if !ghB.PreferToken || ghB.Token != "" {
		t.Fatalf("github sync with credentials=false mismatch: %+v", ghB)
	}
	nsBAfter, _ := devB.st.GetNotesSettings()
	if nsBAfter.ImageStore.Bucket != "notes-public" || nsBAfter.ImageStore.SecretKey != "" || nsBAfter.Theme != "serif" {
		t.Fatalf("notes_image_store sync corrupted typography or leaked secret: %+v", nsBAfter)
	}
	wlB, _ := devB.st.GetWorkbenchLayout()
	if len(wlB.Order) != 3 || wlB.Order[0] != "schedule" || wlB.Spans["notes"] != 6 {
		t.Fatalf("workbench_layout did not sync: %+v", wlB)
	}
	sbB, _ := devB.st.GetSidebarOrder()
	if len(sbB.Order) != 5 || sbB.Order[0] != "projects" {
		t.Fatalf("sidebar_order did not sync: %+v", sbB)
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
	nsBAfter, _ = devB.st.GetNotesSettings()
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
	if cfC.APIToken != "cf_secret_A" || aiC.APIKey != "sk_secret_A" || len(sbC.Order) != 5 {
		t.Fatalf("backup restore mismatch on C: cf=%+v ai=%+v sb=%+v", cfC, aiC, sbC)
	}
}

func TestPreferencesUnconfiguredDeviceDoesNotClobberAndOfflineNewerWins(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Preferences: true}
	devA := newPrefsTestDevice(t, be, "Mac-A", mods)
	devB := newPrefsTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	// A only configures AI and notes typography (NOT cloudflare or notes_image_store).
	if _, err := devA.st.SaveAISettings(store.AISettings{
		Provider: store.AIProviderAnthropic,
		Model:    "claude-sonnet-5-5",
		Effort:   "medium",
	}, false); err != nil {
		t.Fatal(err)
	}
	nsA, _ := devA.st.GetNotesSettings()
	nsA.Theme = "serif"
	_ = devA.st.SaveNotesSettings(nsA)

	// B only configures Cloudflare and notes S3 image_store (NOT AI).
	if _, err := devB.st.SaveCloudflareConfig(store.CloudflareConfigInput{
		DefaultZoneID:   "zone-b",
		DefaultZoneName: "b.example.com",
	}); err != nil {
		t.Fatal(err)
	}
	nsB, _ := devB.st.GetNotesSettings()
	nsB.ImageStore = store.ImageStore{Type: store.ImageStoreS3, Bucket: "b-bucket", Endpoint: "https://s3.b.example"}
	_ = devB.st.SaveNotesSettings(nsB)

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
	nsAAfter, _ := devA.st.GetNotesSettings()
	if cfA.DefaultZoneName != "b.example.com" || aiB.Model != "claude-sonnet-5-5" || nsAAfter.ImageStore.Bucket != "b-bucket" {
		t.Fatalf("cold-start cross-merge failed: cfA=%+v aiB=%+v imgA=%+v", cfA, aiB, nsAAfter.ImageStore)
	}

	// Offline conflict: A edits earlier and pushes; B edits offline later -> B's newer edit must win!
	if _, err := devA.st.SaveCloudflareConfig(store.CloudflareConfigInput{
		DefaultZoneID:   "zone-a",
		DefaultZoneName: "old-a.example.com",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	time.Sleep(25 * time.Millisecond)
	if _, err := devB.st.SaveCloudflareConfig(store.CloudflareConfigInput{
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
