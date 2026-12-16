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

// Offline edits of different fields of one source must both survive, and settle without traffic.
func TestHotSourceConcurrentFields(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := store.SyncModules{Hot: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(adapters.NewHotAdapter(devA.st))
	devB.eng.Register(adapters.NewHotAdapter(devB.st))

	base := store.HotSourceConfig{ID: "zhihu", Enabled: true, Sort: 1, IntervalS: 600}
	if _, err := devA.st.UpsertHotSource(base); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	a, b := base, base
	a.IntervalS = 1800
	b.Sort = 7
	if _, err := devA.st.UpsertHotSource(a); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.UpsertHotSource(b); err != nil {
		t.Fatal(err)
	}
	// Device state in cache.db stays on the device.
	_ = devA.st.RecordHotFetchError("zhihu", 1700000000, "HTTP 401")
	_ = devA.st.SaveHotMerges(map[string]string{"i1": "g"})
	for range 2 {
		_, _ = devA.eng.RunSync(ctx, nil)
		_, _ = devB.eng.RunSync(ctx, nil)
	}
	for name, st := range map[string]*store.Store{"A": devA.st, "B": devB.st} {
		got, err := st.GetHotSource("zhihu")
		if err != nil || got.IntervalS != 1800 || got.Sort != 7 {
			t.Fatalf("%s lost an offline edit: %+v %v", name, got, err)
		}
	}
	if states, _ := devB.st.ListHotSourceStates(); len(states) != 0 {
		t.Fatalf("source state synced: %v", states)
	}
	if merges, _ := devB.st.ListHotMerges(); len(merges) != 0 {
		t.Fatalf("AI merges synced: %v", merges)
	}
	for name, e := range map[string]*syncer.Engine{"A": devA.eng, "B": devB.eng} {
		rep, err := e.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if m := rep.Modules[store.SyncModHot]; m.Pushed != 0 || m.Pulled != 0 {
			t.Fatalf("%s still has traffic: %+v", name, m)
		}
	}
}
