package store_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/extensions/plugins"

	"dashbord/internal/store"
)

func TestPluginKVQuotaSecretsAndOutbox(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ps := st.Plugins()
	if err := ps.SavePlugin(plugins.Plugin{ID: "kvq", Name: "q", Version: "1.0.0", Source: plugins.PluginSourceGitHub, Enabled: true, Manifest: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	big, _ := json.Marshal(strings.Repeat("x", plugins.PluginKVMaxValueBytes))
	if err := ps.SetPluginKV("kvq", "big", big, false, false); !errors.Is(err, plugins.ErrPluginKVTooLarge) {
		t.Fatalf("per-value limit: %v", err)
	}
	chunk, _ := json.Marshal(strings.Repeat("y", 250<<10))
	var quotaErr error
	for i := 0; i < 45 && quotaErr == nil; i++ {
		quotaErr = ps.SetPluginKV("kvq", "k"+string(rune('a'+i)), chunk, false, false)
	}
	if !errors.Is(quotaErr, plugins.ErrPluginKVQuota) {
		t.Fatalf("total quota: %v", quotaErr)
	}
	used, _, _ := ps.PluginKVUsage("kvq")
	if used > plugins.PluginKVMaxTotalBytes {
		t.Fatalf("usage %d exceeds quota", used)
	}
	// local_only keys: bigger per-key limit, separate total.
	bigLocal, _ := json.Marshal(strings.Repeat("z", 1<<20))
	if err := ps.SetPluginKV("kvq", "cache", bigLocal, false, true); err != nil {
		t.Fatalf("local_only 1 MB value: %v", err)
	}
	tooBig, _ := json.Marshal(strings.Repeat("z", plugins.PluginKVMaxLocalValueBytes))
	if err := ps.SetPluginKV("kvq", "cache2", tooBig, false, true); !errors.Is(err, plugins.ErrPluginKVTooLarge) {
		t.Fatalf("local per-value limit: %v", err)
	}
	// Turning the big local key into a synced key is refused (synced per-key limit).
	if err := ps.SetPluginKV("kvq", "cache", bigLocal, false, false); !errors.Is(err, plugins.ErrPluginKVTooLarge) {
		t.Fatalf("local→synced big value: %v", err)
	}
	// Overwriting an existing key with a same-size value is allowed at the quota edge.
	if err := ps.SetPluginKV("kvq", "ka", chunk, false, false); err != nil {
		t.Fatalf("overwrite at quota: %v", err)
	}

	// Secrets round-trip but are sealed at rest.
	var kv *plugins.PluginKV
	if err := ps.SetPluginKV("kvq", "tok", json.RawMessage(`"ghp_secret"`), true, false); err != nil {
		t.Fatal(err)
	}
	kv, err = ps.GetPluginKV("kvq", "tok")
	if err != nil || string(kv.Value) != `"ghp_secret"` || !kv.Secret {
		t.Fatalf("secret round trip: %+v %v", kv, err)
	}
	// No database file (main or WAL) may contain the plaintext.
	files, _ := filepath.Glob(filepath.Join(dir, "test.db*"))
	for _, f := range files {
		if b, _ := os.ReadFile(f); strings.Contains(string(b), "ghp_secret") {
			t.Fatalf("secret stored in plaintext in %s", filepath.Base(f))
		}
	}

	// local_only writes never reach the outbox; uninstall without purge keeps KV, with purge drops it.
	before, _ := st.CountSyncOutbox()
	_ = ps.SetPluginKV("kvq", "vol", json.RawMessage(`0.5`), false, true)
	after, _ := st.CountSyncOutbox()
	if after[store.SyncModPlugins] != before[store.SyncModPlugins] {
		t.Fatal("local_only KV entered the outbox")
	}
	start := time.Now().Add(time.Hour)
	if _, err := ps.UpsertExternalItem(plugins.ExternalItem{PluginID: "kvq", ExternalID: "e1", Title: "x", StartAt: start, EndAt: start.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := ps.DeletePlugin("kvq", true); err != nil {
		t.Fatal(err)
	}
	if list, _ := ps.ListPluginKV("kvq"); len(list) != 0 {
		t.Fatalf("purge kept %d keys", len(list))
	}
	if items, _ := ps.ListExternalItems(start.Add(-time.Hour), start.Add(3*time.Hour)); len(items) != 0 {
		t.Fatal("schedule items kept after uninstall")
	}
}

// §4.1: turning an already-synced key into local_only leaves a tombstone so other devices drop it.
func TestPluginKVBecomingLocalOnlyLeavesTombstone(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ps := st.Plugins()
	if err := ps.SavePlugin(plugins.Plugin{ID: "tomb", Name: "t", Version: "1.0.0", Source: plugins.PluginSourceGitHub, Enabled: true, Manifest: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if err := ps.SetPluginKV("tomb", "pos", json.RawMessage(`1`), false, false); err != nil {
		t.Fatal(err)
	}
	if err := ps.SetPluginKV("tomb", "pos", json.RawMessage(`2`), false, true); err != nil {
		t.Fatal(err)
	}
	items, err := st.ListSyncOutbox(store.SyncModPlugins)
	if err != nil {
		t.Fatal(err)
	}
	id := plugins.PluginKVSyncID("tomb", "pos")
	var last *store.SyncOutboxItem
	for i := range items {
		if items[i].EntityID == id {
			last = &items[i]
		}
	}
	if last == nil || !last.Deleted {
		t.Fatalf("expected a tombstone for %s, outbox: %+v", id, items)
	}
}
