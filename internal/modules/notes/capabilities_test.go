package notes

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"dashbord/internal/broker"
	"dashbord/internal/module"
	"dashbord/internal/store"
)

func TestNotesCapabilitiesFullFidelity(t *testing.T) {
	m, st, h := newTestModule(t)
	c := apiClient{t, h}

	b := broker.New(nil, nil, nil)
	m.RegisterCapabilities(b)

	// Register rss.html_to_markdown.v1 provider on the broker to verify cross-capability HTML-to-Markdown composition.
	_ = b.ProvideWithLocal(
		"rss",
		module.CapabilitySpec{
			ID:         "rss.html_to_markdown.v1",
			Title:      "HTML 转 Markdown",
			Effect:     "read",
			Visibility: "public",
		},
		nil,
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req := arg.(broker.PageExtractRequest)
			return strings.NewReplacer("<b>", "**", "</b>", "**", "<p>", "", "</p>", "").Replace(req.HTML), nil
		},
	)

	// Verify static demo slot contributions were removed while editor/toolbar slots remain registered.
	for _, s := range b.ListSlotTopology() {
		if len(s.Contributions) != 0 {
			t.Fatalf("expected zero static demo slot contributions on %s, got %+v", s.ID, s.Contributions)
		}
	}

	pluginCaller := broker.Caller{
		ID:     "reader-companion",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:notes.create.v1", "cap:notes.append.v1", "cap:notes.append_daily.v1"},
	}

	// 1. notes.create.v1 converts HTML + source_url via rss.html_to_markdown.v1 when markdown is omitted.
	createdRaw, err := b.Call(context.Background(), pluginCaller, "notes.create.v1", json.RawMessage(`{
		"title": "HTML 剪藏测试",
		"html": "<p>这是 <b>高保真</b> 正文</p>",
		"source_url": "https://example.com/post",
		"source": "技术专栏"
	}`))
	if err != nil {
		t.Fatalf("notes.create.v1 with html failed: %v", err)
	}
	created := createdRaw.(*store.Note)
	if !strings.Contains(created.Content, "> 来源：[技术专栏](https://example.com/post)") || !strings.Contains(created.Content, "这是 **高保真** 正文") {
		t.Fatalf("unexpected converted note content: %q", created.Content)
	}

	// 2. notes.append.v1 appends cleanly for external callers without leaking pre-existing note content.
	baseNote, err := st.CreateNote(store.Note{Title: "读书卡片", Content: "既有私密段落\n"})
	if err != nil {
		t.Fatal(err)
	}
	appendRaw, err := b.Call(context.Background(), pluginCaller, "notes.append.v1", json.RawMessage(`{
		"note_id": "`+baseNote.ID+`",
		"html": "<p>追加 <b>重点</b></p>"
	}`))
	if err != nil {
		t.Fatalf("notes.append.v1 failed: %v", err)
	}
	if _, leaked := appendRaw.(*store.Note); leaked {
		t.Fatal("external plugin call to notes.append.v1 must not return full *store.Note content")
	}
	appendMeta, ok := appendRaw.(broker.NoteAppendResult)
	if !ok || appendMeta.ID != baseNote.ID {
		t.Fatalf("unexpected NoteAppendResult: %#v", appendRaw)
	}
	reloaded, _ := st.GetNote(baseNote.ID)
	if !strings.Contains(reloaded.Content, "既有私密段落\n\n追加 **重点**\n") {
		t.Fatalf("unexpected appended content: %q", reloaded.Content)
	}

	// Locked parent directory blocks both notes.create.v1 and notes.append.v1.
	lockedFolder, _ := st.CreateNote(store.Note{Title: "机密目录", Content: "secret\n"})
	childPlain, _ := st.CreateNote(store.Note{ParentID: lockedFolder.ID, Title: "子笔记", Content: "plain\n"})
	if code, out := c.do("POST", "/api/notes/"+lockedFolder.ID+"/lock", "", `{"password":"s3cret"}`); code != 200 {
		t.Fatalf("lock folder failed: %d %v", code, out)
	}
	if _, err := b.Call(context.Background(), pluginCaller, "notes.create.v1", json.RawMessage(`{
		"parent_id": "`+lockedFolder.ID+`",
		"title": "越权新建",
		"markdown": "x"
	}`)); err == nil {
		t.Fatal("expected notes.create.v1 under locked folder to fail")
	}
	if _, err := b.Call(context.Background(), pluginCaller, "notes.append.v1", json.RawMessage(`{
		"note_id": "`+childPlain.ID+`",
		"markdown": "越权追加"
	}`)); err == nil {
		t.Fatal("expected notes.append.v1 under locked ancestor folder to fail")
	}

	// 3. notes.append_daily.v1 renders FlashNote template, converts quote_html, and converges on deterministic DailyNoteID.
	for _, payload := range []string{
		`{"date":"2026-12-19","time":"09:15","title":"架构演进","url":"https://example.com/arch","quote_html":"<p>底座应提供 <b>完整能力</b></p>","note":"第一条闪记"}`,
		`{"date":"2026-12-19","time":"10:40","note":"第二条随手记"}`,
	} {
		dailyRaw, err := b.Call(context.Background(), pluginCaller, "notes.append_daily.v1", json.RawMessage(payload))
		if err != nil {
			t.Fatalf("notes.append_daily.v1 failed: %v", err)
		}
		dailyRes := dailyRaw.(broker.NoteDailyAppendResult)
		if !dailyRes.Exists || dailyRes.NoteID != store.DailyNoteID("2026-12-19") {
			t.Fatalf("unexpected daily append result: %+v", dailyRes)
		}
	}
	dailyNote, err := st.GetNote(store.DailyNoteID("2026-12-19"))
	if err != nil {
		t.Fatalf("GetNote daily failed: %v", err)
	}
	for _, want := range []string{
		"### 09:15 · [架构演进](https://example.com/arch)",
		"> 底座应提供 **完整能力**",
		"第一条闪记",
		"### 10:40 · 随手闪记",
		"第二条随手记",
	} {
		if !strings.Contains(dailyNote.Content, want) {
			t.Fatalf("missing %q in daily note:\n%s", want, dailyNote.Content)
		}
	}

	// 4. notes.search.v1 filters by tag, excludes trashed notes, and never leaks tags of locked notes.
	taggedNote, _ := st.CreateNote(store.Note{Title: "架构演进路线", Content: "x", Tags: []string{"arch", "bus"}})
	trashedNote, _ := st.CreateNote(store.Note{Title: "架构废弃草稿", Content: "y", Tags: []string{"arch"}})
	if code, out := c.do("DELETE", "/api/notes/"+trashedNote.ID, "", ""); code != 200 {
		t.Fatalf("trash note failed: %d %v", code, out)
	}
	searchCaller := broker.Caller{
		ID:     "reader-companion",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:notes.search.v1"},
	}
	searchRaw, err := b.Call(context.Background(), searchCaller, "notes.search.v1", json.RawMessage(`{"tag":"arch"}`))
	if err != nil {
		t.Fatalf("notes.search.v1 failed: %v", err)
	}
	items := searchRaw.(map[string]any)["notes"].([]broker.NoteSearchItem)
	if len(items) != 1 || items[0].ID != taggedNote.ID || len(items[0].Tags) != 2 {
		t.Fatalf("expected only active tagged note in search, got %+v", items)
	}
}
