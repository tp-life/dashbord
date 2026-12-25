package store

import (
	"strings"
	"testing"
)

// Settings saved by the pre-kernel flagship (typed module struct, proxyd_apply_mode) read back in
// the kernel shape, and the next save drops the legacy field.
func TestSyncSettingsUpgradesLegacyFlagshipJSON(t *testing.T) {
	s := openStoreForConnectorTest(t)
	legacy := map[string]any{
		"enabled": true, "device_id": "dev-1", "device_name": "Mac", "provider": "r2",
		"bucket": "b", "access_key": "ak", "secret_key": "sk", "passphrase": "pp",
		"modules": map[string]bool{
			"notes": true, "schedule": false, "projects": false, "rss": false, "market": false,
			"hosts": true, "proxyd": true, "preferences": false, "plugins": false, "module_data": false,
			"collect": false, "books": false, "github": false,
		},
		"proxyd_apply_mode": "auto",
	}
	if err := s.saveEncryptedSetting(syncSettingsKey, legacy); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetSyncSettings()
	if err != nil {
		t.Fatal(err)
	}
	if got.DeviceID != "dev-1" || got.SecretKey != "sk" || got.Passphrase != "pp" || got.Prefix != "dashbord-sync" {
		t.Fatalf("identity/secrets: %+v", got)
	}
	if got.ApplyMode(SyncModProxyd) != "auto" {
		t.Fatalf("proxyd apply mode = %q, want auto", got.ApplyMode(SyncModProxyd))
	}
	// The saved module set replaces the defaults: schedule/rss/... stay off although they default on.
	for id, want := range map[string]bool{SyncModNotes: true, SyncModHosts: true, SyncModProxyd: true, SyncModSchedule: false, SyncModRSS: false, SyncModBooks: false} {
		if got.ModuleEnabled(id) != want {
			t.Fatalf("module %s = %v, want %v", id, got.ModuleEnabled(id), want)
		}
	}

	if _, err := s.SaveSyncSettings(got); err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if _, err := s.getEncryptedSetting(syncSettingsKey, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["proxyd_apply_mode"]; ok {
		t.Fatalf("legacy field kept after save: %v", raw)
	}
	again, _ := s.GetSyncSettings()
	if again.ApplyMode(SyncModProxyd) != "auto" || !again.ModuleEnabled(SyncModHosts) || again.ModuleEnabled(SyncModSchedule) {
		t.Fatalf("round trip: %+v", again)
	}
}

// A fresh device gets the flagship defaults (brand prefix, default-selected modules, preview mode).
func TestSyncSettingsFreshDefaults(t *testing.T) {
	s := openStoreForConnectorTest(t)
	got, err := s.GetSyncSettings()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(got.DeviceID) == "" || got.Prefix != "dashbord-sync" || got.ApplyMode(SyncModProxyd) != "preview" {
		t.Fatalf("defaults: %+v", got)
	}
	if !got.ModuleEnabled(SyncModNotes) || !got.ModuleEnabled(SyncModModuleData) || got.ModuleEnabled(SyncModProxyd) || got.ModuleEnabled(SyncModHosts) {
		t.Fatalf("default modules: %v", got.Modules)
	}
}
