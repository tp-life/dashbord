package adapters_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/store"
	"dashbord/internal/syncer"
	"dashbord/internal/syncer/adapters"
)

func newConnectorsTestDevice(t *testing.T, be syncer.Backend, name string, creds bool) *testDevice {
	t.Helper()
	d := newTestDevice(t, be, name, store.SyncModules{Connectors: true, Preferences: true})
	d.eng.Register(adapters.NewConnectorsAdapter(d.st))
	d.eng.Register(adapters.NewPreferencesAdapter(d.st))
	cfg, _ := d.st.GetSyncSettings()
	cfg.SyncCredentials = creds
	_, _ = d.st.SaveSyncSettings(cfg)
	return d
}

func dynConn(id, base string, perms ...string) store.DynamicConnector {
	return store.DynamicConnector{
		ID: id, Name: "工具 " + id, Scope: store.ConnectorScopeShared, ExpectedManifestID: id, BaseURL: base,
		AuthType: "bearer", Secrets: map[string]string{"token": "tok-" + id}, GrantedPerms: perms,
		InstallHints: json.RawMessage(`{"homepage":"https://example.com/` + id + `"}`),
	}
}

func trustLocal(t *testing.T, st *store.Store, id, url string) {
	t.Helper()
	if err := st.SaveDynamicConnectorLocal(store.DynamicConnectorLocal{
		ConnectorID: id, Enabled: true, Trusted: true, TrustedURL: url, CachedManifest: json.RawMessage(`{"id":"` + id + `"}`), UINonce: 3,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestConnectorsBidirectionalPendingLocalAndZeroByte(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newConnectorsTestDevice(t, be, "Mac-A", false)
	devB := newConnectorsTestDevice(t, be, "Linux-B", false)
	busB := events.New()
	var changed int
	busB.Tap(func(ev events.Event) {
		if ev.Type == events.TypeConnectorsChanged {
			changed++
		}
	})
	devB.eng.Events = busB

	if _, err := devA.st.SaveDynamicConnector(dynConn("task-shelf", "http://nas.lan:9090", "notify")); err != nil {
		t.Fatal(err)
	}
	trustLocal(t, devA.st, "task-shelf", "http://nas.lan:9090")
	syncAll(t, devA, devB)

	c, err := devB.st.GetDynamicConnector("task-shelf")
	if err != nil {
		t.Fatalf("registration not synced: %v", err)
	}
	if c.BaseURL != "http://nas.lan:9090" || c.ExpectedManifestID != "task-shelf" || strings.Join(c.GrantedPerms, ",") != "notify" || c.AuthType != "bearer" {
		t.Fatalf("B registration: %+v", c)
	}
	if len(c.Secrets) != 0 {
		t.Fatalf("credentials off: token leaked to B: %v", c.Secrets)
	}
	// Receiver: pending local enablement — no local row (no probe, no code, no trust).
	if _, err := devB.st.GetDynamicConnectorLocal("task-shelf"); err == nil {
		t.Fatal("sync must not create a local row on the receiver")
	}
	if changed == 0 {
		t.Fatal("connectors.changed not emitted on B")
	}

	be.ResetStats()
	syncAll(t, devB, devA, devB)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after convergence, got %d", be.UploadedBytes)
	}

	// B enables locally (local row only) — nothing goes out; A's local row is untouched by B.
	trustLocal(t, devB.st, "task-shelf", "http://nas.lan:9090")
	be.ResetStats()
	syncAll(t, devB, devA)
	if be.UploadedBytes != 0 {
		t.Fatalf("local state must never be uploaded, got %d bytes", be.UploadedBytes)
	}

	// B renames; A follows. A deletes; B drops registration and its local row.
	cb, _ := devB.st.GetDynamicConnector("task-shelf")
	cb.Name = "书签库"
	if _, err := devB.st.SaveDynamicConnector(*cb); err != nil {
		t.Fatal(err)
	}
	syncAll(t, devB, devA)
	if ca, _ := devA.st.GetDynamicConnector("task-shelf"); ca.Name != "书签库" {
		t.Fatalf("rename not synced: %q", ca.Name)
	}
	if la, _ := devA.st.GetDynamicConnectorLocal("task-shelf"); la == nil || !la.Enabled || la.UINonce != 3 {
		t.Fatalf("A local row changed by remote edit: %+v", la)
	}
	if err := devA.st.DeleteDynamicConnector("task-shelf"); err != nil {
		t.Fatal(err)
	}
	syncAll(t, devA, devB)
	if _, err := devB.st.GetDynamicConnector("task-shelf"); err == nil {
		t.Fatal("delete not synced")
	}
	if _, err := devB.st.GetDynamicConnectorLocal("task-shelf"); err == nil {
		t.Fatal("local row should go with the registration")
	}
}

func TestConnectorsSharedAddressChangeAndPerDevice(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newConnectorsTestDevice(t, be, "Mac-A", false)
	devB := newConnectorsTestDevice(t, be, "Mac-B", false)
	shared := dynConn("shared-tool", "http://nas.lan:1")
	per := dynConn("local-tool", "http://127.0.0.1:9090")
	per.Scope = store.ConnectorScopePerDevice
	_, _ = devA.st.SaveDynamicConnector(shared)
	_, _ = devA.st.SaveDynamicConnector(per)
	syncAll(t, devA, devB)
	trustLocal(t, devB.st, "shared-tool", "http://nas.lan:1")
	_ = devB.st.SaveDynamicConnectorLocal(store.DynamicConnectorLocal{ConnectorID: "local-tool", Enabled: true, Trusted: true,
		OverrideBaseURL: "http://127.0.0.1:7777", TrustedURL: "http://127.0.0.1:7777"})

	// A moves the shared instance and changes the per-device default address.
	s, _ := devA.st.GetDynamicConnector("shared-tool")
	s.BaseURL = "http://nas2.lan:1"
	_, _ = devA.st.SaveDynamicConnector(*s)
	p, _ := devA.st.GetDynamicConnector("local-tool")
	p.BaseURL = "http://127.0.0.1:9191"
	_, _ = devA.st.SaveDynamicConnector(*p)
	syncAll(t, devA, devB)

	sb, _ := devB.st.GetDynamicConnector("shared-tool")
	lb, _ := devB.st.GetDynamicConnectorLocal("shared-tool")
	if sb.BaseURL != "http://nas2.lan:1" || lb.TrustedURL == sb.BaseURL {
		t.Fatalf("shared address change must invalidate B's trust (trusted=%s now=%s)", lb.TrustedURL, sb.BaseURL)
	}
	pb, _ := devB.st.GetDynamicConnector("local-tool")
	plb, _ := devB.st.GetDynamicConnectorLocal("local-tool")
	if pb.BaseURL != "http://127.0.0.1:9191" || plb.OverrideBaseURL != "http://127.0.0.1:7777" || plb.TrustedURL != plb.OverrideBaseURL {
		t.Fatalf("per-device local address must be unaffected: %+v %+v", pb, plb)
	}
}

func TestConnectorsCredentialsSwitch(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newConnectorsTestDevice(t, be, "Mac-A", false)
	devB := newConnectorsTestDevice(t, be, "Mac-B", false)
	_, _ = devA.st.SaveDynamicConnector(dynConn("vault", "https://vault.example.com"))
	syncAll(t, devA, devB)
	cb, _ := devB.st.GetDynamicConnector("vault")
	cb.Secrets = map[string]string{"token": "tok-B-local"}
	_ = devB.st.SyncUpsertDynamicConnector(*cb, false) // B's own credential, entered on B
	time.Sleep(5 * time.Millisecond)
	ca, _ := devA.st.GetDynamicConnector("vault")
	ca.Name = "Vault"
	_, _ = devA.st.SaveDynamicConnector(*ca)
	syncAll(t, devA, devB)
	if cb, _ := devB.st.GetDynamicConnector("vault"); cb.Secrets["token"] != "tok-B-local" || cb.Name != "Vault" {
		t.Fatalf("credentials off: B must keep its token (got %v, name %q)", cb.Secrets, cb.Name)
	}

	for _, d := range []*testDevice{devA, devB} {
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = d.st.SaveSyncSettings(cfg)
	}
	time.Sleep(5 * time.Millisecond)
	ca, _ = devA.st.GetDynamicConnector("vault")
	ca.Secrets = map[string]string{"token": "tok-A2"}
	_, _ = devA.st.SaveDynamicConnector(*ca)
	syncAll(t, devA, devB)
	if cb, _ := devB.st.GetDynamicConnector("vault"); cb.Secrets["token"] != "tok-A2" {
		t.Fatalf("credentials on: token not delivered, got %v", cb.Secrets)
	}
}

func TestConnectorsOfflineConcurrentCreateAndFieldMerge(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newConnectorsTestDevice(t, be, "Mac-A", false)
	devB := newConnectorsTestDevice(t, be, "Mac-B", false)

	// Both devices register the same ID offline: one entity, no duplicate.
	_, _ = devA.st.SaveDynamicConnector(dynConn("shelf", "http://nas.lan:9090", "notify", "tasks"))
	time.Sleep(5 * time.Millisecond)
	_, _ = devB.st.SaveDynamicConnector(dynConn("shelf", "http://nas.lan:9191", "notify", "tasks"))
	syncAll(t, devA, devB, devA, devB)
	ca, _ := devA.st.GetDynamicConnector("shelf")
	cb, _ := devB.st.GetDynamicConnector("shelf")
	if ca.BaseURL != cb.BaseURL {
		t.Fatalf("concurrent create did not converge: A=%s B=%s", ca.BaseURL, cb.BaseURL)
	}
	if list, _ := devA.st.ListDynamicConnectors(); len(list) != 1 {
		t.Fatalf("duplicate registrations: %d", len(list))
	}

	// Offline: A renames (base group), B revokes tasks (grants group) — both survive.
	ca.Name = "共享书签"
	_, _ = devA.st.SaveDynamicConnector(*ca)
	time.Sleep(5 * time.Millisecond)
	if _, err := devB.st.SetDynamicConnectorGrants("shelf", []string{"notify"}, nil); err != nil {
		t.Fatal(err)
	}
	syncAll(t, devA, devB, devA, devB)
	for name, d := range map[string]*testDevice{"A": devA, "B": devB} {
		c, _ := d.st.GetDynamicConnector("shelf")
		if c.Name != "共享书签" || strings.Join(c.GrantedPerms, ",") != "notify" {
			t.Fatalf("%s: field groups not merged: name=%q perms=%v", name, c.Name, c.GrantedPerms)
		}
	}
	be.ResetStats()
	syncAll(t, devA, devB, devA)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after merge convergence, got %d", be.UploadedBytes)
	}
}

func TestConnectorsLayoutAndBackupRoundTrip(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newConnectorsTestDevice(t, be, "Mac-A", true)
	_, _ = devA.st.SaveDynamicConnector(dynConn("shelf", "http://nas.lan:9090", "notify"))
	trustLocal(t, devA.st, "shelf", "http://nas.lan:9090")
	_ = devA.st.SaveWorkbenchLayout(store.WorkbenchLayout{Order: []string{"schedule", "connector:shelf:overview"}, Hidden: []string{}, Side: []string{"connector:shelf:overview"}})
	_ = devA.st.SaveSidebarOrder(store.WorkbenchLayout{Order: []string{"connector:shelf", "notes"}, Hidden: []string{}})
	syncAll(t, devA)

	// B syncs preferences only: connector layout IDs are kept even though the registration is absent.
	devB := newTestDevice(t, be, "Mac-B", store.SyncModules{Preferences: true})
	devB.eng.Register(adapters.NewPreferencesAdapter(devB.st))
	devB.eng.Register(adapters.NewConnectorsAdapter(devB.st))
	syncAll(t, devB)
	lb, _ := devB.st.GetWorkbenchLayout()
	sb, _ := devB.st.GetSidebarOrder()
	if !contains(lb.Order, "connector:shelf:overview") || !contains(sb.Order, "connector:shelf") {
		t.Fatalf("connector layout IDs dropped: %+v %+v", lb, sb)
	}

	// Full device backup → selective restore on a fresh device C (credentials included).
	bk, err := devA.eng.CreateDeviceBackup(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	devC := newConnectorsTestDevice(t, be, "Mac-C", true)
	if _, err := devC.eng.RestoreDeviceBackup(context.Background(), bk["key"].(string), []string{store.SyncModConnectors}); err != nil {
		t.Fatal(err)
	}
	c, err := devC.st.GetDynamicConnector("shelf")
	if err != nil || c.BaseURL != "http://nas.lan:9090" || c.Secrets["token"] != "tok-shelf" || strings.Join(c.GrantedPerms, ",") != "notify" || !strings.Contains(string(c.InstallHints), "homepage") {
		t.Fatalf("restored registration: %+v %v", c, err)
	}
	if _, err := devC.st.GetDynamicConnectorLocal("shelf"); err == nil {
		t.Fatal("restore must not create local state")
	}

	// Module snapshot rollback restores the registration; A's local row is kept untouched.
	snaps, err := devA.eng.ListSnapshots(context.Background(), store.SyncModConnectors)
	if err != nil || len(snaps) == 0 {
		t.Fatalf("no connectors snapshot: %v", err)
	}
	_ = devA.st.SyncDeleteDynamicConnector("shelf")
	trustLocal(t, devA.st, "shelf", "http://nas.lan:9090")
	if _, err := devA.eng.RestoreModuleSnapshot(context.Background(), store.SyncModConnectors, snaps[0].Key); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.GetDynamicConnector("shelf"); err != nil {
		t.Fatal("snapshot rollback did not restore the registration")
	}
	if l, _ := devA.st.GetDynamicConnectorLocal("shelf"); l == nil || l.UINonce != 3 {
		t.Fatal("snapshot rollback touched local state")
	}
}
