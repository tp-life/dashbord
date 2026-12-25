package adapters_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/store"

	"github.com/tp-life/workbench/extensions/plugins"
	"github.com/tp-life/workbench/syncer"
)

func newPluginsTestDevice(t *testing.T, be syncer.Backend, name string, creds bool) *testDevice {
	t.Helper()
	d := newTestDevice(t, be, name, map[string]bool{store.SyncModPlugins: true, store.SyncModPreferences: true})
	d.eng.Register(plugins.NewSyncAdapter(d.st.Plugins(), d.st))
	d.eng.Register(newPrefsAdapter(d.st))
	cfg, _ := d.st.GetSyncSettings()
	cfg.SyncCredentials = creds
	_, _ = d.st.SaveSyncSettings(cfg)
	return d
}

func ghPlugin(id, version string, perms ...string) plugins.Plugin {
	mf, _ := json.Marshal(map[string]any{"manifest_version": 1, "id": id, "name": "插件 " + id, "version": version, "entry": "index.js", "permissions": perms, "host_permissions": []string{}})
	return plugins.Plugin{
		ID: id, Name: "插件 " + id, Version: version, Source: plugins.PluginSourceGitHub, Repo: "owner/" + id, ReleaseTag: "v" + version,
		Enabled: true, Manifest: mf, GrantedPerms: perms, GrantedHosts: []string{},
	}
}

func syncAll(t *testing.T, devs ...*testDevice) {
	t.Helper()
	for _, d := range devs {
		if _, err := d.eng.RunSync(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
	}
}

func kvValue(t *testing.T, st *store.Store, pid, key string) string {
	t.Helper()
	kv, err := st.Plugins().GetPluginKV(pid, key)
	if err != nil {
		return "<missing>"
	}
	return string(kv.Value)
}

func TestPluginsBidirectionalExclusionsAndZeroByte(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newPluginsTestDevice(t, be, "Mac-A", false)
	devB := newPluginsTestDevice(t, be, "Linux-B", false)
	busB := events.New()
	var kvEvents, listEvents int
	busB.Tap(func(ev events.Event) {
		switch ev.Type {
		case events.TypePluginsKVChanged:
			kvEvents++
		case events.TypePluginsChanged:
			listEvents++
		}
	})
	devB.eng.Events = busB

	// A: a GitHub plugin with synced + local-only KV, and a dev plugin with its own KV.
	if err := devA.st.Plugins().SavePlugin(ghPlugin("pomodoro-player", "1.0.0", "storage", "notify")); err != nil {
		t.Fatal(err)
	}
	_ = devA.st.Plugins().SetPluginKV("pomodoro-player", "sessions", json.RawMessage(`[{"min":25}]`), false, false)
	_ = devA.st.Plugins().SetPluginKV("pomodoro-player", "volume", json.RawMessage(`0.6`), false, true)
	allow := true
	_, _ = devA.st.Plugins().SetPluginGrants("pomodoro-player", nil, nil, &allow)
	dev := plugins.Plugin{ID: "my-dev", Name: "开发中", Version: "0.0.1", Source: plugins.PluginSourceDev, DevPath: "/home/a/my-dev", Enabled: true, Manifest: json.RawMessage(`{}`)}
	_ = devA.st.Plugins().SavePlugin(dev)
	_ = devA.st.Plugins().SetPluginKV("my-dev", "state", json.RawMessage(`1`), false, false)

	syncAll(t, devA, devB)

	p, err := devB.st.Plugins().GetPlugin("pomodoro-player")
	if err != nil {
		t.Fatalf("plugin not synced: %v", err)
	}
	// Remote enabled is kept even though B has no files (pending_download); local fields excluded.
	if !p.Enabled || p.Version != "1.0.0" || p.AllowLocalNetwork || p.DevPath != "" || strings.Join(p.GrantedPerms, ",") != "notify,storage" {
		t.Fatalf("B plugin row: %+v", p)
	}
	if kvValue(t, devB.st, "pomodoro-player", "sessions") != `[{"min":25}]` {
		t.Fatal("synced KV missing on B")
	}
	if kvValue(t, devB.st, "pomodoro-player", "volume") != "<missing>" {
		t.Fatal("local_only KV leaked")
	}
	if _, err := devB.st.Plugins().GetPlugin("my-dev"); err == nil {
		t.Fatal("dev plugin leaked")
	}
	if kvValue(t, devB.st, "my-dev", "state") != "<missing>" {
		t.Fatal("dev plugin KV leaked")
	}
	if kvEvents == 0 || listEvents == 0 {
		t.Fatalf("SSE refresh events not emitted: kv=%d list=%d", kvEvents, listEvents)
	}

	// Convergence: a second round uploads nothing (B receiving pending_download must not echo).
	be.ResetStats()
	syncAll(t, devB, devA, devB)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after convergence, got %d", be.UploadedBytes)
	}

	// B disables and edits KV, A sees it; A deletes a key and uninstalls with purge, B follows.
	if _, err := devB.st.Plugins().SetPluginEnabled("pomodoro-player", false); err != nil {
		t.Fatal(err)
	}
	_ = devB.st.Plugins().SetPluginKV("pomodoro-player", "sessions", json.RawMessage(`[]`), false, false)
	syncAll(t, devB, devA)
	if p, _ := devA.st.Plugins().GetPlugin("pomodoro-player"); p.Enabled {
		t.Fatal("disable not synced to A")
	}
	if !p.Enabled {
		t.Fatal("unexpected")
	}
	if pa, _ := devA.st.Plugins().GetPlugin("pomodoro-player"); !pa.AllowLocalNetwork {
		t.Fatal("A's local network exception was overwritten by sync")
	}
	if kvValue(t, devA.st, "pomodoro-player", "sessions") != `[]` {
		t.Fatal("KV edit not synced to A")
	}
	// Turning a synced key local on A emits a tombstone: B drops it, A keeps its local copy.
	_ = devA.st.Plugins().SetPluginKV("pomodoro-player", "sessions", json.RawMessage(`[1]`), false, true)
	syncAll(t, devA, devB)
	if kvValue(t, devB.st, "pomodoro-player", "sessions") != "<missing>" {
		t.Fatal("key made local on A still present on B")
	}
	if kvValue(t, devA.st, "pomodoro-player", "sessions") != `[1]` {
		t.Fatal("A lost its local-only value")
	}
	if err := devA.st.Plugins().DeletePlugin("pomodoro-player", true); err != nil {
		t.Fatal(err)
	}
	syncAll(t, devA, devB)
	if _, err := devB.st.Plugins().GetPlugin("pomodoro-player"); err == nil {
		t.Fatal("uninstall not synced")
	}
	be.ResetStats()
	syncAll(t, devB, devA)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after deletes, got %d", be.UploadedBytes)
	}
}

