package store_test

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"dashbord/internal/store"
	"github.com/tp-life/workbench/crypto"
)

func TestMigrateScheduleV25PreservesLegacyData(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy_v24.db")
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}

	// Simulate an existing v24 database with legacy unprefixed table names and rows.
	raw, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = raw.Exec(`
		CREATE TABLE todo_lists (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, color TEXT NOT NULL DEFAULT '',
			icon TEXT NOT NULL DEFAULT '', sort_order INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL
		);
		INSERT INTO todo_lists VALUES ('list-1', '工作清单', '#2563eb', '', 1, ?, ?);

		CREATE TABLE goals (
			id TEXT PRIMARY KEY, parent_id TEXT NOT NULL DEFAULT '', title TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '', horizon TEXT NOT NULL DEFAULT 'short',
			status TEXT NOT NULL DEFAULT 'active', priority INTEGER NOT NULL DEFAULT 2,
			target_date DATETIME, progress_mode TEXT NOT NULL DEFAULT 'auto',
			manual_progress INTEGER NOT NULL DEFAULT 0, color TEXT NOT NULL DEFAULT '',
			project_id TEXT NOT NULL DEFAULT '', note_id TEXT NOT NULL DEFAULT '',
			sort_order INTEGER NOT NULL DEFAULT 0, completed_at DATETIME,
			created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL
		);
		CREATE INDEX idx_goals_parent ON goals(parent_id);
		CREATE INDEX idx_goals_status ON goals(status);
		INSERT INTO goals(id, title, created_at, updated_at) VALUES ('goal-1', '架构升级', ?, ?);

		CREATE TABLE daily_plans (
			id TEXT PRIMARY KEY, plan_date TEXT NOT NULL UNIQUE, status TEXT NOT NULL DEFAULT 'draft',
			summary TEXT NOT NULL DEFAULT '', focus_note TEXT NOT NULL DEFAULT '',
			items_json TEXT NOT NULL DEFAULT '[]', goal_suggestions_json TEXT NOT NULL DEFAULT '[]',
			sources_used_json TEXT NOT NULL DEFAULT '[]', model TEXT NOT NULL DEFAULT '',
			generated_at DATETIME NOT NULL, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL
		);
		CREATE INDEX idx_daily_plans_date ON daily_plans(plan_date DESC);
		INSERT INTO daily_plans(id, plan_date, status, summary, generated_at, created_at, updated_at)
		VALUES ('plan-1', '2026-06-01', 'active', '聚焦发布', ?, ?, ?);

		CREATE TABLE ai_note_digests (
			note_id TEXT PRIMARY KEY, content_hash TEXT NOT NULL, summary TEXT NOT NULL DEFAULT '',
			themes_json TEXT NOT NULL DEFAULT '[]', goal_hints_json TEXT NOT NULL DEFAULT '[]',
			daily_signals_json TEXT NOT NULL DEFAULT '[]', source_locked INTEGER NOT NULL DEFAULT 0,
			note_updated_at DATETIME NOT NULL, digested_at DATETIME NOT NULL, updated_at DATETIME NOT NULL
		);
		CREATE INDEX idx_note_digests_updated ON ai_note_digests(note_updated_at DESC);
		INSERT INTO ai_note_digests(note_id, content_hash, summary, note_updated_at, digested_at, updated_at)
		VALUES ('note-1', 'abc123', '摘要内容', ?, ?, ?);

		PRAGMA user_version = 24;
	`, now, now, now, now, now, now, now, now, now, now)
	if err != nil {
		t.Fatalf("seed v24 db: %v", err)
	}
	_ = raw.Close()

	// Opening with v25 store must seamlessly migrate all 4 tables without data loss.
	st, err := store.Open(dbPath, cip)
	if err != nil {
		t.Fatalf("store.Open v24 -> v25: %v", err)
	}
	defer st.Close()

	// WorkbenchStore wrapper must share DB, CacheDB, and start at v1 baseline before module v2+ migrations.
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatalf("WorkbenchStore: %v", err)
	}
	ver, err := wb.ModuleSchemaVersion("schedule")
	if err != nil || ver != 1 {
		t.Fatalf("expected _module_schema_versions['schedule'] == 1, got %d (err=%v)", ver, err)
	}

	sched := st.ScheduleStore()
	l, err := sched.GetTodoList("list-1")
	if err != nil || l.Name != "工作清单" {
		t.Fatalf("migrated todo_list lost: %+v (err=%v)", l, err)
	}
	g, err := sched.GetGoal("goal-1")
	if err != nil || g.Title != "架构升级" {
		t.Fatalf("migrated goal lost: %+v (err=%v)", g, err)
	}
	pl, err := sched.GetDailyPlan("plan-1")
	if err != nil || pl.Summary != "聚焦发布" {
		t.Fatalf("migrated daily_plan lost: %+v (err=%v)", pl, err)
	}
	nd, err := sched.GetNoteDigest("note-1")
	if err != nil || nd.Summary != "摘要内容" {
		t.Fatalf("migrated note_digest lost: %+v (err=%v)", nd, err)
	}

	// B3 controlled one-way handover: opening NotesStore migrates notes_digests (v9)
	// and hands over legacy rows from schedule_note_digests without data loss.
	ns := st.NotesStore()
	handed, err := ns.GetNoteDigest("note-1")
	if err != nil || handed.Summary != "摘要内容" {
		t.Fatalf("B3 handover to notes_digests failed: %+v (err=%v)", handed, err)
	}
}
