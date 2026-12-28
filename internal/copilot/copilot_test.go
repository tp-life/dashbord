package copilot

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"

	"dashbord/internal/search"
	"dashbord/internal/store"
	"dashbord/internal/toolregistry"
)

func TestCitationValidationAndProposedActions(t *testing.T) {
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
	reg := toolregistry.New(st, b, func(string) bool { return true })
	toolregistry.RegisterFlagshipTools(reg, st, b)
	mod := New(st, nil, reg)

	verified := map[string]Citation{
		"notes:note:n1": {
			Entity: search.EntityRef{Module: "notes", Type: "note", ID: "n1"},
			Label:  "真实笔记",
			Link:   search.UiLink{Module: "notes", Ref: "n1"},
		},
	}

	raw := "请参考 [[entity:notes:note:n1|架构笔记]] 和 [[entity:notes:note:fake999|捏造笔记]]。"
	clean, cits := ExtractValidatedCitations(raw, verified)
	if len(cits) != 1 || cits[0].Entity.ID != "n1" {
		t.Fatalf("expected only verified citation n1, got %+v", cits)
	}
	if strings.Contains(clean, "[[entity:") || !strings.Contains(clean, "捏造笔记") {
		t.Fatalf("unexpected cleaned text: %q", clean)
	}

	// Only whitelisted write tools may appear in proposed_actions; read/unknown tools are stripped.
	withActions := "已整理待办。\n```copilot-actions\n[{\"tool\":\"schedule_create_todo\",\"title\":\"建待办\",\"args\":{\"title\":\"测试\"}},{\"tool\":\"notes_read\",\"title\":\"非法只读\",\"args\":{}}]\n```"
	clean2, acts := mod.ExtractProposedActions(withActions)
	if len(acts) != 1 || acts[0].Tool != "schedule_create_todo" || acts[0].Status != "pending" {
		t.Fatalf("unexpected proposed actions: %+v", acts)
	}
	if strings.Contains(clean2, "copilot-actions") {
		t.Fatalf("expected actions block stripped from content: %q", clean2)
	}
}
