package adapters_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
	"dashbord/internal/syncer/adapters"

	"golang.org/x/crypto/ssh"
)

func generateTestEd25519PEM(t *testing.T) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "test-key")
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(block))
}

type mockProxyd struct {
	yamlText          string
	importCount       int
	previewCount      int
	lastPreviewDigest string
	shuffleOut        bool
}

func yamlDigest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (m *mockProxyd) ExportConfigYAML(_ context.Context) (string, string, error) {
	if m.shuffleOut {
		// Return semantically identical YAML with extra comments & blank lines to prove canonical hashing prevents ping-pong.
		out := "# re-exported by proxyd\n\n" + m.yamlText + "\n# eof\n"
		return out, yamlDigest(out), nil
	}
	return m.yamlText, yamlDigest(m.yamlText), nil
}

func (m *mockProxyd) PreviewImportYAML(_ context.Context, yamlText string) (map[string]any, error) {
	m.previewCount++
	d := yamlDigest(yamlText)
	m.lastPreviewDigest = d
	return map[string]any{"valid": true, "bytes": len(yamlText), "digest": d}, nil
}

func (m *mockProxyd) ImportConfigYAML(_ context.Context, yamlText, digest string) (map[string]any, error) {
	want := yamlDigest(yamlText)
	if digest == "" || digest != want || digest != m.lastPreviewDigest {
		return nil, errors.New("proxyd 配置操作失败 (409 Conflict): 配置内容已变化或尚未预检，请重新预览后确认导入")
	}
	m.yamlText = yamlText
	m.importCount++
	return map[string]any{"ok": true}, nil
}