func TestPluginsCredentialsSwitch(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newPluginsTestDevice(t, be, "Mac-A", false)
	devB := newPluginsTestDevice(t, be, "Mac-B", false)
	_ = devA.st.Plugins().SavePlugin(ghPlugin("gh-stars", "1.0.0", "storage", "storage:secret"))
	_ = devA.st.Plugins().SetPluginKV("gh-stars", "token", json.RawMessage(`"ghp_A"`), true, false)
	_ = devB.st.Plugins().SavePlugin(ghPlugin("gh-stars", "1.0.0", "storage", "storage:secret"))
	_ = devB.st.Plugins().SetPluginKV("gh-stars", "token", json.RawMessage(`"ghp_B_local"`), true, false)

	syncAll(t, devA, devB, devA)
	if v := kvValue(t, devB.st, "gh-stars", "token"); v != `"ghp_B_local"` {
		t.Fatalf("credentials off: B's sealed value must be kept, got %s", v)
	}
	if v := kvValue(t, devA.st, "gh-stars", "token"); v != `"ghp_A"` {
		t.Fatalf("credentials off: A's sealed value must be kept, got %s", v)
	}
	// The stored row is sealed at rest.
	kv, _ := devA.st.Plugins().GetPluginKV("gh-stars", "token")
	if !kv.Secret {
		t.Fatal("secret flag lost")
	}

	for _, d := range []*testDevice{devA, devB} {
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = d.st.SaveSyncSettings(cfg)
	}
	time.Sleep(5 * time.Millisecond)
	_ = devA.st.Plugins().SetPluginKV("gh-stars", "token", json.RawMessage(`"ghp_A2"`), true, false)
	syncAll(t, devA, devB)
	if v := kvValue(t, devB.st, "gh-stars", "token"); v != `"ghp_A2"` {
		t.Fatalf("credentials on: secret not delivered, got %s", v)
	}
}

