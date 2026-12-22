package adapters_test

import (
	"context"
	"sync/atomic"
	"testing"

	"dashbord/internal/store"
	"github.com/tp-life/workbench/syncer"
	"dashbord/internal/syncer/adapters"
)

func TestTailscaleProfileSyncMultiClusterNoConflictAndLocalIsolation(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModTailscale: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(adapters.NewTailscaleAdapter(devA.st))
	devB.eng.Register(adapters.NewTailscaleAdapter(devB.st))

	var reloadCount atomic.Int32
	devB.eng.OnTailscaleSynced = func() { reloadCount.Add(1) }

	// Device A has local headscale override ("local") + Company Headscale profile with API key.
	_, _ = devA.st.SaveConnector("tailscale", store.ConnectorInput{
		Enabled: true,
		Settings: map[string]string{
			"binary":         "/opt/homebrew/bin/tailscale",
			"privilege":      "operator",
			"headscale_host": "local", // MUST NOT leak to B!
		},
	})
	_, err := devA.st.UpsertTailscaleControlProfile(store.TailscaleControlProfile{
		Name:            "公司集群",
		ServerURL:       "https://hs-work.example.com/",
		HeadscaleHostID: "host-work",
		DefaultUser:     "work-user",
		APIKey:          "secret-work-api-key",
	}, false)
	if err != nil {
		t.Fatal(err)
	}

	// Device B independently adds Personal Headscale profile + its own local settings.
	_, _ = devB.st.SaveConnector("tailscale", store.ConnectorInput{
		Enabled: false,
		Settings: map[string]string{
			"binary":         "/usr/bin/tailscale",
			"privilege":      "sudo",
			"headscale_host": "local",
		},
	})
	_, err = devB.st.UpsertTailscaleControlProfile(store.TailscaleControlProfile{
		Name:            "个人集群",
		ServerURL:       "https://hs-home.example.com",
		HeadscaleHostID: "host-home",
		DefaultUser:     "home-user",
		APIKey:          "secret-home-api-key",
	}, false)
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
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Both devices must have BOTH profiles (merged by URL, 0 conflicts), while local CLI settings
	// and local headscale_host="local" remain completely untouched!
	profsA, _ := devA.st.ListTailscaleControlProfiles()
	profsB, _ := devB.st.ListTailscaleControlProfiles()
	if len(profsA) != 2 || len(profsB) != 2 {
		t.Fatalf("expected 2 merged profiles on both devices, got A=%d B=%d", len(profsA), len(profsB))
	}
	if reloadCount.Load() == 0 {
		t.Fatalf("expected OnTailscaleSynced callback to fire on B")
	}

	connB, _ := devB.st.GetConnector("tailscale")
	if connB.Enabled != false || connB.Settings["binary"] != "/usr/bin/tailscale" || connB.Settings["privilege"] != "sudo" || connB.Settings["headscale_host"] != "local" {
		t.Fatalf("B's machine-local settings were clobbered: enabled=%v settings=%+v", connB.Enabled, connB.Settings)
	}

	// sync_credentials=false: B must NOT receive A's work API key, AND B's own home API key must be preserved.
	for _, p := range profsB {
		if p.ServerURL == "https://hs-work.example.com" && p.APIKey != "" {
			t.Fatalf("API key leaked to B when sync_credentials=false")
		}
		if p.ServerURL == "https://hs-home.example.com" && p.APIKey != "secret-home-api-key" {
			t.Fatalf("B's local API key was lost on sync: got %q", p.APIKey)
		}
	}

	// 0-byte upload after convergence.
	be.UploadedBytes = 0
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 uploaded bytes after convergence, got %d", be.UploadedBytes)
	}

	// Changing machine-local binary/privilege on A must NOT emit any sync outbox entry.
	be.UploadedBytes = 0
	_, _ = devA.st.SaveConnector("tailscale", store.ConnectorInput{
		Enabled: true,
		Settings: map[string]string{
			"binary":           "/usr/local/bin/tailscale",
			"privilege":        "sudo",
			"headscale_host":   "local",
			"control_profiles": connB.Settings["control_profiles"],
		},
	})
	_, _ = devA.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("machine-local setting change should upload 0 bytes, got %d", be.UploadedBytes)
	}

	// Deleting a profile on A propagates cleanly to B.
	workID := store.TailscaleControlProfileID("https://hs-work.example.com")
	if err := devA.st.DeleteTailscaleControlProfile(workID); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	profsB, _ = devB.st.ListTailscaleControlProfiles()
	if len(profsB) != 1 || profsB[0].ServerURL != "https://hs-home.example.com" {
		t.Fatalf("expected work profile deletion to propagate to B, got %+v", profsB)
	}
}
