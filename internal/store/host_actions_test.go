package store

import (
	"path/filepath"
	"reflect"
	"testing"

	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
	"github.com/tp-life/workbench/crypto"
)

func TestResolveHostExtensionVisibility(t *testing.T) {
	prefs := DefaultHostActionsPrefs()

	// Both connectors disabled -> connector-gated extensions hidden; builtin FRP extensions stay visible.
	vis := ResolveHostExtensionVisibility(prefs, map[string]bool{"tailscale": false, "proxyd": false})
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
	vis = ResolveHostExtensionVisibility(prefs, map[string]bool{"tailscale": true, "proxyd": false})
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
	vis = ResolveHostExtensionVisibility(prefs, map[string]bool{"tailscale": true, "proxyd": false})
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
	saved, err := st.SaveHostActionsPrefs(HostActionsPrefs{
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
	if saved.ExtensionOrder[0] != "proxynode" || saved.ExtensionOrder[1] != "frps" || len(saved.ExtensionOrder) != len(HostExtensionKeys) {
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