func TestPluginsOfflineConcurrentFieldMerge(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newPluginsTestDevice(t, be, "Mac-A", false)
	devB := newPluginsTestDevice(t, be, "Mac-B", false)
	_ = devA.st.Plugins().SavePlugin(ghPlugin("reader", "1.0.0", "storage", "notify"))
	_ = devA.st.Plugins().SetPluginKV("reader", "a", json.RawMessage(`1`), false, false)
	_ = devA.st.Plugins().SetPluginKV("reader", "b", json.RawMessage(`1`), false, false)
	syncAll(t, devA, devB)

	// Offline: A disables the plugin and edits key a; B revokes notify and edits key b.
	if _, err := devA.st.Plugins().SetPluginEnabled("reader", false); err != nil {
		t.Fatal(err)
	}
	_ = devA.st.Plugins().SetPluginKV("reader", "a", json.RawMessage(`2`), false, false)
	time.Sleep(5 * time.Millisecond)
	if _, err := devB.st.Plugins().SetPluginGrants("reader", []string{"storage"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	_ = devB.st.Plugins().SetPluginKV("reader", "b", json.RawMessage(`3`), false, false)

	syncAll(t, devA, devB, devA, devB)
	for name, d := range map[string]*testDevice{"A": devA, "B": devB} {
		p, err := d.st.Plugins().GetPlugin("reader")
		if err != nil {
			t.Fatal(err)
		}
		if p.Enabled || strings.Join(p.GrantedPerms, ",") != "storage" {
			t.Fatalf("%s: field groups not merged: enabled=%v perms=%v", name, p.Enabled, p.GrantedPerms)
		}
		if kvValue(t, d.st, "reader", "a") != "2" || kvValue(t, d.st, "reader", "b") != "3" {
			t.Fatalf("%s: per-key KV merge failed: a=%s b=%s", name, kvValue(t, d.st, "reader", "a"), kvValue(t, d.st, "reader", "b"))
		}
	}
	be.ResetStats()
	syncAll(t, devA, devB, devA)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after merge convergence, got %d", be.UploadedBytes)
	}

	// Same key edited on both sides offline: both converge to one value.
	_ = devA.st.Plugins().SetPluginKV("reader", "c", json.RawMessage(`"A"`), false, false)
	time.Sleep(5 * time.Millisecond)
	_ = devB.st.Plugins().SetPluginKV("reader", "c", json.RawMessage(`"B"`), false, false)
	syncAll(t, devA, devB, devA, devB)
	if va, vb := kvValue(t, devA.st, "reader", "c"), kvValue(t, devB.st, "reader", "c"); va != vb {
		t.Fatalf("concurrent key did not converge: A=%s B=%s", va, vb)
	}
}

func TestPluginsCrossModuleLayoutAndBackupRoundTrip(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newPluginsTestDevice(t, be, "Mac-A", true)
	_ = devA.st.Plugins().SavePlugin(ghPlugin("pomodoro-player", "1.2.0", "storage"))
	_ = devA.st.Plugins().SetPluginKV("pomodoro-player", "sessions", json.RawMessage(`[1,2]`), false, false)
	_ = devA.st.Plugins().SetPluginKV("pomodoro-player", "token", json.RawMessage(`"tok"`), true, false)
	_ = devA.st.SaveWorkbenchLayout(store.WorkbenchLayout{Order: []string{"schedule", "plugin:pomodoro-player:mini-timer", "notes"}, Hidden: []string{}, Side: []string{"plugin:pomodoro-player:mini-timer"}})
	_ = devA.st.SaveSidebarOrder(store.WorkbenchLayout{Order: []string{"plugin:pomodoro-player", "notes"}, Hidden: []string{}})
	syncAll(t, devA)

	// B syncs only preferences (plugins sync off): the layout keeps the plugin block IDs.
	devB := newTestDevice(t, be, "Mac-B", map[string]bool{store.SyncModPreferences: true})
	devB.eng.Register(newPrefsAdapter(devB.st))
	devB.eng.Register(plugins.NewSyncAdapter(devB.st.Plugins(), devB.st))
	syncAll(t, devB)
	lb, _ := devB.st.GetWorkbenchLayout()
	sb, _ := devB.st.GetSidebarOrder()
	if !contains(lb.Order, "plugin:pomodoro-player:mini-timer") || !contains(lb.Side, "plugin:pomodoro-player:mini-timer") || !contains(sb.Order, "plugin:pomodoro-player") {
		t.Fatalf("plugin layout IDs dropped on B: %+v %+v", lb, sb)
	}

	// Full device backup → selective restore of the plugins module on a fresh device C.
	bk, err := devA.eng.CreateDeviceBackup(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	devC := newPluginsTestDevice(t, be, "Mac-C", true)
	if _, err := devC.eng.RestoreDeviceBackup(context.Background(), bk["key"].(string), []string{store.SyncModPlugins}); err != nil {
		t.Fatal(err)
	}
	p, err := devC.st.Plugins().GetPlugin("pomodoro-player")
	if err != nil || p.Version != "1.2.0" || p.Source != plugins.PluginSourceGitHub || p.ReleaseTag != "v1.2.0" {
		t.Fatalf("restored plugin: %+v %v", p, err)
	}
	if kvValue(t, devC.st, "pomodoro-player", "sessions") != `[1,2]` || kvValue(t, devC.st, "pomodoro-player", "token") != `"tok"` {
		t.Fatal("restored KV incomplete")
	}

	// Module snapshot rollback restores the row after a local uninstall.
	snaps, err := devA.eng.ListSnapshots(context.Background(), store.SyncModPlugins)
	if err != nil || len(snaps) == 0 {
		t.Fatalf("no plugins snapshot: %v", err)
	}
	_ = devA.st.Plugins().DeletePlugin("pomodoro-player", false)
	if _, err := devA.eng.RestoreModuleSnapshot(context.Background(), store.SyncModPlugins, snaps[0].Key); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.Plugins().GetPlugin("pomodoro-player"); err != nil {
		t.Fatal("snapshot rollback did not restore the plugin")
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
