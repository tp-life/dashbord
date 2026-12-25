package store

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tp-life/workbench/crypto"

	hostmodel "dashbord/modules/hostkit/model"
)

func TestResolveHostExtensionVisibility(t *testing.T) {
	prefs := hostmodel.DefaultHostActionsPrefs()

	// Both connectors disabled -> connector-gated extensions hidden; builtin FRP extensions stay visible.
	vis := hostmodel.ResolveHostExtensionVisibility(prefs, map[string]bool{"tailscale": false, "proxyd": false})
	for _, k := range []string{"tailscale", "headscale", "proxynode"} {
		if vis[k] {
			t.Fatalf("expected %s hidden when connectors disabled, got true", k)
		}
	}
	for _, k := range []string{"frps", "frpc"} {
		if !vis[k] {
			t.Fatalf("expected builtin FRP extension %s visible even when tailscale connector is disabled", k)
		}
	}

	// Enable tailscale only -> tailscale/headscale/frps/frpc visible, proxynode hidden
	vis = hostmodel.ResolveHostExtensionVisibility(prefs, map[string]bool{"tailscale": true, "proxyd": false})
	for _, k := range []string{"tailscale", "headscale", "frps", "frpc"} {
		if !vis[k] {
			t.Fatalf("expected %s visible when tailscale connector enabled", k)
		}
	}
	if vis["proxynode"] {
		t.Fatalf("expected proxynode hidden when proxyd disabled")
	}

	// Manual overrides take precedence over connector state
	prefs.Extensions["proxynode"] = "show"
	prefs.Extensions["headscale"] = "hide"
	vis = hostmodel.ResolveHostExtensionVisibility(prefs, map[string]bool{"tailscale": true, "proxyd": false})
	if !vis["proxynode"] {
		t.Fatalf("expected proxynode=show override to force visible")
	}
	if vis["headscale"] {
		t.Fatalf("expected headscale=hide override to force hidden")
	}
}

