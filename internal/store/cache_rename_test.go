package store_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/crypto"
	_ "modernc.org/sqlite"

	"dashbord/internal/store"
)

// An older cache.db keeps its rows when its flagship-only table names become the modules' names.
func TestCacheTablesRenamedKeepRows(t *testing.T) {
	dir := t.TempDir()
	old, err := sql.Open("sqlite", filepath.Join(dir, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`
CREATE TABLE devtools_github_cache (cache_key TEXT PRIMARY KEY, payload_json TEXT NOT NULL, last_modified TEXT NOT NULL DEFAULT '', etag TEXT NOT NULL DEFAULT '', poll_interval INTEGER NOT NULL DEFAULT 600, fetched_at INTEGER NOT NULL);
INSERT INTO devtools_github_cache (cache_key, payload_json, fetched_at) VALUES ('k', '{}', 1);
CREATE TABLE video_ai_summaries (cache_key TEXT PRIMARY KEY, summary_json TEXT NOT NULL, model TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
INSERT INTO video_ai_summaries (cache_key, summary_json, created_at) VALUES ('v', '{"s":1}', 1);
`); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()

	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	cache := wb.CacheDB()
	var payload, summary string
	if err := cache.QueryRow(`SELECT payload_json FROM github_cache WHERE cache_key = 'k'`).Scan(&payload); err != nil {
		t.Fatalf("github_cache row: %v", err)
	}
	if err := cache.QueryRow(`SELECT summary_json FROM rss_video_ai_summaries WHERE cache_key = 'v'`).Scan(&summary); err != nil || summary != `{"s":1}` {
		t.Fatalf("rss_video_ai_summaries row: %q %v", summary, err)
	}
	for _, gone := range []string{"devtools_github_cache", "video_subtitles", "video_ai_summaries", "video_subtitle_translations"} {
		var n int
		_ = cache.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, gone).Scan(&n)
		if n != 0 {
			t.Fatalf("old cache table %s still exists", gone)
		}
	}
}
