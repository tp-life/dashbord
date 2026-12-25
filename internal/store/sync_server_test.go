package store_test

import (
	"testing"

	"dashbord/internal/store"
)

func TestServerSyncSettings(t *testing.T) {
	cur := store.SyncSettings{
		Enabled: true, DeviceID: "desktop-device", DeviceName: "laptop",
		Bucket: "b", AccessKey: "ak", SecretKey: "sk", Passphrase: "pp", KeyEpoch: 3,
		Modules: map[string]bool{store.SyncModNotes: true, store.SyncModProxyd: true, store.SyncModTailscale: true, store.SyncModHosts: true},
	}
	got, err := store.ServerSyncSettings(cur, "vps")
	if err != nil {
		t.Fatal(err)
	}
	if got.DeviceID != "" {
		t.Fatal("the server must keep its own device ID (copying it breaks sync cursors)")
	}
	if got.DeviceName != "vps" || !got.Enabled || got.KeyEpoch != 3 || got.SecretKey != "sk" || got.Passphrase != "pp" {
		t.Fatalf("settings = %+v", got)
	}
	if got.Modules[store.SyncModProxyd] || got.Modules[store.SyncModTailscale] || !got.Modules[store.SyncModNotes] || !got.Modules[store.SyncModHosts] {
		t.Fatalf("modules = %+v", got.Modules)
	}
	if cur.DeviceID != "desktop-device" || !cur.Modules[store.SyncModProxyd] {
		t.Fatal("the local settings must not be modified")
	}
	for _, bad := range []store.SyncSettings{{}, {Bucket: "b", AccessKey: "ak", SecretKey: "sk"}} {
		if _, err := store.ServerSyncSettings(bad, "vps"); err == nil {
			t.Errorf("incomplete settings accepted: %+v", bad)
		}
	}
}