func TestHostActionsPrefsAndInitScriptsPersistence(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(filepath.Join(dir, "dashbord.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Default settings with connectors off
	settings, err := st.GetHostActionsSettings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.EffectiveExtensions["tailscale"] || settings.EffectiveExtensions["proxynode"] {
		t.Fatalf("expected default auto extensions off when connectors disabled: %+v", settings.EffectiveExtensions)
	}

	// Turn on proxyd connector -> proxynode becomes effective automatically
	if _, err := st.SaveConnector("proxyd", ConnectorInput{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	settings, err = st.GetHostActionsSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !settings.EffectiveExtensions["proxynode"] || settings.EffectiveExtensions["tailscale"] {
		t.Fatalf("expected proxynode true and tailscale false: %+v", settings.EffectiveExtensions)
	}

	// Save manual override + custom order + explicit empty PinnedBuiltin
	saved, err := st.DeployStore().SaveHostActionsPrefs(hostmodel.HostActionsPrefs{
		Extensions: map[string]string{
			"tailscale": "show",
			"proxynode": "hide",
		},
		ExtensionOrder: []string{"proxynode", "frps", "unknown"},
		PinnedBuiltin:  []string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.ExtensionOrder[0] != "proxynode" || saved.ExtensionOrder[1] != "frps" || len(saved.ExtensionOrder) != len(hostmodel.HostExtensionKeys) {
		t.Fatalf("unexpected normalized order: %v", saved.ExtensionOrder)
	}
	if len(saved.PinnedBuiltin) != 0 {
		t.Fatalf("expected explicit empty PinnedBuiltin to stay empty, got %v", saved.PinnedBuiltin)
	}

	settings, err = st.GetHostActionsSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !settings.EffectiveExtensions["tailscale"] || settings.EffectiveExtensions["proxynode"] {
		t.Fatalf("overrides did not persist: %+v", settings.EffectiveExtensions)
	}

	// Host components persistence
	ds := st.DeployStore()
	h, err := ds.CreateHost(hostmodel.HostInput{Name: "srv", Host: "10.0.0.2", Port: 22, Username: "root", AuthType: "password", Password: "p"})
	if err != nil {
		t.Fatal(err)
	}
	wantComps := hostmodel.HostComponents{
		Headscale: hostmodel.ComponentStatus{Installed: true, Running: true, Managed: true, Version: "0.23.0", Summary: "https://hs.local"},
		Frps:      hostmodel.ComponentStatus{Installed: true, Running: false, Managed: true, Summary: ":7000"},
	}
	if err := ds.SetHostComponents(h.ID, wantComps); err != nil {
		t.Fatal(err)
	}
	reloaded, err := ds.GetHost(h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reloaded.Components, wantComps) {
		t.Fatalf("components mismatch: got %+v want %+v", reloaded.Components, wantComps)
	}

	// InitScript pinning + exec_mode + sort_order
	sc, err := ds.SaveInitScript(hostmodel.InitScript{
		Name:             "查看磁盘",
		Description:      "df -h",
		Script:           "df -h",
		PinnedToHostMenu: true,
		ExecMode:         "terminal",
		SortOrder:        5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sc.PinnedToHostMenu || sc.ExecMode != "terminal" || sc.SortOrder != 5 {
		t.Fatalf("unexpected saved init script quick fields: %+v", sc)
	}
	order := 1
	updatedSc, err := ds.UpdateInitScriptQuickMeta(sc.ID, false, "task", &order)
	if err != nil {
		t.Fatal(err)
	}
	if updatedSc.PinnedToHostMenu || updatedSc.ExecMode != "task" || updatedSc.SortOrder != 1 {
		t.Fatalf("unexpected patched init script: %+v", updatedSc)
	}
}

// Host quick-action prefs moved to the deploy module: values written by the old flagship store
// ("enc:v1:" + ciphertext) are rewritten into the kernel-sealed format when the store opens, and
// that format stays readable by the old flagship read path (protected JSON, falling back to
// decrypting the bare ciphertext).
func TestHostActionsPrefsStorageCompat(t *testing.T) {
	st := openStoreForConnectorTest(t)
	want := hostmodel.HostActionsPrefs{Extensions: map[string]string{"proxynode": "show"}, PinnedBuiltin: []string{}}

	// Old flagship write -> new read.
	enc, err := st.marshalEncryptedJSON(hostmodel.NormalizeHostActionsPrefs(want))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO app_settings (key, value_enc, updated_at) VALUES ('host_actions_prefs', ?, CURRENT_TIMESTAMP)`, enc); err != nil {
		t.Fatal(err)
	}
	if err := st.migrateLegacyHostActionsPrefs(); err != nil { // what the next Open runs
		t.Fatal(err)
	}
	var migrated string
	_ = st.db.QueryRow(`SELECT value_enc FROM app_settings WHERE key='host_actions_prefs'`).Scan(&migrated)
	if strings.HasPrefix(migrated, encPrefix) {
		t.Fatalf("legacy value not migrated: %q", migrated)
	}
	if err := st.migrateLegacyHostActionsPrefs(); err != nil { // idempotent
		t.Fatal(err)
	}
	got, err := st.DeployStore().GetHostActionsPrefs()
	if err != nil {
		t.Fatal(err)
	}
	if got.Extensions["proxynode"] != "show" || len(got.PinnedBuiltin) != 0 {
		t.Fatalf("legacy value not read: %+v", got)
	}

	// New write -> old flagship read path.
	want.Extensions["proxynode"] = "hide"
	if _, err := st.DeployStore().SaveHostActionsPrefs(want); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := st.db.QueryRow(`SELECT value_enc FROM app_settings WHERE key='host_actions_prefs'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var old hostmodel.HostActionsPrefs
	if !st.unmarshalProtectedJSONChecked(stored, &old) {
		plain, err := st.cipher.Decrypt(stored)
		if err != nil {
			t.Fatalf("old read path cannot decrypt the new value: %v", err)
		}
		if err := json.Unmarshal([]byte(plain), &old); err != nil {
			t.Fatal(err)
		}
	}
	if old.Extensions["proxynode"] != "hide" {
		t.Fatalf("old read path got %+v", old)
	}
	// The save was recorded for sync under the hosts module with the shared entity ID.
	var n int
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM sync_outbox WHERE module='hosts' AND entity_type='host_actions_prefs' AND entity_id='default'`).Scan(&n)
	if n == 0 {
		t.Fatal("SaveHostActionsPrefs did not record a hosts sync change")
	}
}
