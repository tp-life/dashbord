package adapters_test

import (
	"context"
	"testing"

	"dashbord/internal/store"
	modrss "github.com/tp-life/dashbord/modules/rss"
	"github.com/tp-life/workbench/syncer"
)

// Subtitle display preferences travel with the rss settings; subtitle and translation caches stay
// on the device; the second sync is empty.
func TestRSSSync_SubtitlePrefsNotCaches(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModRSS: true}
	devA := newTestDevice(t, be, "A", mods)
	devB := newTestDevice(t, be, "B", mods)
	devA.eng.Register(newRSSAdapter(devA.st))
	devB.eng.Register(newRSSAdapter(devB.st))

	cfg, _ := devA.st.RSSStore().GetRSSSettings()
	cfg.SubtitleView, cfg.SubtitleTarget = "bilingual", "ja"
	if _, err := devA.st.RSSStore().SaveRSSSettings(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.RSSStore().UpsertPastedVideo("bilibili", "BV1xx411c7mD", "https://www.bilibili.com/video/BV1xx411c7mD/", "T", "U", "", 0); err != nil {
		t.Fatal(err)
	}
	_ = devA.st.RSSStore().SaveVideoSubtitleCache(modrss.VideoSubtitleCache{VideoKey: "bilibili:BV1xx411c7mD", Lang: "zh", SegmentsGz: []byte("x"), Status: "ok"})
	_ = devA.st.RSSStore().SaveVideoSubtitleTranslation(modrss.VideoSubtitleTranslation{VideoKey: "bilibili:BV1xx411c7mD", TargetLang: "ja", SourceHash: "h", Texts: map[int]string{0: "x"}})

	for _, d := range []*testDevice{devA, devB, devA} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := devB.st.RSSStore().GetRSSSettings()
	if got.SubtitleView != "bilingual" || got.SubtitleTarget != "ja" {
		t.Fatalf("prefs on B: %+v", got)
	}
	if _, err := devB.st.RSSStore().GetVideoSubtitleCache("bilibili:BV1xx411c7mD"); err == nil {
		t.Fatal("subtitle cache synced")
	}
	if _, err := devB.st.RSSStore().GetVideoSubtitleTranslation("bilibili:BV1xx411c7mD", "ja"); err == nil {
		t.Fatal("translation synced")
	}
	for _, d := range []*testDevice{devA, devB} {
		rep, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if s, ok := rep.Modules[store.SyncModRSS]; ok && (s.Pushed != 0 || s.Pulled != 0) {
			t.Fatalf("second sync not empty: %+v", s)
		}
	}
}
