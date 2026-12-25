package adapters_test

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/store"

	wbconnectors "github.com/tp-life/workbench/extensions/connectors"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

func newConnectorsTestDevice(t *testing.T, be syncer.Backend, name string, creds bool) *testDevice {
	t.Helper()
	d := newTestDevice(t, be, name, map[string]bool{store.SyncModConnectors: true, store.SyncModPreferences: true})
	d.eng.Register(wbconnectors.NewSyncAdapter(d.st.Connectors(), d.st))
	d.eng.Register(newPrefsAdapter(d.st))
	cfg, _ := d.st.GetSyncSettings()
	cfg.SyncCredentials = creds
	_, _ = d.st.SaveSyncSettings(cfg)
	return d
}

func dynConn(id, base string, perms ...string) wbconnectors.DynamicConnector {
	return wbconnectors.DynamicConnector{
		ID: id, Name: "工具 " + id, Scope: wbconnectors.ConnectorScopeShared, ExpectedManifestID: id, BaseURL: base,
		AuthType: "bearer", Secrets: map[string]string{"token": "tok-" + id}, GrantedPerms: perms,
		InstallHints: json.RawMessage(`{"homepage":"https://example.com/` + id + `"}`),
	}
}

func trustLocal(t *testing.T, st *store.Store, id, url string) {
	t.Helper()
	if err := st.Connectors().SaveDynamicConnectorLocal(wbconnectors.DynamicConnectorLocal{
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

	if _, err := devA.st.Connectors().SaveDynamicConnector(dynConn("task-shelf", "http://nas.lan:9090", "notify")); err != nil {
		t.Fatal(err)
	}
	trustLocal(t, devA.st, "task-shelf", "http://nas.lan:9090")
	syncAll(t, devA, devB)

	c, err := devB.st.Connectors().GetDynamicConnector("task-shelf")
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
	if _, err := devB.st.Connectors().GetDynamicConnectorLocal("task-shelf"); err == nil {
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
	cb, _ := devB.st.Connectors().GetDynamicConnector("task-shelf")
	cb.Name = "书签库"
	if _, err := devB.st.Connectors().SaveDynamicConnector(*cb); err != nil {
		t.Fatal(err)
	}
	syncAll(t, devB, devA)
	if ca, _ := devA.st.Connectors().GetDynamicConnector("task-shelf"); ca.Name != "书签库" {
		t.Fatalf("rename not synced: %q", ca.Name)
	}
	if la, _ := devA.st.Connectors().GetDynamicConnectorLocal("task-shelf"); la == nil || !la.Enabled || la.UINonce != 3 {
		t.Fatalf("A local row changed by remote edit: %+v", la)
	}
	if err := devA.st.Connectors().DeleteDynamicConnector("task-shelf"); err != nil {
		t.Fatal(err)
	}
	syncAll(t, devA, devB)
	if _, err := devB.st.Connectors().GetDynamicConnector("task-shelf"); err == nil {
		t.Fatal("delete not synced")
	}
	if _, err := devB.st.Connectors().GetDynamicConnectorLocal("task-shelf"); err == nil {
		t.Fatal("local row should go with the registration")
	}
}

func TestConnectorsSharedAddressChangeAndPerDevice(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newConnectorsTestDevice(t, be, "Mac-A", false)
	devB := newConnectorsTestDevice(t, be, "Mac-B", false)
	shared := dynConn("shared-tool", "http://nas.lan:1")
	per := dynConn("local-tool", "http://127.0.0.1:9090")
	per.Scope = wbconnectors.ConnectorScopePerDevice
	_, _ = devA.st.Connectors().SaveDynamicConnector(shared)
	_, _ = devA.st.Connectors().SaveDynamicConnector(per)
	syncAll(t, devA, devB)
	trustLocal(t, devB.st, "shared-tool", "http://nas.lan:1")
	_ = devB.st.Connectors().SaveDynamicConnectorLocal(wbconnectors.DynamicConnectorLocal{ConnectorID: "local-tool", Enabled: true, Trusted: true,
		OverrideBaseURL: "http://127.0.0.1:7777", TrustedURL: "http://127.0.0.1:7777"})

	// A moves the shared instance and changes the per-device default address.
	s, _ := devA.st.Connectors().GetDynamicConnector("shared-tool")
	s.BaseURL = "http://nas2.lan:1"
	_, _ = devA.st.Connectors().SaveDynamicConnector(*s)
	p, _ := devA.st.Connectors().GetDynamicConnector("local-tool")
	p.BaseURL = "http://127.0.0.1:9191"
	_, _ = devA.st.Connectors().SaveDynamicConnector(*p)
	syncAll(t, devA, devB)

	sb, _ := devB.st.Connectors().GetDynamicConnector("shared-tool")
	lb, _ := devB.st.Connectors().GetDynamicConnectorLocal("shared-tool")
	if sb.BaseURL != "http://nas2.lan:1" || lb.TrustedURL == sb.BaseURL {
		t.Fatalf("shared address change must invalidate B's trust (trusted=%s now=%s)", lb.TrustedURL, sb.BaseURL)
	}
	pb, _ := devB.st.Connectors().GetDynamicConnector("local-tool")
	plb, _ := devB.st.Connectors().GetDynamicConnectorLocal("local-tool")
	if pb.BaseURL != "http://127.0.0.1:9191" || plb.OverrideBaseURL != "http://127.0.0.1:7777" || plb.TrustedURL != plb.OverrideBaseURL {
		t.Fatalf("per-device local address must be unaffected: %+v %+v", pb, plb)
	}
}

func TestConnectorsCredentialsSwitch(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newConnectorsTestDevice(t, be, "Mac-A", false)
	devB := newConnectorsTestDevice(t, be, "Mac-B", false)
	_, _ = devA.st.Connectors().SaveDynamicConnector(dynConn("vault", "https://vault.example.com"))
	syncAll(t, devA, devB)
	cb, _ := devB.st.Connectors().GetDynamicConnector("vault")
	cb.Secrets = map[string]string{"token": "tok-B-local"}
	_ = devB.st.Connectors().SyncUpsertDynamicConnector(*cb, false) // B's own credential, entered on B
	time.Sleep(5 * time.Millisecond)
	ca, _ := devA.st.Connectors().GetDynamicConnector("vault")
	ca.Name = "Vault"
	_, _ = devA.st.Connectors().SaveDynamicConnector(*ca)
	syncAll(t, devA, devB)
	if cb, _ := devB.st.Connectors().GetDynamicConnector("vault"); cb.Secrets["token"] != "tok-B-local" || cb.Name != "Vault" {
		t.Fatalf("credentials off: B must keep its token (got %v, name %q)", cb.Secrets, cb.Name)
	}

	for _, d := range []*testDevice{devA, devB} {
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = d.st.SaveSyncSettings(cfg)
	}
	time.Sleep(5 * time.Millisecond)
	ca, _ = devA.st.Connectors().GetDynamicConnector("vault")
	ca.Secrets = map[string]string{"token": "tok-A2"}
	_, _ = devA.st.Connectors().SaveDynamicConnector(*ca)
	syncAll(t, devA, devB)
	if cb, _ := devB.st.Connectors().GetDynamicConnector("vault"); cb.Secrets["token"] != "tok-A2" {
		t.Fatalf("credentials on: token not delivered, got %v", cb.Secrets)
	}
}

func TestConnectorsOfflineConcurrentCreateAndFieldMerge(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newConnectorsTestDevice(t, be, "Mac-A", false)
	devB := newConnectorsTestDevice(t, be, "Mac-B", false)

	// Both devices register the same ID offline: one entity, no duplicate.
	_, _ = devA.st.Connectors().SaveDynamicConnector(dynConn("shelf", "http://nas.lan:9090", "notify", "tasks"))
	time.Sleep(5 * time.Millisecond)
	_, _ = devB.st.Connectors().SaveDynamicConnector(dynConn("shelf", "http://nas.lan:9191", "notify", "tasks"))
	syncAll(t, devA, devB, devA, devB)
	ca, _ := devA.st.Connectors().GetDynamicConnector("shelf")
	cb, _ := devB.st.Connectors().GetDynamicConnector("shelf")
	if ca.BaseURL != cb.BaseURL {
		t.Fatalf("concurrent create did not converge: A=%s B=%s", ca.BaseURL, cb.BaseURL)
	}
	if list, _ := devA.st.Connectors().ListDynamicConnectors(); len(list) != 1 {
		t.Fatalf("duplicate registrations: %d", len(list))
	}

	// Offline: A renames (base group), B revokes tasks (grants group) — both survive.
	ca.Name = "共享书签"
	_, _ = devA.st.Connectors().SaveDynamicConnector(*ca)
	time.Sleep(5 * time.Millisecond)
	if _, err := devB.st.Connectors().SetDynamicConnectorGrants("shelf", []string{"notify"}, nil); err != nil {
		t.Fatal(err)
	}
	syncAll(t, devA, devB, devA, devB)
	for name, d := range map[string]*testDevice{"A": devA, "B": devB} {
		c, _ := d.st.Connectors().GetDynamicConnector("shelf")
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
	_, _ = devA.st.Connectors().SaveDynamicConnector(dynConn("shelf", "http://nas.lan:9090", "notify"))
	trustLocal(t, devA.st, "shelf", "http://nas.lan:9090")
	_ = devA.st.SaveWorkbenchLayout(store.WorkbenchLayout{Order: []string{"schedule", "connector:shelf:overview"}, Hidden: []string{}, Side: []string{"connector:shelf:overview"}})
	_ = devA.st.SaveSidebarOrder(store.WorkbenchLayout{Order: []string{"connector:shelf", "notes"}, Hidden: []string{}})
	syncAll(t, devA)

	// B syncs preferences only: connector layout IDs are kept even though the registration is absent.
	devB := newTestDevice(t, be, "Mac-B", map[string]bool{store.SyncModPreferences: true})
	devB.eng.Register(newPrefsAdapter(devB.st))
	devB.eng.Register(wbconnectors.NewSyncAdapter(devB.st.Connectors(), devB.st))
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
	c, err := devC.st.Connectors().GetDynamicConnector("shelf")
	if err != nil || c.BaseURL != "http://nas.lan:9090" || c.Secrets["token"] != "tok-shelf" || strings.Join(c.GrantedPerms, ",") != "notify" || !strings.Contains(string(c.InstallHints), "homepage") {
		t.Fatalf("restored registration: %+v %v", c, err)
	}
	if _, err := devC.st.Connectors().GetDynamicConnectorLocal("shelf"); err == nil {
		t.Fatal("restore must not create local state")
	}

	// Module snapshot rollback restores the registration; A's local row is kept untouched.
	snaps, err := devA.eng.ListSnapshots(context.Background(), store.SyncModConnectors)
	if err != nil || len(snaps) == 0 {
		t.Fatalf("no connectors snapshot: %v", err)
	}
	_ = devA.st.Connectors().SyncDeleteDynamicConnector("shelf")
	trustLocal(t, devA.st, "shelf", "http://nas.lan:9090")
	if _, err := devA.eng.RestoreModuleSnapshot(context.Background(), store.SyncModConnectors, snaps[0].Key); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.Connectors().GetDynamicConnector("shelf"); err != nil {
		t.Fatal("snapshot rollback did not restore the registration")
	}
	if l, _ := devA.st.Connectors().GetDynamicConnectorLocal("shelf"); l == nil || l.UINonce != 3 {
		t.Fatal("snapshot rollback touched local state")
	}
}

type fakeConnectorDataBridge struct {
	mu     sync.Mutex
	online bool
	items  map[string]wbconnectors.SyncItem // "<connID>/<key>" -> item
}

func newFakeConnectorDataBridge(online bool) *fakeConnectorDataBridge {
	return &fakeConnectorDataBridge{
		online: online,
		items:  map[string]wbconnectors.SyncItem{},
	}
}

var _ wbconnectors.SyncBridge = (*fakeConnectorDataBridge)(nil)

func (b *fakeConnectorDataBridge) setOnline(v bool) {
	b.mu.Lock()
	b.online = v
	b.mu.Unlock()
}

func (b *fakeConnectorDataBridge) put(st *store.Store, it wbconnectors.SyncItem) {
	b.mu.Lock()
	canon, _, _ := wbstore.NormalizeJSONDocument(it.Data)
	it.Data = canon
	b.items[it.ConnectorID+"/"+it.Key] = it
	b.mu.Unlock()
	if st != nil {
		st.RecordSyncChange(store.SyncModConnectors, "connector_data", wbconnectors.DataSyncID(it.ConnectorID, it.Key), false)
	}
}

func (b *fakeConnectorDataBridge) get(connID, key string) (wbconnectors.SyncItem, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	it, ok := b.items[connID+"/"+key]
	return it, ok
}

func (b *fakeConnectorDataBridge) ExportAllConnectorData(_ context.Context, includeCredentials bool) ([]wbconnectors.SyncItem, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.online {
		return nil, nil
	}
	out := make([]wbconnectors.SyncItem, 0, len(b.items))
	for _, it := range b.items {
		cp := it
		if !includeCredentials {
			cp.Secrets = nil
			cp.SecretsRedacted = true
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ConnectorID+"/"+out[i].Key < out[j].ConnectorID+"/"+out[j].Key })
	return out, nil
}

func (b *fakeConnectorDataBridge) AllSyncConnectorsOnline(_ context.Context) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.online
}

func (b *fakeConnectorDataBridge) CheckConnectorDataEntityOnline(ctx context.Context, entityID string, includeCredentials bool) (*wbconnectors.SyncItem, bool, error) {
	b.mu.Lock()
	online := b.online
	b.mu.Unlock()
	if !online {
		return nil, false, nil
	}
	it, err := b.ExportConnectorDataByEntityID(ctx, entityID, includeCredentials)
	return it, true, err
}

func (b *fakeConnectorDataBridge) ExportConnectorDataByEntityID(ctx context.Context, entityID string, includeCredentials bool) (*wbconnectors.SyncItem, error) {
	all, err := b.ExportAllConnectorData(ctx, includeCredentials)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if wbconnectors.DataSyncID(all[i].ConnectorID, all[i].Key) == entityID {
			cp := all[i]
			return &cp, nil
		}
	}
	return nil, nil
}

func (b *fakeConnectorDataBridge) ExportConnectorDataItem(_ context.Context, connectorID, key string, includeCredentials bool) (*wbconnectors.SyncItem, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.online {
		return nil, false, nil
	}
	it, ok := b.items[connectorID+"/"+key]
	if !ok {
		return nil, true, nil
	}
	cp := it
	if !includeCredentials {
		cp.Secrets = nil
		cp.SecretsRedacted = true
	}
	return &cp, true, nil
}

func (b *fakeConnectorDataBridge) ApplyConnectorDataItem(_ context.Context, item wbconnectors.SyncItem, deleted bool, _ string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.online {
		return false, nil
	}
	mapKey := item.ConnectorID + "/" + item.Key
	if deleted {
		delete(b.items, mapKey)
		return true, nil
	}
	prev := b.items[mapKey]
	if item.SecretsRedacted {
		item.Secrets = prev.Secrets
		item.SecretsRedacted = false
	}
	b.items[mapKey] = item
	return true, nil
}

func (b *fakeConnectorDataBridge) DeleteConnectorDataByEntityID(_ context.Context, entityID string, _ string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.online {
		return false, nil
	}
	for k, it := range b.items {
		if wbconnectors.DataSyncID(it.ConnectorID, it.Key) == entityID {
			delete(b.items, k)
			return true, nil
		}
	}
	return true, nil
}

func (b *fakeConnectorDataBridge) RestoreConnectorDataItems(_ context.Context, connectorID string, items []wbconnectors.SyncItem) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.online {
		return 0, nil
	}
	for _, it := range items {
		b.items[connectorID+"/"+it.Key] = it
	}
	return len(items), nil
}

func newConnectorsTier3Device(t *testing.T, be syncer.Backend, name string, creds bool, bridge wbconnectors.SyncBridge) *testDevice {
	t.Helper()
	d := newTestDevice(t, be, name, map[string]bool{store.SyncModConnectors: true})
	d.eng.Register(wbconnectors.NewSyncAdapter(d.st.Connectors(), d.st).WithDataBridge(bridge))
	cfg, _ := d.st.GetSyncSettings()
	cfg.SyncCredentials = creds
	_, _ = d.st.SaveSyncSettings(cfg)
	return d
}

func TestConnectorsTier3DataSyncAndOfflinePeerSkip(t *testing.T) {
	be := syncer.NewMemoryBackend()
	bridgeA := newFakeConnectorDataBridge(true)
	bridgeB := newFakeConnectorDataBridge(true)
	bridgeC := newFakeConnectorDataBridge(false) // per_device connector not yet started on C

	devA := newConnectorsTier3Device(t, be, "Mac-A", false, bridgeA)
	devB := newConnectorsTier3Device(t, be, "Linux-B", false, bridgeB)
	devC := newConnectorsTier3Device(t, be, "Desk-C", false, bridgeC)

	conn := dynConn("live-board", "http://127.0.0.1:9091", "notify")
	conn.Scope = wbconnectors.ConnectorScopePerDevice
	_, _ = devA.st.Connectors().SaveDynamicConnector(conn)

	bridgeA.put(devA.st, wbconnectors.SyncItem{
		ConnectorID: "live-board",
		Key:         "msg-hello",
		Data:        json.RawMessage(`{"text":"跨端留言同步","pinned":true}`),
		Secrets:     map[string]string{"webhook_secret": "whsec-A"},
	})

	// 1. Sync A -> B (both online) and C (offline per_device connector).
	syncAll(t, devA, devB, devC)

	gotB, okB := bridgeB.get("live-board", "msg-hello")
	if !okB || !strings.Contains(string(gotB.Data), "跨端留言同步") {
		t.Fatalf("Tier 3 connector_data not delivered to online peer B: ok=%v item=%+v", okB, gotB)
	}
	if len(gotB.Secrets) != 0 {
		t.Fatalf("credentials off: connector_data secrets leaked to B: %v", gotB.Secrets)
	}
	if _, okC := bridgeC.get("live-board", "msg-hello"); okC {
		t.Fatal("offline peer C must safely skip ApplyRemote instead of applying")
	}

	// 2. Second sync between converged peers A & B uploads 0 bytes (anti-loop).
	be.ResetStats()
	syncAll(t, devB, devA, devB)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 uploaded bytes after Tier 3 convergence, got %d", be.UploadedBytes)
	}

	// 3. Peer C brings its local live-board process online -> receives the pending record on next pull!
	bridgeC.setOnline(true)
	syncAll(t, devC)
	if gotC, okC := bridgeC.get("live-board", "msg-hello"); !okC || !strings.Contains(string(gotC.Data), "跨端留言同步") {
		t.Fatalf("peer C did not receive connector_data after coming online: ok=%v item=%+v", okC, gotC)
	}

	// 4. Converged peer B stops its local connector process and syncs -> MUST NOT emit false tombstones!
	bridgeB.setOnline(false)
	be.ResetStats()
	syncAll(t, devB, devA)
	if be.UploadedBytes != 0 {
		t.Fatalf("offline converged peer B must not push tombstones, uploaded %d bytes", be.UploadedBytes)
	}
	if _, okA := bridgeA.get("live-board", "msg-hello"); !okA {
		t.Fatal("offline peer B wiped peer A's connector_data!")
	}

	// 5. Explicit delete on online peer A while peer B is offline -> deferred until B comes back online!
	eidHello := wbconnectors.DataSyncID("live-board", "msg-hello")
	_, _ = bridgeA.DeleteConnectorDataByEntityID(context.Background(), eidHello, "")
	devA.st.RecordSyncChange(store.SyncModConnectors, "connector_data", eidHello, true)
	syncAll(t, devA, devB, devC)

	if _, okC := bridgeC.get("live-board", "msg-hello"); okC {
		t.Fatal("online peer C should have applied explicit deletion")
	}
	// B brings connector back online -> applies deferred tombstone and does not resurrect msg-hello.
	bridgeB.setOnline(true)
	syncAll(t, devB, devA)
	if _, okB2 := bridgeB.get("live-board", "msg-hello"); okB2 {
		t.Fatal("peer B should have deleted msg-hello after coming back online")
	}
	if _, okA2 := bridgeA.get("live-board", "msg-hello"); okA2 {
		t.Fatal("peer B resurrected deleted msg-hello on peer A")
	}
}

