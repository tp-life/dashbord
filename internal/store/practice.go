package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	practiceSettingsKey      = "practice"
	practiceLocalSettingsKey = "practice_local" // machine-local Go path, strictly excluded from sync!
	DefaultPracticeDeckID    = "default"
)

// PracticeProblem caches problem catalog metadata (regenerable, NOT synced).
type PracticeProblem struct {
	Slug       string   `json:"slug"`
	FrontendID string   `json:"frontend_id"`
	Title      string   `json:"title"`
	TitleCN    string   `json:"title_cn"`
	Difficulty string   `json:"difficulty"` // Easy | Medium | Hard
	Tags       []string `json:"tags"`
	PaidOnly   bool     `json:"paid_only"`
	Meta       string   `json:"meta"`
}

// PracticeAttempt is an append-only problem attempt record (synced).
type PracticeAttempt struct {
	ID         string    `json:"id"`
	Slug       string    `json:"slug"`
	Mode       string    `json:"mode"` // daily | list | review | interview | free
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Grade      string    `json:"grade"` // again | hard | good | easy
	HintsUsed  int       `json:"hints_used"`
	UsedAnswer bool      `json:"used_answer"`
	Passed     bool      `json:"passed"`
	Code       string    `json:"code"`
	DurationS  int       `json:"duration_s"`
	Notes      string    `json:"notes"`
	AIReview   string    `json:"ai_review"`
	Deleted    bool      `json:"deleted"`
}

// PracticeDraft stores the latest in-progress Go code for a problem (synced, keyed by slug).
type PracticeDraft struct {
	Slug      string `json:"slug"`
	Code      string `json:"code"`
	UpdatedAt int64  `json:"updated_at"`
}

// PracticeAnswer stores an AI reference solution for a problem (synced, keyed by slug).
type PracticeAnswer struct {
	Slug       string `json:"slug"`
	ApproachMD string `json:"approach_md"`
	Code       string `json:"code"`
	Verified   bool   `json:"verified"`
	VerifyNote string `json:"verify_note,omitempty"`
	Model      string `json:"model"`
	CreatedAt  int64  `json:"created_at"`
}

// PracticeProblemFlags controls per-problem review flags (synced, keyed by slug).
type PracticeProblemFlags struct {
	Slug         string `json:"slug"`
	Suspended    bool   `json:"suspended"`
	Mastered     bool   `json:"mastered"`
	UnorderedCmp bool   `json:"unordered_cmp"`
	UpdatedAt    int64  `json:"updated_at"`
}

// PracticeList is a curated or user-created problem list (only kind="custom" is synced).
type PracticeList struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Kind      string   `json:"kind"` // builtin | custom
	Slugs     []string `json:"slugs"`
	UpdatedAt int64    `json:"updated_at"`
}

// PracticeInterview is a mock interview session (synced).
type PracticeInterview struct {
	ID         string             `json:"id"`
	Kind       string             `json:"kind"`   // algo | design
	Topic      string             `json:"topic"`  // problem slug or design title
	Status     string             `json:"status"` // active | finished
	Stage      string             `json:"stage"`
	StartedAt  time.Time          `json:"started_at"`
	FinishedAt *time.Time         `json:"finished_at,omitempty"`
	Report     string             `json:"report"`
	ScoresJSON string             `json:"scores_json"`
	WeakTags   []string           `json:"weak_tags,omitempty"`
	UpdatedAt  int64              `json:"updated_at"`
	Messages   []InterviewMessage `json:"messages,omitempty"`
}

// InterviewMessage is one turn in a mock interview (synced as child entity).
type InterviewMessage struct {
	ID          string    `json:"id"`
	InterviewID string    `json:"interview_id"`
	Role        string    `json:"role"` // user | assistant | system
	Content     string    `json:"content"`
	CreatedAt   time.Time `json:"created_at"`
}

// PracticeDeck groups knowledge cards by topic (synced).
type PracticeDeck struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Suspended bool   `json:"suspended"`
	Sort      int    `json:"sort"`
	UpdatedAt int64  `json:"updated_at"`
}

// PracticeCard is one knowledge flashcard (qa | cloze | concept; synced).
type PracticeCard struct {
	ID         string           `json:"id"`
	DeckID     string           `json:"deck_id"`
	Kind       string           `json:"kind"` // qa | cloze | concept
	Front      string           `json:"front"`
	Back       string           `json:"back"`
	Tags       []string         `json:"tags"`
	SourceKind string           `json:"source_kind"` // manual | note | rss | hot | video | codelab | interview | collect
	SourceID   string           `json:"source_id,omitempty"`
	SourceURL  string           `json:"source_url,omitempty"`
	Status     string           `json:"status"` // pending | active | suspended | mastered
	FieldTS    map[string]int64 `json:"field_ts,omitempty"`
	CreatedAt  int64            `json:"created_at"`
	UpdatedAt  int64            `json:"updated_at"`
}

// PracticeCardReview is an append-only flashcard review event (synced).
type PracticeCardReview struct {
	ID         string    `json:"id"`
	CardID     string    `json:"card_id"`
	Cloze      int       `json:"cloze"` // 0 for qa/concept, 1..N for cloze deletions
	Grade      string    `json:"grade"` // again | hard | good | easy
	ReviewedAt time.Time `json:"reviewed_at"`
}

// PracticeSettings stores portable study preferences (synced).
type PracticeSettings struct {
	DailyCount      int    `json:"daily_count"`     // 1-3
	DifficultyPref  string `json:"difficulty_pref"` // balanced | easy | medium | hard
	IncludeReview   bool   `json:"include_review"`
	ShowInCalendar  bool   `json:"show_in_calendar"`  // default false
	DailyNewCards   int    `json:"daily_new_cards"`   // default 10
	DailyMaxReviews int    `json:"daily_max_reviews"` // default 50
	RunTimeoutSec   int    `json:"run_timeout_sec"`   // default 2
	// RecommendSource is the list the daily picks work through; empty picks by weakest tags. It may
	// name a list this device does not have (yet), which then counts as empty.
	RecommendSource string `json:"recommend_source,omitempty"`
}

// PracticeLocalSettings stores machine-local paths (explicitly excluded from sync).
type PracticeLocalSettings struct {
	GoBinaryPath string `json:"go_binary_path"`
}

