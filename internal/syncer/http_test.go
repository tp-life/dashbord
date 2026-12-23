package syncer

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tp-life/workbench/crypto"
	"dashbord/internal/events"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
	wbsyncer "github.com/tp-life/workbench/syncer"
)

func openSyncTestStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, dir
}

// memAdapter is a minimal key/value Adapter for exercising the flagship wrapper.
type memAdapter struct {
	mu   sync.Mutex
	mod  string
	data map[string]string
}

func (a *memAdapter) Module() string { return a.mod }

func (a *memAdapter) record(k, v string) wbsyncer.ChangeRecord {
	raw, _ := json.Marshal(map[string]string{"v": v})
	h, _ := wbsyncer.CanonicalHash(map[string]string{"v": v})
	return wbsyncer.ChangeRecord{EntityType: "kv", EntityID: k, Hash: h, Payload: raw}
}

func (a *memAdapter) ExportAll(context.Context, wbsyncer.ExportOpts) ([]wbsyncer.ChangeRecord, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []wbsyncer.ChangeRecord
	for k, v := range a.data {
		out = append(out, a.record(k, v))
	}
	return out, nil
}

func (a *memAdapter) ExportEntity(_ context.Context, _, id string, _ wbsyncer.ExportOpts) (*wbsyncer.ChangeRecord, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	v, ok := a.data[id]
	if !ok {
		return nil, nil
	}
	rec := a.record(id, v)
	return &rec, nil
}

