package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"dashbord/internal/store"
)

func TestSpeakOpenAICompatible(t *testing.T) {
	st := openStore(t)
	svc := New(st)
	if _, err := svc.Speak(context.Background(), SpeechRequest{Text: "你好"}); !errors.Is(err, ErrTTSNotConfigured) {
		t.Fatalf("want not configured, got %v", err)
	}
	calls := 0
	var got map[string]any
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/audio/speech" {
			http.NotFound(w, r)
			return
		}
		auth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("ID3fake-mp3"))
	}))
	defer srv.Close()
	// No TTS key: the model's key is reused; model and voice get defaults.
	if _, err := st.SaveAISettings(store.AISettings{Provider: "anthropic", Model: "claude-opus-5-5", APIKey: "sk-main", TTSBaseURL: srv.URL + "/v1/"}, false); err != nil {
		t.Fatal(err)
	}
	cfg, _ := st.GetAISettings()
	if cfg.TTSModel != "gpt-4o-mini-tts" || cfg.TTSVoice != "coral" || !cfg.TTSConfigured() {
		t.Fatalf("defaults: %+v", cfg)
	}
	b, err := svc.Speak(context.Background(), SpeechRequest{Text: "  第一句。第二句？ "})
	if err != nil || string(b) != "ID3fake-mp3" {
		t.Fatalf("speak: %q %v", b, err)
	}
	if auth != "Bearer sk-main" || got["input"] != "第一句。第二句？" || got["voice"] != "coral" || got["response_format"] != "mp3" {
		t.Fatalf("request: auth=%q body=%v", auth, got)
	}
	if s, _ := got["instructions"].(string); s == "" {
		t.Fatal("gpt-4o voices should get the natural-reading instructions")
	}
	// Same text again comes from the clip cache.
	if _, err := svc.Speak(context.Background(), SpeechRequest{Text: "第一句。第二句？"}); err != nil || calls != 1 {
		t.Fatalf("cache: calls=%d err=%v", calls, err)
	}
	// A local server with its own model: no instructions unless set, own key wins.
	if _, err := st.SaveAISettings(store.AISettings{Provider: "anthropic", Model: "claude-opus-5-5", TTSBaseURL: srv.URL + "/v1", TTSModel: "kokoro", TTSVoice: "zf_xiaobei", TTSAPIKey: "tts-k"}, false); err != nil {
		t.Fatal(err)
	}
	got = nil
	if _, err := svc.Speak(context.Background(), SpeechRequest{Text: "另一句"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["instructions"]; ok || got["model"] != "kokoro" || auth != "Bearer tts-k" {
		t.Fatalf("local: auth=%q body=%v", auth, got)
	}
	// The settings response never carries the key.
	cfg, _ = st.GetAISettings()
	if !cfg.HasTTSKey || cfg.TTSAPIKey != "tts-k" {
		t.Fatalf("key kept: %+v", cfg)
	}
	if _, err := st.SaveAISettings(store.AISettings{Provider: "anthropic", Model: "claude-opus-5-5", TTSBaseURL: "ftp://x"}, false); err == nil {
		t.Fatal("bad scheme accepted")
	}
}