func TestHostsAndManagedSSHKeysSyncAndPrivacyBoundaries(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Hosts: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	devA.eng.Register(adapters.NewHostsAdapter(devA.st))
	devB.eng.Register(adapters.NewHostsAdapter(devB.st))

	// Enable sync_credentials on both A and B.
	for _, dev := range []*testDevice{devA, devB} {
		cfg, _ := dev.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = dev.st.SaveSyncSettings(cfg)
	}

	pemKey := generateTestEd25519PEM(t)
	sk, err := devA.st.CreateSSHKey(store.SSHKeyInput{Name: "生产共用密钥", PrivateKey: pemKey})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sk.Fingerprint, "SHA256:") {
		t.Fatalf("expected SHA256 fingerprint, got %q", sk.Fingerprint)
	}

	// Host 1 & 2 share the managed SSH key; Host 3 uses local key_file under $HOME.
	h1, err := devA.st.CreateHost(store.HostInput{
		Name: "Prod-1", Host: "10.0.0.1", Port: 22, Username: "ubuntu",
		AuthType: "managed_key", SSHKeyID: sk.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Populate runtime probe metrics on A -> MUST NOT sync to B!
	_, _ = devA.st.UpdateHostProbe(h1.ID, "Ubuntu 24.04", "amd64", "2026-12-01", "up 5d", 77.5, 66.2, 40.0, store.InstalledTools{Docker: true}, "online", "")

	home, _ := os.UserHomeDir()
	h3, err := devA.st.CreateHost(store.HostInput{
		Name: "LocalKeyHost", Host: "10.0.0.3", Port: 22, Username: "root",
		AuthType: "key_file", KeyPath: filepath.Join(home, ".ssh", "nonexistent_test_id"),
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Verify B received the managed SSH key and decrypted KeyContent on h1, WITHOUT A's runtime probe status!
	keysB, _ := devB.st.ListSSHKeys()
	if len(keysB) != 1 || keysB[0].Fingerprint != sk.Fingerprint || keysB[0].PrivateKey != strings.TrimSpace(pemKey) {
		t.Fatalf("managed ssh key did not sync cleanly: %+v", keysB)
	}
	h1B, err := devB.st.GetHost(h1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h1B.KeyContent != strings.TrimSpace(pemKey) || h1B.SSHKeyID != sk.ID {
		t.Fatalf("h1 on B did not hydrate managed key: auth=%s keyID=%s hasKey=%v", h1B.AuthType, h1B.SSHKeyID, h1B.HasKeyContent)
	}
	if h1B.Status != "unknown" || h1B.CPUUsage != 0 || h1B.InstalledTools.Docker {
		t.Fatalf("runtime probe fields leaked to B: status=%s cpu=%v tools=%+v", h1B.Status, h1B.CPUUsage, h1B.InstalledTools)
	}

	// Verify key_file path normalized to ~/ and missing flag is a gentle warning, not an error.
	h3B, err := devB.st.GetHost(h3.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h3B.KeyPath != "~/.ssh/nonexistent_test_id" || !h3B.KeyFileMissing {
		t.Fatalf("key_file normalization/missing check failed: path=%q missing=%v", h3B.KeyPath, h3B.KeyFileMissing)
	}

	// Set a machine-local key_file override on B -> MUST NOT push back to A!
	if err := devB.st.SetHostLocalKeyPath(h3.ID, "/custom/b-only/id_rsa"); err != nil {
		t.Fatal(err)
	}
	be.ResetStats()
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("local key_file override must never push to R2, uploaded %d bytes", be.UploadedBytes)
	}
}

func TestProxydSubsetSyncPreviewApplyAndZeroPingPong(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Proxyd: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)

	pxA := &mockProxyd{yamlText: `
api-listen: 127.0.0.1:19091
api-secret: secret-on-A
tun:
  enabled: true
remote:
  keyfile: /etc/proxyd/key-A
subscriptions:
  - name: sub-main
    url: https://sub.example.com/1
proxies:
  - name: jp-node
    type: vless
    server: 1.2.3.4
    port: 443
rules:
  - DOMAIN-SUFFIX,example.com,PROXY
tailscale_compat:
  control_hosts:
    - hs.example.com
`}
	pxB := &mockProxyd{yamlText: `
api-listen: 127.0.0.1:29091
api-secret: secret-on-B
tun:
  enabled: false
remote:
  keyfile: /etc/proxyd/key-B
subscriptions: []
rules:
  - MATCH,DIRECT
`}

	adA := adapters.NewProxydAdapter(devA.st, pxA)
	adB := adapters.NewProxydAdapter(devB.st, pxB)
	devA.eng.Register(adA)
	devB.eng.Register(adB)
	ctx := context.Background()

	// A pushes proxy subset.
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// B pulls in default "preview" mode -> live proxyd on B is NOT modified yet!
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if pxB.importCount != 0 {
		t.Fatalf("preview mode must not blindly overwrite live proxyd, importCount=%d", pxB.importCount)
	}
	prev, err := adB.PendingPreview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pm := prev.(map[string]any)
	if pm["pending"] != true {
		t.Fatalf("expected pending=true preview, got %+v", pm)
	}

	previewMap, ok := pm["preview"].(map[string]any)
	if !ok {
		t.Fatalf("expected preview map, got %+v", pm["preview"])
	}
	previewDigest, _ := previewMap["digest"].(string)
	if previewDigest == "" {
		t.Fatalf("expected preview digest, got %+v", previewMap)
	}

	// Stale expected_digest must be rejected without mutating live proxyd.
	if _, err := adB.ApplyPending(ctx, "stale-digest"); !errors.Is(err, syncer.ErrProxydPreviewStale) {
		t.Fatalf("expected ErrProxydPreviewStale for mismatched digest, got %v", err)
	}
	if pxB.importCount != 0 {
		t.Fatalf("stale digest must not import, importCount=%d", pxB.importCount)
	}

	// User confirms ApplyPending on B with the reviewed preview digest!
	if _, err := adB.ApplyPending(ctx, previewDigest); err != nil {
		t.Fatal(err)
	}
	if pxB.importCount != 1 {
		t.Fatalf("expected 1 import call on apply, got %d", pxB.importCount)
	}
	// Verify proxy subset arrived AND B's local machine config was strictly preserved!
	for _, mustHave := range []string{"sub-main", "jp-node", "hs.example.com", "secret-on-B", "127.0.0.1:29091", "/etc/proxyd/key-B"} {
		if !strings.Contains(pxB.yamlText, mustHave) {
			t.Fatalf("expected %q in B's merged YAML:\n%s", mustHave, pxB.yamlText)
		}
	}
	for _, mustNotLeak := range []string{"secret-on-A", "127.0.0.1:19091", "/etc/proxyd/key-A"} {
		if strings.Contains(pxB.yamlText, mustNotLeak) {
			t.Fatalf("A's local field %q leaked into B's YAML:\n%s", mustNotLeak, pxB.yamlText)
		}
	}

	// Enable YAML re-export formatting noise on B and verify 0-byte second sync (zero ping-pong)!
	pxB.shuffleOut = true
	be.ResetStats()
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0-byte second sync after proxyd re-export, got %d bytes", be.UploadedBytes)
	}

	// Auto mode: A updates rules and B pulls in auto mode -> must preflight preview + import cleanly.
	cfgB, _ := devB.st.GetSyncSettings()
	cfgB.ProxydApplyMode = "auto"
	_, _ = devB.st.SaveSyncSettings(cfgB)
	pxA.yamlText = strings.Replace(pxA.yamlText, "DOMAIN-SUFFIX,example.com,PROXY", "DOMAIN-SUFFIX,auto.example.com,PROXY", 1)
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatalf("auto mode pull failed: %v", err)
	}
	if !strings.Contains(pxB.yamlText, "auto.example.com") {
		t.Fatalf("expected auto-synced rule in B's YAML:\n%s", pxB.yamlText)
	}
}

func TestTailscalePortableSyncPreservesLocalCLI(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Tailscale: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(adapters.NewTailscaleAdapter(devA.st))
	devB.eng.Register(adapters.NewTailscaleAdapter(devB.st))

	_, _ = devA.st.SaveConnector("tailscale", store.ConnectorInput{
		Enabled: true,
		Settings: map[string]string{
			"binary":         "/opt/homebrew/bin/tailscale",
			"privilege":      "operator",
			"login_servers":  "https://hs1.example.com",
			"headscale_user": "alice",
			"headscale_host": "host-1",
		},
	})
	_, _ = devB.st.SaveConnector("tailscale", store.ConnectorInput{
		Enabled: true,
		Settings: map[string]string{
			"binary":    "/usr/bin/tailscale",
			"privilege": "sudo",
		},
	})

	ctx := context.Background()
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	connB, _ := devB.st.GetConnector("tailscale")
	if connB.Settings["binary"] != "/usr/bin/tailscale" || connB.Settings["privilege"] != "sudo" {
		t.Fatalf("B's local tailscale CLI settings were overwritten: %+v", connB.Settings)
	}
	if connB.Settings["login_servers"] != "https://hs1.example.com" || connB.Settings["headscale_user"] != "alice" || connB.Settings["headscale_host"] != "host-1" {
		t.Fatalf("portable tailscale settings did not sync to B: %+v", connB.Settings)
	}
}

func TestFullDeviceBackupSelectiveRestoreAndSnapshotRollback(t *testing.T) {
	be := syncer.NewMemoryBackend()
	allMods := store.SyncModules{Notes: true, Schedule: true, Market: true, Hosts: true}
	devA := newTestDevice(t, be, "Mac-A", allMods)
	devA.eng.Register(adapters.NewHostsAdapter(devA.st))
	cfgA, _ := devA.st.GetSyncSettings()
	cfgA.SyncCredentials = true
	_, _ = devA.st.SaveSyncSettings(cfgA)

	ctx := context.Background()
	n1, _ := devA.st.CreateNote(store.Note{Title: "重要笔记", Content: "不可丢失的正文"})
	start := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	_, _ = devA.st.CreateScheduleEvent(store.ScheduleEvent{Title: "重要日程", StartAt: start, EndAt: start.Add(time.Hour)})
	_, _ = devA.st.AddMarketWatch(store.MarketWatch{Ref: "us:NVDA", Board: store.MarketBoardUS, Name: "NVIDIA"})
	_, _ = devA.st.CreateHost(store.HostInput{Name: "DB-1", Host: "10.1.1.1", Port: 22, Username: "root", AuthType: "password", Password: "db-secret"})

	// Sync to produce initial module snapshots.
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Create full encrypted device backup; second non-forced call must skip because content hash is unchanged!
	bk1, err := devA.eng.CreateDeviceBackup(ctx, false)
	if err != nil || bk1["skipped"] != false {
		t.Fatalf("backup 1 failed: err=%v res=%+v", err, bk1)
	}
	bk2, err := devA.eng.CreateDeviceBackup(ctx, false)
	if err != nil || bk2["skipped"] != true {
		t.Fatalf("expected unchanged backup to be skipped, got err=%v res=%+v", err, bk2)
	}

	// Brand new empty Device C selectively restores ONLY ["notes", "market", "hosts"] (NOT schedule).
	devC := newTestDevice(t, be, "New-Mac-C", allMods)
	devC.eng.Register(adapters.NewHostsAdapter(devC.st))
	cfgC, _ := devC.st.GetSyncSettings()
	cfgC.SyncCredentials = true
	_, _ = devC.st.SaveSyncSettings(cfgC)

	backups, err := devC.eng.ListDeviceBackups(ctx)
	if err != nil || len(backups) != 1 {
		t.Fatalf("ListDeviceBackups: err=%v list=%+v", err, backups)
	}
	if _, err := devC.eng.RestoreDeviceBackup(ctx, backups[0].Key, []string{store.SyncModNotes, store.SyncModMarket, store.SyncModHosts}); err != nil {
		t.Fatal(err)
	}

	if gotNote, err := devC.st.GetNote(n1.ID); err != nil || gotNote.Content != "不可丢失的正文" {
		t.Fatalf("notes not restored: err=%v note=%+v", err, gotNote)
	}
	if watches, _ := devC.st.ListMarketWatch(""); len(watches) != 1 || watches[0].Ref != "us:NVDA" {
		t.Fatalf("market not restored: %+v", watches)
	}
	if hosts, _ := devC.st.ListHosts(); len(hosts) != 1 || hosts[0].Password != "db-secret" {
		t.Fatalf("hosts+credentials not restored: %+v", hosts)
	}
	if evs, _ := devC.st.ListScheduleEvents(); len(evs) != 0 {
		t.Fatalf("unchecked module schedule must stay empty, got %d", len(evs))
	}
	// Verify local pre-restore safety backup was written on C.
	preFiles, _ := os.ReadDir(filepath.Join(devC.dir, "pre-restore-backups"))
	if len(preFiles) == 0 {
		t.Fatal("expected local pre-restore safety backup file on C")
	}

	// Point-in-time snapshot rollback: delete note on A, then roll back from historical snapshot.
	if _, err := devA.st.DeleteNote(n1.ID); err != nil {
		t.Fatal(err)
	}
	snaps, err := devA.eng.ListSnapshots(ctx, store.SyncModNotes)
	if err != nil || len(snaps) == 0 {
		t.Fatalf("ListSnapshots: err=%v snaps=%+v", err, snaps)
	}
	if _, err := devA.eng.RestoreModuleSnapshot(ctx, store.SyncModNotes, snaps[0].Key); err != nil {
		t.Fatal(err)
	}
	if recovered, err := devA.st.GetNote(n1.ID); err != nil || recovered.Content != "不可丢失的正文" {
		t.Fatalf("snapshot rollback did not recover deleted note: err=%v note=%+v", err, recovered)
	}
}
