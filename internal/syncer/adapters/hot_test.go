package adapters_test

import (
	"context"
	"testing"

	"dashbord/internal/store"
	modhot "github.com/tp-life/dashbord/modules/hot"
	"dashbord/internal/syncer"
	wbsyncer "github.com/tp-life/workbench/syncer"
)

func TestHotRadarMultiDeviceSync(t *testing.T) {
	ctx := context.Background()
	be := wbsyncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModHot: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(newHotAdapter(devA.st))
	devB.eng.Register(newHotAdapter(devB.st))

	// 1. Bidirectional CRUD on sources, keywords, and settings.
	if _, err := devA.st.HotStore().UpsertHotSource(modhot.HotSourceConfig{ID: "hackernews", Enabled: true, Sort: 0, IntervalS: 600}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.HotStore().AddHotKeyword("Go", "watch"); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.HotStore().SaveHotSettings(modhot.HotSettings{DefaultView: "aggregate", DefaultCategory: "tech", DailyHotBaseURL: "https://hot.example.com", RetentionDays: 7}); err != nil {
		t.Fatal(err)
	}
	// Cache items on A must NEVER leak into sync.
	_ = devA.st.HotStore().UpsertHotItemsAndSamples([]modhot.HotItem{{ID: "i1", Source: "hackernews", Title: "Cache item", LastRank: 1}}, 1700000000)

	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	srcB, err := devB.st.HotStore().GetHotSource("hackernews")
	if err != nil || srcB.IntervalS != 600 {
		t.Fatalf("expected source on B, got %+v err=%v", srcB, err)
	}
	cfgB, _ := devB.st.HotStore().GetHotSettings()
	if cfgB.DailyHotBaseURL != "https://hot.example.com" {
		t.Fatalf("expected settings synced to B, got %+v", cfgB)
	}
	if cachedB, _ := devB.st.HotStore().ListRecentHotItems(0); len(cachedB) != 0 {
		t.Fatalf("cache.db items must NOT sync to B, got %d", len(cachedB))
	}

	// 2. Concurrent addition of the SAME keyword on both devices -> deterministic UUIDv5 prevents duplicates!
	if _, err := devA.st.HotStore().AddHotKeyword("Rust", "watch"); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.HotStore().AddHotKeyword("rust", "watch"); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)

	kwsA, _ := devA.st.HotStore().ListHotKeywords()
	kwsB, _ := devB.st.HotStore().ListHotKeywords()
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
	ha := newHotAdapter(devA.st)
	snap, err := ha.ExportAll(ctx, wbsyncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	devC := newTestDevice(t, wbsyncer.NewMemoryBackend(), "Fresh-C", mods)
	hc := newHotAdapter(devC.st)
	if _, err := hc.RestoreSnapshot(ctx, snap, wbsyncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if kwsC, _ := devC.st.HotStore().ListHotKeywords(); len(kwsC) != 2 {
		t.Fatalf("expected 2 keywords after snapshot restore, got %d", len(kwsC))
	}
}

// Offline edits of different fields of one source must both survive, and settle without traffic.
func TestHotSourceConcurrentFields(t *testing.T) {
	ctx := context.Background()
	be := wbsyncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModHot: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	devA.eng.Register(newHotAdapter(devA.st))
	devB.eng.Register(newHotAdapter(devB.st))

	base := modhot.HotSourceConfig{ID: "zhihu", Enabled: true, Sort: 1, IntervalS: 600}
	if _, err := devA.st.HotStore().UpsertHotSource(base); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	a, b := base, base
	a.IntervalS = 1800
	b.Sort = 7
	if _, err := devA.st.HotStore().UpsertHotSource(a); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.HotStore().UpsertHotSource(b); err != nil {
		t.Fatal(err)
	}
	// Device state in cache.db stays on the device.
	_ = devA.st.HotStore().RecordHotFetchError("zhihu", 1700000000, "HTTP 401")
	_ = devA.st.HotStore().SaveHotMerges(map[string]string{"i1": "g"})
	for range 2 {
		_, _ = devA.eng.RunSync(ctx, nil)
		_, _ = devB.eng.RunSync(ctx, nil)
	}
	for name, st := range map[string]*store.Store{"A": devA.st, "B": devB.st} {
		got, err := st.HotStore().GetHotSource("zhihu")
		if err != nil || got.IntervalS != 1800 || got.Sort != 7 {
			t.Fatalf("%s lost an offline edit: %+v %v", name, got, err)
		}
	}
	if states, _ := devB.st.HotStore().ListHotSourceStates(); len(states) != 0 {
		t.Fatalf("source state synced: %v", states)
	}
	if merges, _ := devB.st.HotStore().ListHotMerges(); len(merges) != 0 {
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
