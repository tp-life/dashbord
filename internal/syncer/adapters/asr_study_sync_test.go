package adapters_test

import (
	"context"
	"testing"

	"dashbord/internal/store"
	modrss "github.com/tp-life/dashbord/modules/rss"
	"github.com/tp-life/workbench/syncer"
	"dashbord/internal/syncer/adapters"
)

// The speech-to-text endpoint travels with the AI settings; its key only with sync_credentials,
// and a device without it keeps its own key. The second sync is empty.
func TestPreferencesSync_ASRKeyGated(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModPreferences: true}
	devA := newPrefsTestDevice(t, be, "A", mods)
	devB := newPrefsTestDevice(t, be, "B", mods)

	if _, err := devB.st.SaveAISettings(store.AISettings{Provider: "openai", BaseURL: "https://b.example/v1", Model: "m",
		ASRBaseURL: "https://b.example/v1", ASRAPIKey: "asr_local_B"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.SaveAISettings(store.AISettings{Provider: "openai", BaseURL: "https://api.example/v1", Model: "deepseek-chat", APIKey: "sk_A",
		ASRBaseURL: "https://asr.example/v1", ASRModel: "whisper-large-v3", ASRAPIKey: "asr_A"}, false); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*testDevice{devA, devB} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := devB.st.GetAISettings()
	if b.ASRBaseURL != "https://asr.example/v1" || b.ASRModel != "whisper-large-v3" || b.ASRAPIKey != "asr_local_B" || b.APIKey != "" {
		t.Fatalf("creds off: %+v", b)
	}
	be.ResetStats()
	for _, d := range []*testDevice{devB, devA} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("second sync uploaded %d bytes", be.UploadedBytes)
	}

	for _, d := range []*testDevice{devA, devB} {
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = d.st.SaveSyncSettings(cfg)
	}
	if _, err := devA.st.SaveAISettings(store.AISettings{Provider: "openai", BaseURL: "https://api.example/v1", Model: "deepseek-chat",
		ASRBaseURL: "https://asr.example/v1", ASRModel: "whisper-large-v3"}, false); err != nil { // empty keys keep the saved ones
		t.Fatal(err)
	}
	for _, d := range []*testDevice{devA, devB} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	b, _ = devB.st.GetAISettings()
	if b.ASRAPIKey != "asr_A" || b.APIKey != "sk_A" || !b.ASRConfigured() {
		t.Fatalf("creds on: %+v", b)
	}
	be.ResetStats()
	for _, d := range []*testDevice{devB, devA} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("second sync (creds on) uploaded %d bytes", be.UploadedBytes)
	}
}

