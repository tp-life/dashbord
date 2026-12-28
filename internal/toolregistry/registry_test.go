package toolregistry

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"

	"dashbord/internal/store"
	"dashbord/modules/notes"
	notescontract "dashbord/modules/notes/contract"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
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
	return st
}

func TestToolRegistrySchemaAndPermissionMatrix(t *testing.T) {
	st := openTestStore(t)
	b := broker.New(func(string) bool { return true }, func() bool { return false }, nil)
	nm := notes.NewWithStore(st.NotesStore(), filepath.Join(t.TempDir(), "notes-assets"))
	nm.RegisterCapabilities(b)

	reg := New(st, b, func(string) bool { return true })
	RegisterFlagshipTools(reg, st, b)

	// 1. All registered tools have MCP-safe names, valid JSON schemas, and only read/write risk.
	all := reg.ListAll()
	if len(all) < 20 {
		t.Fatalf("expected curated tool catalog >= 20 tools, got %d", len(all))
	}
	for _, spec := range all {
		if !validToolNameRe.MatchString(spec.Name) {
			t.Fatalf("invalid tool name %q", spec.Name)
		}
		var sc map[string]any
		if err := json.Unmarshal(spec.InputSchema, &sc); err != nil {
			t.Fatalf("invalid JSON schema for %q: %v", spec.Name, err)
		}
		if spec.Risk != RiskRead && spec.Risk != RiskWrite {
			t.Fatalf("unexpected risk %q for %q", spec.Risk, spec.Name)
		}
	}

	// 2. Scope matrix: read-only token cannot execute write tool; module-scoped token cannot cross modules.
	readOnly := CallContext{Channel: "mcp", TokenHint: "dbt_ro", Scopes: []string{"mcp:read"}}
	if _, err := reg.Execute(context.Background(), readOnly, "notes_create", json.RawMessage(`{"title":"x"}`)); err == nil {
		t.Fatalf("expected permission error when calling write tool with mcp:read")
	} else {
		var ce *CodedError
		if !errors.As(err, &ce) || ce.Code != ErrCodePermission {
			t.Fatalf("expected ERR_PERMISSION_DENIED, got %v", err)
		}
	}

	notesOnly := CallContext{Channel: "mcp", TokenHint: "dbt_n", Scopes: []string{"mcp:notes:read"}}
	if _, err := reg.Execute(context.Background(), notesOnly, "projects_list", json.RawMessage(`{}`)); err == nil {
		t.Fatalf("expected permission error when calling projects_list with mcp:notes:read")
	}

	// 3. Privacy guardrail: locked & ai_exclude notes are refused by notes_read.
	plainNote, err := notescontract.CreateV1.Invoke(context.Background(), b, "test", notescontract.CreateReq{
		Title:    "Public Note",
		Markdown: "Hello MCP",
	})
	if err != nil {
		t.Fatalf("create note: %v", err)
	}
	res, err := reg.Execute(context.Background(), readOnly, "notes_read", json.RawMessage(`{"id":"`+plainNote.ID+`"}`))
	if err != nil {
		t.Fatalf("notes_read public note: %v", err)
	}
	mdRes, ok := res.(notescontract.MarkdownRes)
	if !ok || strings.TrimSpace(mdRes.Content) != "Hello MCP" {
		t.Fatalf("unexpected notes_read result: %+v", res)
	}

	// Mark note as ai_exclude and verify refusal.
	if _, err := st.DB().Exec(`UPDATE notes_pages SET ai_exclude = 1 WHERE id = ?`, plainNote.ID); err != nil {
		t.Fatalf("mark ai_exclude: %v", err)
	}
	if _, err := reg.Execute(context.Background(), readOnly, "notes_read", json.RawMessage(`{"id":"`+plainNote.ID+`"}`)); err == nil {
		t.Fatalf("expected ERR_NOTE_AI_EXCLUDED")
	} else {
		var ce *CodedError
		if !errors.As(err, &ce) || ce.Code != ErrCodeNoteAIExcluded {
			t.Fatalf("expected ERR_NOTE_AI_EXCLUDED, got %v", err)
		}
	}

	// 4. Audit logs recorded in cache.db.
	logs, err := st.ListMCPAudit(20)
	if err != nil || len(logs) < 4 {
		t.Fatalf("expected >= 4 audit log entries, got %d (err=%v)", len(logs), err)
	}
}
