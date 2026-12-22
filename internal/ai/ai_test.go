package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/crypto"
	"dashbord/internal/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestSettingsKeepKey(t *testing.T) {
	st := openStore(t)
	s := New(st)
	if s.Configured() {
		t.Fatal("unconfigured by default")
	}
	if _, err := s.Stream(context.Background(), Request{Messages: []Message{{Role: "user", Content: "hi"}}}, func(string) {}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("want ErrNotConfigured, got %v", err)
	}
	if _, err := st.SaveAISettings(store.AISettings{Provider: "openai", Model: "m", APIKey: "k"}, false); err == nil {
		t.Fatal("openai needs a base URL")
	}
	if _, err := st.SaveAISettings(store.AISettings{Provider: "anthropic", Model: "claude-opus-5-5", APIKey: "sk-1"}, false); err != nil {
		t.Fatal(err)
	}
	// An empty key keeps the saved one.
	cfg, err := st.SaveAISettings(store.AISettings{Provider: "anthropic", Model: "claude-sonnet-5-5"}, false)
	if err != nil || !cfg.HasKey {
		t.Fatalf("%v %+v", err, cfg)
	}
	got, _ := st.GetAISettings()
	if got.APIKey != "sk-1" || got.Model != "claude-sonnet-5-5" || got.Effort != "medium" {
		t.Fatalf("%+v", got)
	}
	cfg, _ = st.SaveAISettings(store.AISettings{Provider: "anthropic", Model: "x"}, true)
	if cfg.HasKey {
		t.Fatal("clear key")
	}
}

func TestOpenAIStream(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "bad", 400)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, p := range []string{"你", "好"} {
			fmt.Fprintf(w, "data: {\"model\":\"deepseek-x\",\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", p)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	st := openStore(t)
	if _, err := st.SaveAISettings(store.AISettings{Provider: "openai", BaseURL: srv.URL + "/v1/", Model: "deepseek-chat", APIKey: "k"}, false); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	res, err := New(st).Stream(context.Background(), Request{System: "sys", Messages: []Message{{Role: "user", Content: "q"}, {Role: "assistant", Content: "a"}, {Role: "user", Content: "q2"}}}, func(s string) { got.WriteString(s) })
	if err != nil || got.String() != "你好" || res.Text != "你好" || res.Model != "deepseek-x" {
		t.Fatalf("%v %q %+v", err, got.String(), res)
	}
	msgs := body["messages"].([]any)
	if len(msgs) != 4 || msgs[0].(map[string]any)["role"] != "system" || body["stream"] != true {
		t.Fatalf("request body: %+v", body)
	}
	// Passing nil onDelta must not panic and still return the aggregated text.
	resNil, err := New(st).Stream(context.Background(), Request{Messages: []Message{{Role: "user", Content: "q"}}}, nil)
	if err != nil || resNil.Text != "你好" || resNil.Model != "deepseek-x" {
		t.Fatalf("nil onDelta: %v %+v", err, resNil)
	}
}

func TestAnthropicStream(t *testing.T) {
	var body map[string]any
	var beta string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("X-Api-Key")
		if key == "" {
			key = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		}
		if !strings.HasSuffix(r.URL.Path, "/v1/messages") || key != "sk-test" {
			http.Error(w, `{"type":"error","error":{"type":"authentication_error","message":"bad"}}`, 401)
			return
		}
		beta = r.Header.Get("Anthropic-Beta")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		events := []string{
			`{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":0}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"连接"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"正常"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
			`{"type":"message_stop"}`,
		}
		for _, e := range events {
			var typ struct{ Type string }
			_ = json.Unmarshal([]byte(e), &typ)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", typ.Type, e)
		}
	}))
	defer srv.Close()
	st := openStore(t)
	if _, err := st.SaveAISettings(store.AISettings{Provider: "anthropic", BaseURL: srv.URL, Model: "claude-opus-5-5", APIKey: "sk-test", Effort: "low"}, false); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	res, err := New(st).Stream(context.Background(), Request{System: "sys", Messages: []Message{{Role: "user", Content: "q"}}}, func(s string) { got.WriteString(s) })
	if err != nil || got.String() != "连接正常" || res.Model != "claude-opus-5-5" {
		t.Fatalf("%v %q %+v", err, got.String(), res)
	}
	oc, _ := body["output_config"].(map[string]any)
	if body["model"] != "claude-opus-5-5" || oc["effort"] != "low" || body["stream"] != true || body["thinking"] != nil {
		t.Fatalf("request body: %+v", body)
	}
	// A custom base URL (proxy) does not get the server-side fallback beta.
	if strings.Contains(beta, "fallback") || body["fallbacks"] != nil {
		t.Fatalf("fallbacks sent to a custom endpoint: %q %+v", beta, body["fallbacks"])
	}
	// Passing nil onDelta must not panic and still return the aggregated text.
	resNil, err := New(st).Stream(context.Background(), Request{Messages: []Message{{Role: "user", Content: "q"}}}, nil)
	if err != nil || resNil.Text != "连接正常" || resNil.Model != "claude-opus-5-5" {
		t.Fatalf("nil onDelta: %v %+v", err, resNil)
	}

	// Errors are reported in Chinese.
	_, _ = st.SaveAISettings(store.AISettings{Provider: "anthropic", BaseURL: srv.URL, Model: "claude-opus-5-5", APIKey: "wrong"}, false)
	if _, err := New(st).Stream(context.Background(), Request{Messages: []Message{{Role: "user", Content: "q"}}}, func(string) {}); err == nil || !strings.Contains(err.Error(), "API Key") {
		t.Fatalf("auth error: %v", err)
	}
}

func TestViaProxyUsesProxyResolver(t *testing.T) {
	st := openStore(t)
	var proxied bool
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied = true
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer proxySrv.Close()

	if _, err := st.SaveAISettings(store.AISettings{
		Provider: "openai",
		BaseURL:  "http://example.invalid/v1",
		Model:    "m1",
		APIKey:   "k",
		ViaProxy: true,
	}, false); err != nil {
		t.Fatal(err)
	}
	svc := New(st)
	// Missing ProxyResolver should fail with a clear Chinese error.
	if _, err := svc.Stream(context.Background(), Request{Messages: []Message{{Role: "user", Content: "hi"}}}, func(string) {}); err == nil || !strings.Contains(err.Error(), "proxyd") {
		t.Fatalf("expected proxyd error when resolver is nil, got: %v", err)
	}
	// With ProxyResolver configured, requests route through proxySrv.
	svc.ProxyResolver = func(context.Context) (string, error) {
		return strings.TrimPrefix(proxySrv.URL, "http://"), nil
	}
	var out strings.Builder
	res, err := svc.Stream(context.Background(), Request{Messages: []Message{{Role: "user", Content: "hi"}}}, func(s string) { out.WriteString(s) })
	if err != nil {
		t.Fatalf("stream via proxy failed: %v", err)
	}
	if !proxied || out.String() != "ok" || res.Model != "m1" {
		t.Fatalf("unexpected proxy result: proxied=%v out=%q res=%+v", proxied, out.String(), res)
	}
}
