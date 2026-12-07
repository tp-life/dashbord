package adapters_test

import (
	"context"
	"testing"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
	"dashbord/internal/syncer/adapters"
)

func TestHotRadarMultiDeviceSync(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Hot: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(adapters.NewHotAdapter(devA.st))
	devB.eng.Register(adapters.NewHotAdapter(devB.st))

	// 1. Bidirectional CRUD on sources, keywords, and settings.
	if _, err := devA.st.UpsertHotSource(store.HotSourceConfig{ID: "hackernews", Enabled: true, Sort: 0, IntervalS: 600}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.AddHotKeyword("Go", "watch"); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.SaveHotSettings(store.HotSettings{DefaultView: "aggregate", DefaultCategory: "tech", DailyHotBaseURL: "https://hot.example.com", RetentionDays: 7}); err != nil {
		t.Fatal(err)
	}
	// Cache items on A must NEVER leak into sync.
	_ = devA.st.UpsertHotItemsAndSamples([]store.HotItem{{ID: "i1", Source: "hackernews", Title: "Cache item", LastRank: 1}}, 1700000000)

	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	srcB, err := devB.st.GetHotSource("hackernews")
	if err != nil || srcB.IntervalS != 600 {
		t.Fatalf("expected source on B, got %+v err=%v", srcB, err)
	}
	cfgB, _ := devB.st.GetHotSettings()
	if cfgB.DailyHotBaseURL != "https://hot.example.com" {
		t.Fatalf("expected settings synced to B, got %+v", cfgB)
	}
	if cachedB, _ := devB.st.ListRecentHotItems(0); len(cachedB) != 0 {
		t.Fatalf("cache.db items must NOT sync to B, got %d", len(cachedB))
	}

	// 2. Concurrent addition of the SAME keyword on both devices -> deterministic UUIDv5 prevents duplicates!
	if _, err := devA.st.AddHotKeyword("Rust", "watch"); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.AddHotKeyword("rust", "watch"); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)

	kwsA, _ := devA.st.ListHotKeywords()
	kwsB, _ := devB.st.ListHotKeywords()
	if len(kwsA) != 2 || len(kwsB) != 2 {
		t.Fatalf("expected 2 deduplicated keywords on both devices, got A=%d B=%d", len(kwsA), len(kwsB))
	}

	// 3. Second sync uploads 0 records (no re-emit).
	rep, err := devA.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m := rep.Modules[store.SyncModHot]; m.Pushed != 0 || m.Pulled != 0 {
		t.Fatalf("expected 0-byte second sync, got %+v", m)
	}

	// 4. Snapshot restore roundtrip.
	ha := adapters.NewHotAdapter(devA.st)
	snap, err := ha.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	devC := newTestDevice(t, syncer.NewMemoryBackend(), "Fresh-C", mods)
	hc := adapters.NewHotAdapter(devC.st)
	if _, err := hc.RestoreSnapshot(ctx, snap, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if kwsC, _ := devC.st.ListHotKeywords(); len(kwsC) != 2 {
		t.Fatalf("expected 2 keywords after snapshot restore, got %d", len(kwsC))
	}
}
