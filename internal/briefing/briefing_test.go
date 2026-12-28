package briefing

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"

	"dashbord/internal/store"
)

func TestMorningBriefingGenerateCacheAndPrefs(t *testing.T) {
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

	// Seed an active warning and a todo so sections are populated.
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = st.DB().Exec(`INSERT INTO warnings (id, text, detail, level, status, scenes, source_kind, source_note_id, created_at, updated_at)
		VALUES ('w1', '先收敛主线再开新坑', '', 'high', 'active', '[]', '', '', ?, ?)`, now, now)
	_, _ = st.DB().Exec(`INSERT INTO schedule_todos (id, list_id, title, done, created_at, updated_at)
		VALUES ('t1', '', '完成 P1 收尾', 0, ?, ?)`, now, now)

	mod := New(st, nil, nil, nil, nil, dir)
	b1, err := mod.Generate(context.Background(), "2026-12-28", false)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if b1.DateKey != "2026-12-28" || !strings.Contains(b1.Script, "2026-12-28") {
		t.Fatalf("unexpected briefing: %+v", b1)
	}
	if len([]rune(b1.Script)) > 1400 {
		t.Fatalf("script exceeded 1400 rune TTS cap: %d", len([]rune(b1.Script)))
	}
	if len(b1.Sections) < 2 {
		t.Fatalf("expected >= 2 sections (schedule + warnings), got %+v", b1.Sections)
	}

	// Second call without force returns cached entry with identical timestamp.
	b2, err := mod.Generate(context.Background(), "2026-12-28", false)
	if err != nil {
		t.Fatalf("cached Generate: %v", err)
	}
	if !b2.GeneratedAt.Equal(b1.GeneratedAt) {
		t.Fatalf("expected cache hit, got %v vs %v", b2.GeneratedAt, b1.GeneratedAt)
	}

	// Prefs normalization deduplicates and sorts sections.
	if err := st.SaveBriefingPrefs(store.BriefingPrefs{Sections: []string{"hot", "schedule", "hot"}, Voice: "alloy"}); err != nil {
		t.Fatal(err)
	}
	p, err := st.GetBriefingPrefs()
	if err != nil || len(p.Sections) != 2 || p.Sections[0] != "hot" || p.Voice != "alloy" {
		t.Fatalf("unexpected briefing prefs: %+v (err=%v)", p, err)
	}
}
