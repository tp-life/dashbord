package notes

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dashbord/internal/crypto"
	"dashbord/internal/store"
)

func snap(v any) string {
	raw, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func TestPluginCardRenderingIsSafe(t *testing.T) {
	enc := snap(map[string]any{
		"card": map[string]any{
			"title": `<img src=x onerror=alert(1)>番茄`, "subtitle": "今日 4 个", "url": "javascript:alert(1)",
			"metrics":   []any{map[string]any{"label": "专注", "value": "100 分钟", "tone": "ok\" onclick=\"x"}},
			"sparkline": map[string]any{"points": []float64{1, 3, 2, 5}, "tone": "ok"},
		},
		"html": `<b>ok</b><script>alert(1)</script><a href="javascript:x">l</a>`,
	})
	md := "前文\n\n<div data-plugin-block=\"pomodoro-player:session\" data-ref=\"2026-12-04\" data-snapshot=\"" + enc + "\"></div>\n\n后文 <span data-plugin-chip=\"pomodoro-player:track\" data-ref=\"rain\">🎧 雨声</span>\n"
	out, err := RenderBody(md, PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"<script", "javascript:", `onclick="x"`, "<img src=x"} {
		if strings.Contains(out, bad) {
			t.Fatalf("unsafe output %q in:\n%s", bad, out)
		}
	}
	for _, want := range []string{"&lt;img src=x", `class="note-plugin-card"`, `<polyline`, `<b>ok</b>`, `data-plugin-chip="pomodoro-player:track"`, "100 分钟"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	exported := PluginRefsToMarkdown(md)
	if strings.Contains(exported, "data-snapshot") || strings.Contains(exported, "<span") || !strings.Contains(exported, "> **") || !strings.Contains(exported, "🎧 雨声") {
		t.Fatalf("markdown export:\n%s", exported)
	}
	// Oversized snapshots are ignored (rendered as a plain reference card).
	huge := strings.Repeat("A", maxPluginSnapshot+4)
	if DecodePluginSnapshot(huge) != nil {
		t.Fatal("oversized snapshot accepted")
	}
}

// Publishing a note with plugin references: the .html target gets the static card (no raw
// attributes, no live plugin), the .md target gets the readable quote summary without snapshots.
func TestPublishPluginReferences(t *testing.T) {
	dir := t.TempDir()
	cipher, _ := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	st, err := store.Open(filepath.Join(dir, "db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h, _ := st.CreateHost(store.HostInput{Name: "web", Host: "10.0.0.1", Port: 22, Username: "u", AuthType: "password", Password: "p"})
	files := map[string]string{}
	m := New(st, t.TempDir())
	m.dial = func(ctx context.Context, _ *store.Host) (remoteWriter, error) {
		return fakeWriter{mu: &sync.Mutex{}, files: files}, nil
	}
	enc := snap(map[string]any{"card": map[string]any{
		"title": "2026-12-04 专注记录", "subtitle": "完成 4 个番茄",
		"metrics":   []any{map[string]any{"label": "专注", "value": "100 分钟", "tone": "ok"}},
		"sparkline": map[string]any{"points": []float64{0, 25, 50, 25}},
	}})
	content := "今天的总结\n\n<div data-plugin-block=\"pomodoro-player:session\" data-ref=\"2026-12-04\" data-snapshot=\"" + enc + "\"></div>\n\n背景音 <span data-plugin-chip=\"pomodoro-player:track\" data-ref=\"rain\">🌧 雨声</span>\n"
	n, _ := st.CreateNote(store.Note{Title: "日报", Content: content})
	_, _ = st.AddNoteTarget(store.NotePublishTarget{NoteID: n.ID, HostID: h.ID, RemotePath: "/srv/www/day.html", Format: "html"})
	_, _ = st.AddNoteTarget(store.NotePublishTarget{NoteID: n.ID, HostID: h.ID, RemotePath: "~/notes/", Format: "md"})
	res, err := m.Publish(context.Background(), n.ID, nil)
	if err != nil || len(res) != 2 || !res[0].OK || !res[1].OK {
		t.Fatalf("publish: %v %+v", err, res)
	}
	page := files["/srv/www/day.html"]
	for _, want := range []string{`class="note-plugin-card"`, "2026-12-04 专注记录", "100 分钟", "<polyline", ".note-plugin-card", `data-plugin-chip="pomodoro-player:track"`, "🌧 雨声"} {
		if !strings.Contains(page, want) {
			t.Fatalf("html publish missing %q:\n%s", want, page)
		}
	}
	if strings.Contains(page, "data-snapshot") {
		t.Fatal("html publish leaked the raw snapshot attribute")
	}
	md := files["~/notes/日报.md"]
	if md == "" || strings.Contains(md, "data-snapshot") || strings.Contains(md, "<div") || strings.Contains(md, "<span") ||
		!strings.Contains(md, "> **2026-12-04 专注记录**") || !strings.Contains(md, "> 专注 100 分钟") || !strings.Contains(md, "背景音 🌧 雨声") {
		t.Fatalf("md publish:\n%s", md)
	}
}