// PracticeContentCache stores cached problem statement & starter code in cache.db.
type PracticeContentCache struct {
	Slug         string `json:"slug"`
	HTML         string `json:"html"`
	SamplesJSON  string `json:"samples_json"`
	MetaJSON     string `json:"meta_json"`
	CodeTemplate string `json:"code_template"`
	FetchedAt    int64  `json:"fetched_at"`
}

func DefaultPracticeSettings() PracticeSettings {
	return PracticeSettings{
		DailyCount:      2,
		DifficultyPref:  "balanced",
		IncludeReview:   true,
		ShowInCalendar:  false,
		DailyNewCards:   10,
		DailyMaxReviews: 50,
		RunTimeoutSec:   2,
	}
}

func (s *Store) migratePractice() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS practice_problems (
	slug        TEXT PRIMARY KEY,
	frontend_id TEXT NOT NULL DEFAULT '',
	title       TEXT NOT NULL DEFAULT '',
	title_cn    TEXT NOT NULL DEFAULT '',
	difficulty  TEXT NOT NULL DEFAULT 'Medium',
	tags        TEXT NOT NULL DEFAULT '[]',
	paid_only   INTEGER NOT NULL DEFAULT 0,
	meta        TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS practice_attempts (
	id          TEXT PRIMARY KEY,
	slug        TEXT NOT NULL,
	mode        TEXT NOT NULL DEFAULT 'free',
	started_at  DATETIME NOT NULL,
	finished_at DATETIME NOT NULL,
	grade       TEXT NOT NULL,
	hints_used  INTEGER NOT NULL DEFAULT 0,
	used_answer INTEGER NOT NULL DEFAULT 0,
	passed      INTEGER NOT NULL DEFAULT 0,
	code        TEXT NOT NULL DEFAULT '',
	duration_s  INTEGER NOT NULL DEFAULT 0,
	notes       TEXT NOT NULL DEFAULT '',
	ai_review   TEXT NOT NULL DEFAULT '',
	deleted     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_practice_attempts_slug ON practice_attempts(slug, finished_at);
CREATE TABLE IF NOT EXISTS practice_drafts (
	slug       TEXT PRIMARY KEY,
	code       TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_answers (
	slug        TEXT PRIMARY KEY,
	approach_md TEXT NOT NULL DEFAULT '',
	code        TEXT NOT NULL DEFAULT '',
	verified    INTEGER NOT NULL DEFAULT 0,
	verify_note TEXT NOT NULL DEFAULT '',
	model       TEXT NOT NULL DEFAULT '',
	created_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_problem_flags (
	slug          TEXT PRIMARY KEY,
	suspended     INTEGER NOT NULL DEFAULT 0,
	mastered      INTEGER NOT NULL DEFAULT 0,
	unordered_cmp INTEGER NOT NULL DEFAULT 0,
	updated_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_lists (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	kind       TEXT NOT NULL DEFAULT 'custom',
	slugs      TEXT NOT NULL DEFAULT '[]',
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_interviews (
	id          TEXT PRIMARY KEY,
	kind        TEXT NOT NULL,
	topic       TEXT NOT NULL,
	status      TEXT NOT NULL DEFAULT 'active',
	stage       TEXT NOT NULL DEFAULT '',
	started_at  DATETIME NOT NULL,
	finished_at DATETIME,
	report      TEXT NOT NULL DEFAULT '',
	scores_json TEXT NOT NULL DEFAULT '{}',
	weak_tags   TEXT NOT NULL DEFAULT '[]',
	updated_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_interview_messages (
	id           TEXT PRIMARY KEY,
	interview_id TEXT NOT NULL,
	role         TEXT NOT NULL,
	content      TEXT NOT NULL,
	created_at   DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_practice_imsg_iid ON practice_interview_messages(interview_id, created_at);
CREATE TABLE IF NOT EXISTS practice_decks (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	suspended  INTEGER NOT NULL DEFAULT 0,
	sort       INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS practice_cards (
	id          TEXT PRIMARY KEY,
	deck_id     TEXT NOT NULL DEFAULT 'default',
	kind        TEXT NOT NULL DEFAULT 'qa',
	front       TEXT NOT NULL,
	back        TEXT NOT NULL,
	tags        TEXT NOT NULL DEFAULT '[]',
	source_kind TEXT NOT NULL DEFAULT 'manual',
	source_id   TEXT NOT NULL DEFAULT '',
	source_url  TEXT NOT NULL DEFAULT '',
	status      TEXT NOT NULL DEFAULT 'active',
	field_ts    TEXT NOT NULL DEFAULT '{}',
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_practice_cards_deck ON practice_cards(deck_id, status);
CREATE TABLE IF NOT EXISTS practice_card_reviews (
	id          TEXT PRIMARY KEY,
	card_id     TEXT NOT NULL,
	cloze       INTEGER NOT NULL DEFAULT 0,
	grade       TEXT NOT NULL,
	reviewed_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_practice_crev_card ON practice_card_reviews(card_id, cloze, reviewed_at);
`)
	if err != nil {
		return err
	}
	// Ensure default deck exists locally (no sync record until user edits/creates).
	_, _ = s.db.Exec(`INSERT OR IGNORE INTO practice_decks (id, name, suspended, sort, updated_at) VALUES ('default', '默认牌组', 0, 0, ?)`, time.Now().UTC().Unix())
	return nil
}

// ---------------------------------------------------------------- Problems catalog (local cache in dashbord.db, NOT synced)

func (s *Store) UpsertPracticeProblems(list []PracticeProblem) error {
	if len(list) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, p := range list {
		tagsRaw, _ := json.Marshal(p.Tags)
		if p.Tags == nil {
			tagsRaw = []byte("[]")
		}
		paid := 0
		if p.PaidOnly {
			paid = 1
		}
		_, err := tx.Exec(`
			INSERT INTO practice_problems (slug, frontend_id, title, title_cn, difficulty, tags, paid_only, meta)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(slug) DO UPDATE SET
				frontend_id=CASE WHEN excluded.frontend_id != '' THEN excluded.frontend_id ELSE practice_problems.frontend_id END,
				title=CASE WHEN excluded.title != '' THEN excluded.title ELSE practice_problems.title END,
				title_cn=CASE WHEN excluded.title_cn != '' THEN excluded.title_cn ELSE practice_problems.title_cn END,
				difficulty=excluded.difficulty,
				tags=CASE WHEN excluded.tags != '[]' THEN excluded.tags ELSE practice_problems.tags END,
				paid_only=excluded.paid_only,
				meta=CASE WHEN excluded.meta != '' THEN excluded.meta ELSE practice_problems.meta END
		`, p.Slug, p.FrontendID, p.Title, p.TitleCN, p.Difficulty, string(tagsRaw), paid, p.Meta)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListPracticeProblems() ([]PracticeProblem, error) {
	rows, err := s.db.Query(`SELECT slug, frontend_id, title, title_cn, difficulty, tags, paid_only, meta FROM practice_problems ORDER BY CAST(frontend_id AS INTEGER)=0, CAST(frontend_id AS INTEGER), CAST(REPLACE(frontend_id, 'LCR ', '') AS INTEGER), slug`) // numbered problems first, then LCR ones
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeProblem{}
	for rows.Next() {
		var p PracticeProblem
		var tagsStr string
		var paid int
		if err := rows.Scan(&p.Slug, &p.FrontendID, &p.Title, &p.TitleCN, &p.Difficulty, &tagsStr, &paid, &p.Meta); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tagsStr), &p.Tags)
		if p.Tags == nil {
			p.Tags = []string{}
		}
		p.PaidOnly = paid != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetPracticeProblem(slug string) (*PracticeProblem, error) {
	var p PracticeProblem
	var tagsStr string
	var paid int
	err := s.db.QueryRow(`SELECT slug, frontend_id, title, title_cn, difficulty, tags, paid_only, meta FROM practice_problems WHERE slug=?`, slug).
		Scan(&p.Slug, &p.FrontendID, &p.Title, &p.TitleCN, &p.Difficulty, &tagsStr, &paid, &p.Meta)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(tagsStr), &p.Tags)
	if p.Tags == nil {
		p.Tags = []string{}
	}
	p.PaidOnly = paid != 0
	return &p, nil
}

// ---------------------------------------------------------------- Attempts (synced)

func (s *Store) CreatePracticeAttempt(a PracticeAttempt) (*PracticeAttempt, error) {
	if a.Slug == "" {
		return nil, errors.New("slug 不能为空")
	}
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	if a.FinishedAt.IsZero() {
		a.FinishedAt = now
	}
	if a.StartedAt.IsZero() {
		a.StartedAt = a.FinishedAt.Add(-time.Duration(a.DurationS) * time.Second)
	}
	if a.Mode == "" {
		a.Mode = "free"
	}
	if err := s.SyncUpsertPracticeAttempt(a); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModPractice, "attempt", a.ID, false)
	return &a, nil
}

// SetPracticeAttemptReview stores the AI review written after the attempt itself was saved.
func (s *Store) SetPracticeAttemptReview(id, review string) error {
	if _, err := s.db.Exec(`UPDATE practice_attempts SET ai_review=? WHERE id=?`, review, id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPractice, "attempt", id, false)
	return nil
}

func (s *Store) DeletePracticeAttempt(id string) error {
	if err := s.SyncDeletePracticeAttempt(id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPractice, "attempt", id, true)
	return nil
}

func (s *Store) SyncUpsertPracticeAttempt(a PracticeAttempt) error {
	ua, pa, del := 0, 0, 0
	if a.UsedAnswer {
		ua = 1
	}
	if a.Passed {
		pa = 1
	}
	if a.Deleted {
		del = 1
	}
	_, err := s.db.Exec(`
		INSERT INTO practice_attempts (id, slug, mode, started_at, finished_at, grade, hints_used, used_answer, passed, code, duration_s, notes, ai_review, deleted)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			grade=excluded.grade, hints_used=excluded.hints_used, used_answer=excluded.used_answer,
			passed=excluded.passed, code=excluded.code, duration_s=excluded.duration_s,
			notes=excluded.notes, ai_review=excluded.ai_review, deleted=excluded.deleted
	`, a.ID, a.Slug, a.Mode, a.StartedAt.UTC(), a.FinishedAt.UTC(), a.Grade, a.HintsUsed, ua, pa, a.Code, a.DurationS, a.Notes, a.AIReview, del)
	return err
}

func (s *Store) SyncDeletePracticeAttempt(id string) error {
	_, err := s.db.Exec(`DELETE FROM practice_attempts WHERE id=?`, id)
	return err
}

func (s *Store) ListPracticeAttempts(slug string) ([]PracticeAttempt, error) {
	q := `SELECT id, slug, mode, started_at, finished_at, grade, hints_used, used_answer, passed, code, duration_s, notes, ai_review, deleted FROM practice_attempts WHERE deleted=0`
	var args []any
	if slug != "" {
		q += ` AND slug=?`
		args = append(args, slug)
	}
	q += ` ORDER BY finished_at ASC, id ASC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeAttempt{}
	for rows.Next() {
		var a PracticeAttempt
		var ua, pa, del int
		if err := rows.Scan(&a.ID, &a.Slug, &a.Mode, &a.StartedAt, &a.FinishedAt, &a.Grade, &a.HintsUsed, &ua, &pa, &a.Code, &a.DurationS, &a.Notes, &a.AIReview, &del); err != nil {
			return nil, err
		}
		a.UsedAnswer, a.Passed, a.Deleted = ua != 0, pa != 0, del != 0
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) GetPracticeAttempt(id string) (*PracticeAttempt, error) {
	var a PracticeAttempt
	var ua, pa, del int
	err := s.db.QueryRow(`SELECT id, slug, mode, started_at, finished_at, grade, hints_used, used_answer, passed, code, duration_s, notes, ai_review, deleted FROM practice_attempts WHERE id=?`, id).
		Scan(&a.ID, &a.Slug, &a.Mode, &a.StartedAt, &a.FinishedAt, &a.Grade, &a.HintsUsed, &ua, &pa, &a.Code, &a.DurationS, &a.Notes, &a.AIReview, &del)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.UsedAnswer, a.Passed, a.Deleted = ua != 0, pa != 0, del != 0
	return &a, nil
}

// ---------------------------------------------------------------- Drafts, Answers, Flags (synced, keyed by slug)

func (s *Store) SavePracticeDraft(slug, code string) error {
	d := PracticeDraft{Slug: slug, Code: code, UpdatedAt: time.Now().UTC().Unix()}
	if err := s.SyncUpsertPracticeDraft(d); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPractice, "draft", slug, false)
	return nil
}

func (s *Store) SyncUpsertPracticeDraft(d PracticeDraft) error {
	if d.UpdatedAt == 0 {
		d.UpdatedAt = time.Now().UTC().Unix()
	}
	_, err := s.db.Exec(`INSERT INTO practice_drafts (slug, code, updated_at) VALUES (?, ?, ?) ON CONFLICT(slug) DO UPDATE SET code=excluded.code, updated_at=excluded.updated_at`, d.Slug, d.Code, d.UpdatedAt)
	return err
}

func (s *Store) SyncDeletePracticeDraft(slug string) error {
	_, err := s.db.Exec(`DELETE FROM practice_drafts WHERE slug=?`, slug)
	return err
}

func (s *Store) GetPracticeDraft(slug string) (*PracticeDraft, error) {
	var d PracticeDraft
	err := s.db.QueryRow(`SELECT slug, code, updated_at FROM practice_drafts WHERE slug=?`, slug).Scan(&d.Slug, &d.Code, &d.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &d, err
}

func (s *Store) ListPracticeDrafts() ([]PracticeDraft, error) {
	rows, err := s.db.Query(`SELECT slug, code, updated_at FROM practice_drafts ORDER BY slug ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeDraft{}
	for rows.Next() {
		var d PracticeDraft
		if rows.Scan(&d.Slug, &d.Code, &d.UpdatedAt) == nil {
			out = append(out, d)
		}
	}
	return out, rows.Err()
}

func (s *Store) SavePracticeAnswer(a PracticeAnswer) error {
	if a.CreatedAt == 0 {
		a.CreatedAt = time.Now().UTC().Unix()
	}
	if err := s.SyncUpsertPracticeAnswer(a); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPractice, "answer", a.Slug, false)
	return nil
}

func (s *Store) SyncUpsertPracticeAnswer(a PracticeAnswer) error {
	v := 0
	if a.Verified {
		v = 1
	}
	if a.CreatedAt == 0 {
		a.CreatedAt = time.Now().UTC().Unix()
	}
	_, err := s.db.Exec(`
		INSERT INTO practice_answers (slug, approach_md, code, verified, verify_note, model, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET approach_md=excluded.approach_md, code=excluded.code, verified=excluded.verified, verify_note=excluded.verify_note, model=excluded.model, created_at=excluded.created_at
	`, a.Slug, a.ApproachMD, a.Code, v, a.VerifyNote, a.Model, a.CreatedAt)
	return err
}

func (s *Store) SyncDeletePracticeAnswer(slug string) error {
	_, err := s.db.Exec(`DELETE FROM practice_answers WHERE slug=?`, slug)
	return err
}

func (s *Store) GetPracticeAnswer(slug string) (*PracticeAnswer, error) {
	var a PracticeAnswer
	var v int
	err := s.db.QueryRow(`SELECT slug, approach_md, code, verified, verify_note, model, created_at FROM practice_answers WHERE slug=?`, slug).
		Scan(&a.Slug, &a.ApproachMD, &a.Code, &v, &a.VerifyNote, &a.Model, &a.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	a.Verified = v != 0
	return &a, err
}

func (s *Store) ListPracticeAnswers() ([]PracticeAnswer, error) {
	rows, err := s.db.Query(`SELECT slug, approach_md, code, verified, verify_note, model, created_at FROM practice_answers ORDER BY slug ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeAnswer{}
	for rows.Next() {
		var a PracticeAnswer
		var v int
		if rows.Scan(&a.Slug, &a.ApproachMD, &a.Code, &v, &a.VerifyNote, &a.Model, &a.CreatedAt) == nil {
			a.Verified = v != 0
			out = append(out, a)
		}
	}
	return out, rows.Err()
}

func (s *Store) SavePracticeProblemFlags(f PracticeProblemFlags) error {
	f.UpdatedAt = time.Now().UTC().Unix()
	if err := s.SyncUpsertPracticeProblemFlags(f); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPractice, "flag", f.Slug, false)
	return nil
}

func (s *Store) SyncUpsertPracticeProblemFlags(f PracticeProblemFlags) error {
	su, ma, uc := 0, 0, 0
	if f.Suspended {
		su = 1
	}
	if f.Mastered {
		ma = 1
	}
	if f.UnorderedCmp {
		uc = 1
	}
	if f.UpdatedAt == 0 {
		f.UpdatedAt = time.Now().UTC().Unix()
	}
	_, err := s.db.Exec(`
		INSERT INTO practice_problem_flags (slug, suspended, mastered, unordered_cmp, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET suspended=excluded.suspended, mastered=excluded.mastered, unordered_cmp=excluded.unordered_cmp, updated_at=excluded.updated_at
	`, f.Slug, su, ma, uc, f.UpdatedAt)
	return err
}

func (s *Store) SyncDeletePracticeProblemFlags(slug string) error {
	_, err := s.db.Exec(`DELETE FROM practice_problem_flags WHERE slug=?`, slug)
	return err
}

func (s *Store) GetPracticeProblemFlags(slug string) (*PracticeProblemFlags, error) {
	var f PracticeProblemFlags
	var su, ma, uc int
	err := s.db.QueryRow(`SELECT slug, suspended, mastered, unordered_cmp, updated_at FROM practice_problem_flags WHERE slug=?`, slug).
		Scan(&f.Slug, &su, &ma, &uc, &f.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	f.Suspended, f.Mastered, f.UnorderedCmp = su != 0, ma != 0, uc != 0
	return &f, err
}

func (s *Store) ListPracticeProblemFlags() ([]PracticeProblemFlags, error) {
	rows, err := s.db.Query(`SELECT slug, suspended, mastered, unordered_cmp, updated_at FROM practice_problem_flags ORDER BY slug ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeProblemFlags{}
	for rows.Next() {
		var f PracticeProblemFlags
		var su, ma, uc int
		if rows.Scan(&f.Slug, &su, &ma, &uc, &f.UpdatedAt) == nil {
			f.Suspended, f.Mastered, f.UnorderedCmp = su != 0, ma != 0, uc != 0
			out = append(out, f)
		}
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- Custom Lists (synced only when kind == "custom")

func (s *Store) SavePracticeList(l PracticeList) (*PracticeList, error) {
	l.Name = strings.TrimSpace(l.Name)
	if l.Name == "" {
		return nil, errors.New("题单名称不能为空")
	}
	if l.ID == "" {
		l.ID = uuid.NewString()
	}
	if l.Kind == "" {
		l.Kind = "custom"
	}
	l.UpdatedAt = time.Now().UTC().Unix()
	if err := s.SyncUpsertPracticeList(l); err != nil {
		return nil, err
	}
	if l.Kind == "custom" {
		s.RecordSyncChange(SyncModPractice, "list", l.ID, false)
	}
	return &l, nil
}

func (s *Store) DeletePracticeList(id string) error {
	if err := s.SyncDeletePracticeList(id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPractice, "list", id, true)
	return nil
}

func (s *Store) SyncUpsertPracticeList(l PracticeList) error {
	if l.Slugs == nil {
		l.Slugs = []string{}
	}
	raw, _ := json.Marshal(l.Slugs)
	if l.UpdatedAt == 0 {
		l.UpdatedAt = time.Now().UTC().Unix()
	}
	_, err := s.db.Exec(`
		INSERT INTO practice_lists (id, name, kind, slugs, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, kind=excluded.kind, slugs=excluded.slugs, updated_at=excluded.updated_at
	`, l.ID, l.Name, l.Kind, string(raw), l.UpdatedAt)
	return err
}

func (s *Store) SyncDeletePracticeList(id string) error {
	_, err := s.db.Exec(`DELETE FROM practice_lists WHERE id=?`, id)
	return err
}

func (s *Store) ListPracticeLists(customOnly bool) ([]PracticeList, error) {
	q := `SELECT id, name, kind, slugs, updated_at FROM practice_lists`
	if customOnly {
		q += ` WHERE kind='custom'`
	}
	q += ` ORDER BY updated_at DESC, id ASC`
	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeList{}
	for rows.Next() {
		var l PracticeList
		var raw string
		if rows.Scan(&l.ID, &l.Name, &l.Kind, &raw, &l.UpdatedAt) == nil {
			_ = json.Unmarshal([]byte(raw), &l.Slugs)
			if l.Slugs == nil {
				l.Slugs = []string{}
			}
			out = append(out, l)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetPracticeList(id string) (*PracticeList, error) {
	var l PracticeList
	var raw string
	err := s.db.QueryRow(`SELECT id, name, kind, slugs, updated_at FROM practice_lists WHERE id=?`, id).Scan(&l.ID, &l.Name, &l.Kind, &raw, &l.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	_ = json.Unmarshal([]byte(raw), &l.Slugs)
	if l.Slugs == nil {
		l.Slugs = []string{}
	}
	return &l, err
}

// ---------------------------------------------------------------- Interviews & Messages (synced)

func (s *Store) SavePracticeInterview(iv PracticeInterview) (*PracticeInterview, error) {
	if iv.ID == "" {
		iv.ID = uuid.NewString()
	}
	if iv.StartedAt.IsZero() {
		iv.StartedAt = time.Now().UTC()
	}
	if iv.Status == "" {
		iv.Status = "active"
	}
	iv.UpdatedAt = time.Now().UTC().Unix()
	if err := s.SyncUpsertPracticeInterview(iv); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModPractice, "interview", iv.ID, false)
	return &iv, nil
}

func (s *Store) DeletePracticeInterview(id string) error {
	msgs, _ := s.ListInterviewMessages(id)
	if err := s.SyncDeletePracticeInterview(id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPractice, "interview", id, true)
	for _, m := range msgs {
		s.RecordSyncChange(SyncModPractice, "interview_msg", m.ID, true)
	}
	return nil
}

func (s *Store) SyncUpsertPracticeInterview(iv PracticeInterview) error {
	if iv.WeakTags == nil {
		iv.WeakTags = []string{}
	}
	wtRaw, _ := json.Marshal(iv.WeakTags)
	if iv.ScoresJSON == "" {
		iv.ScoresJSON = "{}"
	}
	if iv.UpdatedAt == 0 {
		iv.UpdatedAt = time.Now().UTC().Unix()
	}
	var finArg any
	if iv.FinishedAt != nil && !iv.FinishedAt.IsZero() {
		finArg = iv.FinishedAt.UTC()
	}
	_, err := s.db.Exec(`
		INSERT INTO practice_interviews (id, kind, topic, status, stage, started_at, finished_at, report, scores_json, weak_tags, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			kind=excluded.kind, topic=excluded.topic, status=excluded.status, stage=excluded.stage,
			finished_at=excluded.finished_at, report=excluded.report, scores_json=excluded.scores_json,
			weak_tags=excluded.weak_tags, updated_at=excluded.updated_at
	`, iv.ID, iv.Kind, iv.Topic, iv.Status, iv.Stage, iv.StartedAt.UTC(), finArg, iv.Report, iv.ScoresJSON, string(wtRaw), iv.UpdatedAt)
	return err
}

func (s *Store) SyncDeletePracticeInterview(id string) error {
	_, _ = s.db.Exec(`DELETE FROM practice_interview_messages WHERE interview_id=?`, id)
	_, err := s.db.Exec(`DELETE FROM practice_interviews WHERE id=?`, id)
	return err
}

func (s *Store) ListPracticeInterviews() ([]PracticeInterview, error) {
	rows, err := s.db.Query(`SELECT id, kind, topic, status, stage, started_at, finished_at, report, scores_json, weak_tags, updated_at FROM practice_interviews ORDER BY started_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeInterview{}
	for rows.Next() {
		var iv PracticeInterview
		var fin sql.NullTime
		var wt string
		if rows.Scan(&iv.ID, &iv.Kind, &iv.Topic, &iv.Status, &iv.Stage, &iv.StartedAt, &fin, &iv.Report, &iv.ScoresJSON, &wt, &iv.UpdatedAt) == nil {
			if fin.Valid {
				t := fin.Time.UTC()
				iv.FinishedAt = &t
			}
			_ = json.Unmarshal([]byte(wt), &iv.WeakTags)
			out = append(out, iv)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetPracticeInterview(id string) (*PracticeInterview, error) {
	var iv PracticeInterview
	var fin sql.NullTime
	var wt string
	err := s.db.QueryRow(`SELECT id, kind, topic, status, stage, started_at, finished_at, report, scores_json, weak_tags, updated_at FROM practice_interviews WHERE id=?`, id).
		Scan(&iv.ID, &iv.Kind, &iv.Topic, &iv.Status, &iv.Stage, &iv.StartedAt, &fin, &iv.Report, &iv.ScoresJSON, &wt, &iv.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if fin.Valid {
		t := fin.Time.UTC()
		iv.FinishedAt = &t
	}
	_ = json.Unmarshal([]byte(wt), &iv.WeakTags)
	iv.Messages, _ = s.ListInterviewMessages(id)
	return &iv, nil
}

func (s *Store) AddInterviewMessage(m InterviewMessage) (*InterviewMessage, error) {
	if m.ID == "" {
		m.ID = uuid.NewString()
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now().UTC()
	}
	if err := s.SyncUpsertInterviewMessage(m); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModPractice, "interview_msg", m.ID, false)
	return &m, nil
}

func (s *Store) SyncUpsertInterviewMessage(m InterviewMessage) error {
	_, err := s.db.Exec(`
		INSERT INTO practice_interview_messages (id, interview_id, role, content, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET content=excluded.content
	`, m.ID, m.InterviewID, m.Role, m.Content, m.CreatedAt.UTC())
	return err
}

func (s *Store) SyncDeleteInterviewMessage(id string) error {
	_, err := s.db.Exec(`DELETE FROM practice_interview_messages WHERE id=?`, id)
	return err
}

func (s *Store) ListInterviewMessages(interviewID string) ([]InterviewMessage, error) {
	q := `SELECT id, interview_id, role, content, created_at FROM practice_interview_messages`
	var args []any
	if interviewID != "" {
		q += ` WHERE interview_id=?`
		args = append(args, interviewID)
	}
	q += ` ORDER BY created_at ASC, id ASC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InterviewMessage{}
	for rows.Next() {
		var m InterviewMessage
		if rows.Scan(&m.ID, &m.InterviewID, &m.Role, &m.Content, &m.CreatedAt) == nil {
			out = append(out, m)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetInterviewMessage(id string) (*InterviewMessage, error) {
	var m InterviewMessage
	err := s.db.QueryRow(`SELECT id, interview_id, role, content, created_at FROM practice_interview_messages WHERE id=?`, id).
		Scan(&m.ID, &m.InterviewID, &m.Role, &m.Content, &m.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &m, err
}

// ---------------------------------------------------------------- Decks, Cards, Card Reviews (synced)

func (s *Store) SavePracticeDeck(d PracticeDeck) (*PracticeDeck, error) {
	d.Name = strings.TrimSpace(d.Name)
	if d.Name == "" {
		return nil, errors.New("牌组名称不能为空")
	}
	if d.ID == "" {
		d.ID = uuid.NewString()
	}
	d.UpdatedAt = time.Now().UTC().Unix()
	if err := s.SyncUpsertPracticeDeck(d); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModPractice, "deck", d.ID, false)
	return &d, nil
}

// DeletePracticeDeck removes deck id and reassigns its cards to the "default" deck (never deleting cards!).
func (s *Store) DeletePracticeDeck(id string) error {
	if id == DefaultPracticeDeckID {
		return errors.New("不能删除默认牌组")
	}
	cards, _ := s.ListPracticeCards(id, "")
	if err := s.SyncDeletePracticeDeck(id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPractice, "deck", id, true)
	for _, c := range cards {
		s.RecordSyncChange(SyncModPractice, "card", c.ID, false)
	}
	return nil
}

func (s *Store) SyncUpsertPracticeDeck(d PracticeDeck) error {
	su := 0
	if d.Suspended {
		su = 1
	}
	if d.UpdatedAt == 0 {
		d.UpdatedAt = time.Now().UTC().Unix()
	}
	_, err := s.db.Exec(`
		INSERT INTO practice_decks (id, name, suspended, sort, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, suspended=excluded.suspended, sort=excluded.sort, updated_at=excluded.updated_at
	`, d.ID, d.Name, su, d.Sort, d.UpdatedAt)
	return err
}

func (s *Store) SyncDeletePracticeDeck(id string) error {
	_, _ = s.db.Exec(`UPDATE practice_cards SET deck_id='default', updated_at=? WHERE deck_id=?`, time.Now().UTC().Unix(), id)
	_, err := s.db.Exec(`DELETE FROM practice_decks WHERE id=?`, id)
	return err
}

func (s *Store) ListPracticeDecks() ([]PracticeDeck, error) {
	rows, err := s.db.Query(`SELECT id, name, suspended, sort, updated_at FROM practice_decks ORDER BY sort ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeDeck{}
	for rows.Next() {
		var d PracticeDeck
		var su int
		if rows.Scan(&d.ID, &d.Name, &su, &d.Sort, &d.UpdatedAt) == nil {
			d.Suspended = su != 0
			out = append(out, d)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetPracticeDeck(id string) (*PracticeDeck, error) {
	var d PracticeDeck
	var su int
	err := s.db.QueryRow(`SELECT id, name, suspended, sort, updated_at FROM practice_decks WHERE id=?`, id).
		Scan(&d.ID, &d.Name, &su, &d.Sort, &d.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	d.Suspended = su != 0
	return &d, err
}

func (s *Store) SavePracticeCard(c PracticeCard) (*PracticeCard, error) {
	c.Front = strings.TrimSpace(c.Front)
	if c.Front == "" {
		return nil, errors.New("卡片正面不能为空")
	}
	if c.ID == "" {
		c.ID = uuid.NewString()
	}
	if c.DeckID == "" {
		c.DeckID = DefaultPracticeDeckID
	}
	if c.Kind != "cloze" && c.Kind != "concept" {
		c.Kind = "qa"
	}
	if c.Status == "" {
		c.Status = "active"
	}
	if c.SourceKind == "" {
		c.SourceKind = "manual"
	}
	now := time.Now().UTC().Unix()
	nowNano := time.Now().UTC().UnixMicro()
	if c.CreatedAt == 0 {
		c.CreatedAt = now
	}
	c.UpdatedAt = now
	// Maintain per-field timestamps for deterministic 3-way field-level sync merge.
	fts := map[string]int64{}
	if prev, err := s.GetPracticeCard(c.ID); err == nil && prev != nil {
		for k, v := range prev.FieldTS {
			fts[k] = v
		}
		if prev.DeckID != c.DeckID {
			fts["deck_id"] = maxInt64(fts["deck_id"]+1, nowNano)
		}
		if prev.Kind != c.Kind {
			fts["kind"] = maxInt64(fts["kind"]+1, nowNano)
		}
		if prev.Front != c.Front {
			fts["front"] = maxInt64(fts["front"]+1, nowNano)
		}
		if prev.Back != c.Back {
			fts["back"] = maxInt64(fts["back"]+1, nowNano)
		}
		if prev.Status != c.Status {
			fts["status"] = maxInt64(fts["status"]+1, nowNano)
		}
		prevTags, _ := json.Marshal(prev.Tags)
		newTags, _ := json.Marshal(c.Tags)
		if string(prevTags) != string(newTags) {
			fts["tags"] = maxInt64(fts["tags"]+1, nowNano)
		}
	} else {
		for _, k := range []string{"deck_id", "kind", "front", "back", "status", "tags"} {
			fts[k] = nowNano
		}
	}
	c.FieldTS = fts
	if err := s.SyncUpsertPracticeCard(c); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModPractice, "card", c.ID, false)
	return &c, nil
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (s *Store) DeletePracticeCard(id string) error {
	revs, _ := s.ListPracticeCardReviews(id)
	if err := s.SyncDeletePracticeCard(id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPractice, "card", id, true)
	for _, r := range revs {
		s.RecordSyncChange(SyncModPractice, "card_review", r.ID, true)
	}
	return nil
}

func (s *Store) SyncUpsertPracticeCard(c PracticeCard) error {
	if c.Tags == nil {
		c.Tags = []string{}
	}
	tagsRaw, _ := json.Marshal(c.Tags)
	if c.FieldTS == nil {
		c.FieldTS = map[string]int64{}
	}
	ftsRaw, _ := json.Marshal(c.FieldTS)
	now := time.Now().UTC().Unix()
	if c.CreatedAt == 0 {
		c.CreatedAt = now
	}
	if c.UpdatedAt == 0 {
		c.UpdatedAt = now
	}
	if c.DeckID == "" {
		c.DeckID = DefaultPracticeDeckID
	}
	_, err := s.db.Exec(`
		INSERT INTO practice_cards (id, deck_id, kind, front, back, tags, source_kind, source_id, source_url, status, field_ts, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			deck_id=excluded.deck_id, kind=excluded.kind, front=excluded.front, back=excluded.back,
			tags=excluded.tags, source_kind=excluded.source_kind, source_id=excluded.source_id,
			source_url=excluded.source_url, status=excluded.status, field_ts=excluded.field_ts, updated_at=excluded.updated_at
	`, c.ID, c.DeckID, c.Kind, c.Front, c.Back, string(tagsRaw), c.SourceKind, c.SourceID, c.SourceURL, c.Status, string(ftsRaw), c.CreatedAt, c.UpdatedAt)
	return err
}

func (s *Store) SyncDeletePracticeCard(id string) error {
	_, _ = s.db.Exec(`DELETE FROM practice_card_reviews WHERE card_id=?`, id)
	_, err := s.db.Exec(`DELETE FROM practice_cards WHERE id=?`, id)
	return err
}

func (s *Store) ListPracticeCards(deckID, status string) ([]PracticeCard, error) {
	q := `SELECT id, deck_id, kind, front, back, tags, source_kind, source_id, source_url, status, field_ts, created_at, updated_at FROM practice_cards WHERE 1=1`
	var args []any
	if deckID != "" {
		q += ` AND deck_id=?`
		args = append(args, deckID)
	}
	if status != "" {
		q += ` AND status=?`
		args = append(args, status)
	}
	q += ` ORDER BY updated_at DESC, id ASC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeCard{}
	for rows.Next() {
		var c PracticeCard
		var tagsStr, ftsStr string
		if rows.Scan(&c.ID, &c.DeckID, &c.Kind, &c.Front, &c.Back, &tagsStr, &c.SourceKind, &c.SourceID, &c.SourceURL, &c.Status, &ftsStr, &c.CreatedAt, &c.UpdatedAt) == nil {
			_ = json.Unmarshal([]byte(tagsStr), &c.Tags)
			if c.Tags == nil {
				c.Tags = []string{}
			}
			_ = json.Unmarshal([]byte(ftsStr), &c.FieldTS)
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetPracticeCard(id string) (*PracticeCard, error) {
	var c PracticeCard
	var tagsStr, ftsStr string
	err := s.db.QueryRow(`SELECT id, deck_id, kind, front, back, tags, source_kind, source_id, source_url, status, field_ts, created_at, updated_at FROM practice_cards WHERE id=?`, id).
		Scan(&c.ID, &c.DeckID, &c.Kind, &c.Front, &c.Back, &tagsStr, &c.SourceKind, &c.SourceID, &c.SourceURL, &c.Status, &ftsStr, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(tagsStr), &c.Tags)
	if c.Tags == nil {
		c.Tags = []string{}
	}
	_ = json.Unmarshal([]byte(ftsStr), &c.FieldTS)
	return &c, nil
}

func (s *Store) AddPracticeCardReview(r PracticeCardReview) (*PracticeCardReview, error) {
	if r.CardID == "" {
		return nil, errors.New("card_id 不能为空")
	}
	if r.ID == "" {
		r.ID = uuid.NewString()
	}
	if r.ReviewedAt.IsZero() {
		r.ReviewedAt = time.Now().UTC()
	}
	if err := s.SyncUpsertPracticeCardReview(r); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModPractice, "card_review", r.ID, false)
	return &r, nil
}

func (s *Store) SyncUpsertPracticeCardReview(r PracticeCardReview) error {
	_, err := s.db.Exec(`
		INSERT INTO practice_card_reviews (id, card_id, cloze, grade, reviewed_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET grade=excluded.grade
	`, r.ID, r.CardID, r.Cloze, r.Grade, r.ReviewedAt.UTC())
	return err
}

func (s *Store) SyncDeletePracticeCardReview(id string) error {
	_, err := s.db.Exec(`DELETE FROM practice_card_reviews WHERE id=?`, id)
	return err
}

// DeletePracticeCardReview takes back one grade.
func (s *Store) DeletePracticeCardReview(id string) error {
	if _, err := s.GetPracticeCardReview(id); err != nil {
		return err
	}
	if err := s.SyncDeletePracticeCardReview(id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPractice, "card_review", id, true)
	return nil
}

func (s *Store) ListPracticeCardReviews(cardID string) ([]PracticeCardReview, error) {
	q := `SELECT id, card_id, cloze, grade, reviewed_at FROM practice_card_reviews`
	var args []any
	if cardID != "" {
		q += ` WHERE card_id=?`
		args = append(args, cardID)
	}
	q += ` ORDER BY reviewed_at ASC, id ASC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeCardReview{}
	for rows.Next() {
		var r PracticeCardReview
		if rows.Scan(&r.ID, &r.CardID, &r.Cloze, &r.Grade, &r.ReviewedAt) == nil {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetPracticeCardReview(id string) (*PracticeCardReview, error) {
	var r PracticeCardReview
	err := s.db.QueryRow(`SELECT id, card_id, cloze, grade, reviewed_at FROM practice_card_reviews WHERE id=?`, id).
		Scan(&r.ID, &r.CardID, &r.Cloze, &r.Grade, &r.ReviewedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &r, err
}

// ---------------------------------------------------------------- Settings (synced & local)

func (s *Store) GetPracticeSettings() (PracticeSettings, error) {
	cfg := DefaultPracticeSettings()
	ok, err := s.GetAppSettingJSON(practiceSettingsKey, &cfg)
	if err != nil || !ok {
		return DefaultPracticeSettings(), err
	}
	if cfg.DailyCount < 1 || cfg.DailyCount > 5 {
		cfg.DailyCount = 2
	}
	if cfg.DailyNewCards <= 0 {
		cfg.DailyNewCards = 10
	}
	if cfg.DailyMaxReviews <= 0 {
		cfg.DailyMaxReviews = 50
	}
	if cfg.RunTimeoutSec <= 0 || cfg.RunTimeoutSec > 30 {
		cfg.RunTimeoutSec = 2
	}
	return cfg, nil
}

func (s *Store) SavePracticeSettings(cfg PracticeSettings) error {
	if err := s.SyncSavePracticeSettings(cfg); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModPractice, "settings", "practice", false)
	return nil
}

func (s *Store) SyncSavePracticeSettings(cfg PracticeSettings) error {
	if cfg.DailyCount < 1 || cfg.DailyCount > 5 {
		cfg.DailyCount = 2
	}
	if cfg.DifficultyPref == "" {
		cfg.DifficultyPref = "balanced"
	}
	if cfg.DailyNewCards <= 0 {
		cfg.DailyNewCards = 10
	}
	if cfg.DailyMaxReviews <= 0 {
		cfg.DailyMaxReviews = 50
	}
	if cfg.RunTimeoutSec <= 0 || cfg.RunTimeoutSec > 30 {
		cfg.RunTimeoutSec = 2
	}
	return s.SaveAppSettingJSON(practiceSettingsKey, cfg)
}

func (s *Store) GetPracticeLocalSettings() (PracticeLocalSettings, error) {
	var cfg PracticeLocalSettings
	_, err := s.GetAppSettingJSON(practiceLocalSettingsKey, &cfg)
	return cfg, err
}

func (s *Store) SavePracticeLocalSettings(cfg PracticeLocalSettings) error {
	// Strictly machine-local (Go binary path); NEVER calls RecordSyncChange.
	cfg.GoBinaryPath = strings.TrimSpace(cfg.GoBinaryPath)
	return s.SaveAppSettingJSON(practiceLocalSettingsKey, cfg)
}

// ---------------------------------------------------------------- cache.db helpers (NOT synced)

func (s *Store) GetPracticeContentCache(slug string) (*PracticeContentCache, error) {
	if s.cacheDB == nil {
		return nil, ErrNotFound
	}
	var c PracticeContentCache
	err := s.cacheDB.QueryRow(`SELECT slug, html, samples_json, meta_json, code_template, fetched_at FROM practice_content WHERE slug=?`, slug).
		Scan(&c.Slug, &c.HTML, &c.SamplesJSON, &c.MetaJSON, &c.CodeTemplate, &c.FetchedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &c, err
}

func (s *Store) SavePracticeContentCache(c PracticeContentCache) error {
	if s.cacheDB == nil {
		return nil
	}
	if c.FetchedAt == 0 {
		c.FetchedAt = time.Now().UTC().Unix()
	}
	_, err := s.cacheDB.Exec(`
		INSERT INTO practice_content (slug, html, samples_json, meta_json, code_template, fetched_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET html=excluded.html, samples_json=excluded.samples_json, meta_json=excluded.meta_json, code_template=excluded.code_template, fetched_at=excluded.fetched_at
	`, c.Slug, c.HTML, c.SamplesJSON, c.MetaJSON, c.CodeTemplate, c.FetchedAt)
	return err
}

// PracticeDailyCache is LeetCode's problem of the day for one (Beijing) date. Regenerable: cache.db.
type PracticeDailyCache struct {
	Date      string
	Slug      string
	PaidOnly  bool
	FetchedAt int64
}

func (s *Store) GetPracticeDailyCache(date string) (*PracticeDailyCache, error) {
	if s.cacheDB == nil {
		return nil, ErrNotFound
	}
	d := PracticeDailyCache{Date: date}
	err := s.cacheDB.QueryRow(`SELECT slug, paid_only, fetched_at FROM practice_daily WHERE date=?`, date).Scan(&d.Slug, &d.PaidOnly, &d.FetchedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &d, err
}

func (s *Store) SavePracticeDailyCache(d PracticeDailyCache) error {
	if s.cacheDB == nil {
		return nil
	}
	_, err := s.cacheDB.Exec(`
		INSERT INTO practice_daily (date, slug, paid_only, fetched_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(date) DO UPDATE SET slug=excluded.slug, paid_only=excluded.paid_only, fetched_at=excluded.fetched_at
	`, d.Date, d.Slug, d.PaidOnly, d.FetchedAt)
	return err
}

func (s *Store) GetPracticeSolutionsCache(slug string) (string, int64, error) {
	if s.cacheDB == nil {
		return "", 0, ErrNotFound
	}
	var raw string
	var at int64
	err := s.cacheDB.QueryRow(`SELECT items_json, fetched_at FROM practice_solutions WHERE slug=?`, slug).Scan(&raw, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, ErrNotFound
	}
	return raw, at, err
}

func (s *Store) SavePracticeSolutionsCache(slug, itemsJSON string) error {
	if s.cacheDB == nil {
		return nil
	}
	_, err := s.cacheDB.Exec(`
		INSERT INTO practice_solutions (slug, items_json, fetched_at) VALUES (?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET items_json=excluded.items_json, fetched_at=excluded.fetched_at
	`, slug, itemsJSON, time.Now().UTC().Unix())
	return err
}

func (s *Store) SavePracticeRunCache(slug, resultJSON string) error {
	if s.cacheDB == nil {
		return nil
	}
	_, err := s.cacheDB.Exec(`
		INSERT INTO practice_runs (slug, result_json, ran_at) VALUES (?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET result_json=excluded.result_json, ran_at=excluded.ran_at
	`, slug, resultJSON, time.Now().UTC().Unix())
	return err
}