// managedConn is a managed connector registration (workbench-managed-v1) as installing it writes it.
func managedConn(id, version string) wbconnectors.DynamicConnector {
	return wbconnectors.DynamicConnector{
		ID: id, Name: "托管 " + id, Scope: wbconnectors.ConnectorScopePerDevice, ExpectedManifestID: id, GrantedPerms: []string{"notify"},
		RuntimeMode: "managed", InstallSource: "github", SourceRepo: "acme/" + id, InstalledVersion: version,
	}
}

// installManagedLocal writes the device-bound install record (package dir, runtime state): never synced.
func installManagedLocal(t *testing.T, st *store.Store, id, version string) {
	t.Helper()
	if err := st.Connectors().SaveDynamicConnectorLocal(wbconnectors.DynamicConnectorLocal{
		ConnectorID: id, Enabled: true, Trusted: true, TrustedURL: "http://" + id + ".managed.invalid", RuntimeMode: "managed", UINonce: 2,
		CachedManifest: json.RawMessage(`{"id":"` + id + `"}`),
		Managed:        &wbconnectors.ManagedLocal{Version: version, Dir: "/home/a/.local/share/dashbord/tools/" + id + "/" + version, Bin: "bin/linux_amd64/" + id, Source: "github", SHA256: "abc"},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestConnectorsManagedRegistrationSyncMergeAndRestore(t *testing.T) {
	be := syncer.NewMemoryBackend()
	devA := newConnectorsTestDevice(t, be, "Mac-A", false)
	devB := newConnectorsTestDevice(t, be, "Linux-B", false)

	if _, err := devA.st.Connectors().SaveDynamicConnector(managedConn("task-shelf", "1.0.0")); err != nil {
		t.Fatal(err)
	}
	installManagedLocal(t, devA.st, "task-shelf", "1.0.0")
	syncAll(t, devA, devB)

	// B gets the registration (source, repo, version) but nothing device-bound: it shows 「待在本机安装」.
	c, err := devB.st.Connectors().GetDynamicConnector("task-shelf")
	if err != nil {
		t.Fatalf("managed registration not synced: %v", err)
	}
	if c.RuntimeMode != "managed" || c.InstallSource != "github" || c.SourceRepo != "acme/task-shelf" || c.InstalledVersion != "1.0.0" || c.BaseURL != "" || c.Scope != wbconnectors.ConnectorScopePerDevice {
		t.Fatalf("B registration: %+v", c)
	}
	if _, err := devB.st.Connectors().GetDynamicConnectorLocal("task-shelf"); err == nil {
		t.Fatal("sync must not create a local install on the receiver")
	}
	// The exported record never carries the package path, socket, token or PID.
	recs, err := wbconnectors.NewSyncAdapter(devA.st.Connectors(), devA.st).ExportAll(context.Background(), syncer.ExportOpts{IncludeCredentials: true})
	if err != nil || len(recs) != 1 {
		t.Fatalf("export: %v %v", recs, err)
	}
	for _, leak := range []string{"/home/a/", "managed.invalid", "bin/linux_amd64", "\"sha256\"", "pid", "token"} {
		if strings.Contains(string(recs[0].Payload), leak) {
			t.Fatalf("exported payload leaks %q: %s", leak, recs[0].Payload)
		}
	}

	// Converged: a second round uploads nothing (No Re-Emit).
	be.ResetStats()
	syncAll(t, devB, devA, devB)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after convergence, got %d", be.UploadedBytes)
	}

	// B installs it locally: local only, nothing goes out.
	installManagedLocal(t, devB.st, "task-shelf", "1.0.0")
	be.ResetStats()
	syncAll(t, devB, devA)
	if be.UploadedBytes != 0 {
		t.Fatalf("a local install must not be uploaded, got %d bytes", be.UploadedBytes)
	}

	// Offline concurrency: A upgrades (managed group) while B renames (base group): both survive.
	ca, _ := devA.st.Connectors().GetDynamicConnector("task-shelf")
	ca.InstalledVersion = "1.1.0"
	if _, err := devA.st.Connectors().SaveDynamicConnector(*ca); err != nil {
		t.Fatal(err)
	}
	cb, _ := devB.st.Connectors().GetDynamicConnector("task-shelf")
	cb.Name = "书签架"
	if _, err := devB.st.Connectors().SaveDynamicConnector(*cb); err != nil {
		t.Fatal(err)
	}
	syncAll(t, devA, devB, devA, devB)
	for i, d := range []*testDevice{devA, devB} {
		got, _ := d.st.Connectors().GetDynamicConnector("task-shelf")
		if got.Name != "书签架" || got.InstalledVersion != "1.1.0" || got.RuntimeMode != "managed" {
			t.Fatalf("device %d after field merge: %+v", i, got)
		}
	}
	// B's local install is untouched by A's upgrade (it upgrades when the user asks).
	if lb, _ := devB.st.Connectors().GetDynamicConnectorLocal("task-shelf"); lb == nil || lb.Managed == nil || lb.Managed.Version != "1.0.0" {
		t.Fatalf("B local install changed by sync: %+v", lb)
	}
	be.ResetStats()
	syncAll(t, devA, devB)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after the merge converged, got %d", be.UploadedBytes)
	}

	// External connectors keep their pre-managed payload (no managed key).
	if _, err := devA.st.Connectors().SaveDynamicConnector(dynConn("nas", "http://nas.lan:9090")); err != nil {
		t.Fatal(err)
	}
	syncAll(t, devA, devB)
	if n, _ := devB.st.Connectors().GetDynamicConnector("nas"); n == nil || n.RuntimeMode != "" || n.InstallSource != "" {
		t.Fatalf("external registration got managed fields: %+v", n)
	}

	// Full backup → restore on a fresh device: the registration comes back, never a local install.
	bk, err := devA.eng.CreateDeviceBackup(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	devC := newConnectorsTestDevice(t, be, "Mac-C", false)
	if _, err := devC.eng.RestoreDeviceBackup(context.Background(), bk["key"].(string), []string{store.SyncModConnectors}); err != nil {
		t.Fatal(err)
	}
	if rc, err := devC.st.Connectors().GetDynamicConnector("task-shelf"); err != nil || rc.RuntimeMode != "managed" || rc.InstalledVersion != "1.1.0" || rc.SourceRepo != "acme/task-shelf" {
		t.Fatalf("restored managed registration: %+v %v", rc, err)
	}
	if _, err := devC.st.Connectors().GetDynamicConnectorLocal("task-shelf"); err == nil {
		t.Fatal("restore must not create a local install")
	}

	// Module snapshot rollback restores the registration and keeps A's local install.
	snaps, err := devA.eng.ListSnapshots(context.Background(), store.SyncModConnectors)
	if err != nil || len(snaps) == 0 {
		t.Fatalf("no connectors snapshot: %v", err)
	}
	_ = devA.st.Connectors().SyncDeleteDynamicConnector("task-shelf")
	installManagedLocal(t, devA.st, "task-shelf", "1.1.0")
	if _, err := devA.eng.RestoreModuleSnapshot(context.Background(), store.SyncModConnectors, snaps[0].Key); err != nil {
		t.Fatal(err)
	}
	if r, err := devA.st.Connectors().GetDynamicConnector("task-shelf"); err != nil || r.RuntimeMode != "managed" {
		t.Fatalf("snapshot rollback: %+v %v", r, err)
	}
	if l, _ := devA.st.Connectors().GetDynamicConnectorLocal("task-shelf"); l == nil || l.Managed == nil || l.Managed.Version != "1.1.0" {
		t.Fatalf("snapshot rollback touched the local install: %+v", l)
	}
}
