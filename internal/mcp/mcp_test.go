package mcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"

	"dashbord/internal/search"
	"dashbord/internal/store"
	"dashbord/internal/toolregistry"
)

func TestMCPHTTPEndpointAuthAndToolsList(t *testing.T) {
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cip)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	b := broker.New(func(string) bool { return true }, func() bool { return false }, nil)
	sMod := search.New(search.DefaultProviders(nil, nil)...)
	sMod.RegisterCapabilities(b)
	reg := toolregistry.New(st, b, func(string) bool { return true })
	toolregistry.RegisterFlagshipTools(reg, st, b)

	mod := New(st, reg, st.Tokens(), nil, false, "test")
	r := chi.NewRouter()
	mod.Mount(r)

	_, plainTok, err := st.Tokens().Create("mcp-ro", []string{store.ScopeMCPRead})
	if err != nil {
		t.Fatalf("create token: %v", err)
	}

	// 1. Disabled by default -> 403.
	initReq := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(initReq))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+plainTok)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when mcp.enabled=false, got %d (%s)", w.Code, w.Body.String())
	}

	// 2. Enable locally -> tools/list returns read-only tools only (no write tools).
	if err := st.SaveMCPLocalSettings(store.MCPLocalSettings{Enabled: true}); err != nil {
		t.Fatalf("enable mcp: %v", err)
	}
	listReq := `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`
	req2 := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(listReq))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Accept", "application/json, text/event-stream")
	req2.Header.Set("Authorization", "Bearer "+plainTok)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 on tools/list, got %d (%s)", w2.Code, w2.Body.String())
	}
	body := w2.Body.String()
	if !strings.Contains(body, "workbench_search") {
		t.Fatalf("expected workbench_search in tools/list, got: %s", body)
	}
	if strings.Contains(body, "notes_create") {
		t.Fatalf("read-only token should not see write tool notes_create: %s", body)
	}

	// 3. Call workbench_search via JSON-RPC.
	callPayload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "workbench_search",
			"arguments": map[string]any{"query": "hello"},
		},
	})
	req3 := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(callPayload))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("Accept", "application/json, text/event-stream")
	req3.Header.Set("Authorization", "Bearer "+plainTok)
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, req3)
	if w3.Code != http.StatusOK || !strings.Contains(w3.Body.String(), `\"hits\"`) {
		t.Fatalf("expected workbench_search call result, got %d: %s", w3.Code, w3.Body.String())
	}
}