// Two devices adding the same audio link offline converge on one study entry (deterministic GUID).
func TestRSSSync_StudyMediaConverges(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModRSS: true}
	devA := newTestDevice(t, be, "A", mods)
	devB := newTestDevice(t, be, "B", mods)
	devA.eng.Register(newRSSAdapter(devA.st))
	devB.eng.Register(newRSSAdapter(devB.st))

	sm := modrss.StudyMedia{Platform: "audio", MediaID: "0123abcd", URL: "https://pod.example/ep.mp3", Title: "第一期", MediaKind: "audio", Audio: "https://pod.example/ep.mp3"}
	a, err := devA.st.RSSStore().UpsertStudyMedia(sm)
	if err != nil {
		t.Fatal(err)
	}
	b, err := devB.st.RSSStore().UpsertStudyMedia(sm)
	if err != nil {
		t.Fatal(err)
	}
	if a.GUID != b.GUID {
		t.Fatalf("guids differ: %s %s", a.GUID, b.GUID)
	}
	for _, d := range []*testDevice{devA, devB, devA} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	for name, d := range map[string]*testDevice{"A": devA, "B": devB} {
		feed, _ := d.st.RSSStore().EnsureVideoInboxFeed()
		list, err := d.st.RSSStore().ListRSSArticles(modrss.RSSFilter{FeedID: feed.ID})
		if err != nil || len(list) != 1 {
			t.Fatalf("%s has %d entries (%v)", name, len(list), err)
		}
		if got := list[0]; got.MediaKind != "audio" || got.Audio != sm.Audio || got.VideoID != "audio:0123abcd" {
			t.Fatalf("entry on %s: %+v", name, got)
		}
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

// Generic-site entries (platform=web) added offline on both devices converge too.
func TestRSSSync_WebMediaConverges(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModRSS: true}
	devA := newTestDevice(t, be, "A", mods)
	devB := newTestDevice(t, be, "B", mods)
	devA.eng.Register(newRSSAdapter(devA.st))
	devB.eng.Register(newRSSAdapter(devB.st))

	sm := modrss.StudyMedia{Platform: "web", MediaID: "vimeo:123", URL: "https://vimeo.com/123", Title: "Talk", Author: "Ann", DurationS: 95, MediaKind: "video"}
	if _, err := devA.st.RSSStore().UpsertStudyMedia(sm); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.RSSStore().UpsertStudyMedia(sm); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*testDevice{devA, devB, devA} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	for name, d := range map[string]*testDevice{"A": devA, "B": devB} {
		feed, _ := d.st.RSSStore().EnsureVideoInboxFeed()
		list, err := d.st.RSSStore().ListRSSArticles(modrss.RSSFilter{FeedID: feed.ID})
		if err != nil || len(list) != 1 {
			t.Fatalf("%s has %d entries (%v)", name, len(list), err)
		}
		if got := list[0]; got.VideoID != "web:vimeo:123" || got.MediaKind != "video" || got.DurationS != 95 || got.GUID != modrss.VideoGUID("web", "vimeo:123") {
			t.Fatalf("entry on %s: %+v", name, got)
		}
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

// The 听书 voice endpoint travels with the AI settings like ASR: its key only with
// sync_credentials; a device without it keeps its own key; the second sync is empty; a
// snapshot restore brings the endpoint back.
func TestPreferencesSync_TTSKeyGated(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModPreferences: true}
	devA := newPrefsTestDevice(t, be, "A", mods)
	devB := newPrefsTestDevice(t, be, "B", mods)

	if _, err := devB.st.SaveAISettings(store.AISettings{Provider: "anthropic", Model: "claude-opus-5-5",
		TTSBaseURL: "http://127.0.0.1:8880/v1", TTSAPIKey: "tts_local_B"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.SaveAISettings(store.AISettings{Provider: "anthropic", Model: "claude-opus-5-5", APIKey: "sk_A",
		TTSBaseURL: "https://tts.example/v1", TTSModel: "gpt-4o-mini-tts", TTSVoice: "sage", TTSInstructions: "像朋友一样读", TTSAPIKey: "tts_A"}, false); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*testDevice{devA, devB} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := devB.st.GetAISettings()
	if b.TTSBaseURL != "https://tts.example/v1" || b.TTSVoice != "sage" || b.TTSInstructions != "像朋友一样读" || b.TTSAPIKey != "tts_local_B" {
		t.Fatalf("creds off: %+v", b)
	}
	be.ResetStats()
	for _, d := range []*testDevice{devB, devA} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("second sync uploaded %d bytes", be.UploadedBytes)
	}

	for _, d := range []*testDevice{devA, devB} {
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = d.st.SaveSyncSettings(cfg)
	}
	if _, err := devA.st.SaveAISettings(store.AISettings{Provider: "anthropic", Model: "claude-opus-5-5",
		TTSBaseURL: "https://tts.example/v1", TTSModel: "gpt-4o-mini-tts", TTSVoice: "coral"}, false); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*testDevice{devA, devB} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	b, _ = devB.st.GetAISettings()
	if b.TTSAPIKey != "tts_A" || b.TTSVoice != "coral" || !b.TTSConfigured() {
		t.Fatalf("creds on: %+v", b)
	}

	// Snapshot restore round trip.
	recs, err := adapters.NewPreferencesAdapter(devA.st).ExportAll(ctx, syncer.ExportOpts{IncludeCredentials: true})
	if err != nil {
		t.Fatal(err)
	}
	devC := newPrefsTestDevice(t, syncer.NewMemoryBackend(), "C", mods)
	if _, err := adapters.NewPreferencesAdapter(devC.st).RestoreSnapshot(ctx, recs, syncer.ApplyOpts{IncludeCredentials: true}); err != nil {
		t.Fatal(err)
	}
	c, _ := devC.st.GetAISettings()
	if c.TTSBaseURL != "https://tts.example/v1" || c.TTSVoice != "coral" || c.TTSAPIKey != "tts_A" {
		t.Fatalf("restore: %+v", c)
	}
}