func (a *memAdapter) ApplyRemote(_ context.Context, rec wbsyncer.ChangeRecord, _ *store.SyncState, _ wbsyncer.ApplyOpts) (wbsyncer.ApplyResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var body struct{ V string }
	_ = json.Unmarshal(rec.Payload, &body)
	a.data[rec.EntityID] = body.V
	return wbsyncer.ApplyResult{Applied: true, NotifyChange: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
}

func (a *memAdapter) RestoreSnapshot(context.Context, []wbsyncer.ChangeRecord, wbsyncer.ApplyOpts) (wbsyncer.RestoreResult, error) {
	return wbsyncer.RestoreResult{}, nil
}

// notesMeta / notesRefresh stand in for what modules/notes declares (syncer.MetaProvider).
var (
	notesMeta    = wbsyncer.ModuleMeta{Title: "笔记", DefaultEnabled: true}
	notesRefresh = []wbsyncer.RefreshEvent{{Type: events.TypeNotesChanged, Summary: "同步更新笔记"}}
)

// Settings travel in the kernel shape (module map, apply_modes); a legacy client's
// "proxyd_apply_mode" is still accepted, and secrets never leave the server.
func TestFlagshipSettingsJSONAndSecretRedaction(t *testing.T) {
	st, dir := openSyncTestStore(t)
	eng := New(st, dir)
	eng.BackendOverride = wbsyncer.NewMemoryBackend()
	eng.KDFMinIters = 1000
	eng.RegisterModule(&memAdapter{mod: store.SyncModNotes, data: map[string]string{"n1": "hello"}}, &notesMeta, notesRefresh)

	r := chi.NewRouter()
	eng.Mount(r)
	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	rec := doReq(http.MethodPut, "/sync/settings", map[string]any{
		"enabled":           true,
		"device_name":       "Work-Mac",
		"endpoint":          "https://mock.r2.example",
		"bucket":            "priv-sync",
		"access_key":        "ak-123",
		"secret_key":        "super-secret-r2-key",
		"passphrase":        "my-e2ee-passphrase",
		"modules":           map[string]bool{"notes": true, "proxyd": true},
		"proxyd_apply_mode": "auto",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /sync/settings: %d %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{"/sync/settings"} {
		rec = doReq(http.MethodGet, path, nil)
		body := rec.Body.String()
		if strings.Contains(body, "super-secret-r2-key") || strings.Contains(body, "my-e2ee-passphrase") {
			t.Fatalf("secrets leaked: %s", body)
		}
		var got store.SyncSettings
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if !got.HasSecret || !got.HasPassphrase || got.ApplyMode(store.SyncModProxyd) != "auto" || !got.Modules[store.SyncModNotes] || !got.Modules[store.SyncModProxyd] || got.Modules[store.SyncModRSS] {
			t.Fatalf("unexpected settings JSON: %s", body)
		}
		if !strings.Contains(body, `"apply_modes":{"proxyd":"auto"}`) || strings.Contains(body, "proxyd_apply_mode") {
			t.Fatalf("settings JSON is not in the kernel shape: %s", body)
		}
	}
	saved, _ := st.GetSyncSettings()
	if saved.SecretKey != "super-secret-r2-key" || saved.ApplyMode(store.SyncModProxyd) != "auto" {
		t.Fatalf("stored settings: %+v", saved)
	}

	if rec = doReq(http.MethodPost, "/sync/init-passphrase", map[string]any{"passphrase": "my-e2ee-passphrase"}); rec.Code != http.StatusOK {
		t.Fatalf("init-passphrase: %d %s", rec.Code, rec.Body.String())
	}
	if rec = doReq(http.MethodPost, "/sync/run", map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("run: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodGet, "/sync/status", nil)
	var status wbsyncer.SyncStatus
	_ = json.Unmarshal(rec.Body.Bytes(), &status)
	// The host-owned modules plus the registered business module, in UI order (notes first).
	if len(status.Modules) != len(hostModules)+1 || status.Modules[0].Module != store.SyncModNotes {
		t.Fatalf("status must list the catalog in UI order: %+v", status.Modules)
	}
	// Legacy proxyd preview routes stay mounted (no proxyd adapter here: nothing pending).
	if rec = doReq(http.MethodGet, "/sync/proxyd/pending", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending":false`) {
		t.Fatalf("proxyd pending: %d %s", rec.Code, rec.Body.String())
	}
}

// Remote merges publish the same flagship events as before (status, per-module refresh) and fire
// the Tailscale reload hook.
func TestFlagshipNotices(t *testing.T) {
	be := wbsyncer.NewMemoryBackend()
	newDevice := func(name string) (*Engine, *memAdapter, *memAdapter) {
		st, dir := openSyncTestStore(t)
		cfg, _ := st.GetSyncSettings()
		cfg.DeviceName = name
		cfg.Endpoint, cfg.Bucket, cfg.AccessKey, cfg.SecretKey = "https://mock.r2.example", "priv", "ak", "sk"
		cfg.Passphrase = "secret-pass-123"
		cfg.Modules = map[string]bool{store.SyncModNotes: true, store.SyncModTailscale: true}
		if _, err := st.SaveSyncSettings(cfg); err != nil {
			t.Fatal(err)
		}
		eng := New(st, dir)
		eng.BackendOverride = be
		eng.KDFMinIters = 1000
		notes := &memAdapter{mod: store.SyncModNotes, data: map[string]string{}}
		ts := &memAdapter{mod: store.SyncModTailscale, data: map[string]string{}}
		eng.RegisterModule(notes, &notesMeta, notesRefresh)
		eng.Register(ts)
		return eng, notes, ts
	}
	ctx := context.Background()
	engA, notesA, tsA := newDevice("A")
	notesA.data["n1"] = "hi"
	tsA.data["p1"] = "ctrl"
	if _, err := engA.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	engB, _, _ := newDevice("B")
	bus := events.New()
	var mu sync.Mutex
	seen := map[string]int{}
	bus.Tap(func(ev events.Event) {
		mu.Lock()
		seen[ev.Type]++
		mu.Unlock()
	})
	engB.Events = bus
	reloads := 0
	engB.OnTailscaleSynced = func() { reloads++ }
	if _, err := engB.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if seen[events.TypeSyncStatus] != 1 || seen[events.TypeNotesChanged] != 1 || seen[events.TypeTailscaleChanged] != 1 || reloads != 1 {
		t.Fatalf("events=%v reloads=%d", seen, reloads)
	}
}
