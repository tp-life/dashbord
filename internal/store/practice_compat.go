package store

import (
	"errors"
	"time"

	modpractice "github.com/tp-life/dashbord/modules/practice"
)

const (
	DefaultPracticeDeckID = modpractice.DefaultPracticeDeckID
)

type (
	PracticeProblem          = modpractice.PracticeProblem
	PracticeAttempt          = modpractice.PracticeAttempt
	PracticeDraft            = modpractice.PracticeDraft
	PracticeAnswer           = modpractice.PracticeAnswer
	PracticeList             = modpractice.PracticeList
	PracticeInterview        = modpractice.PracticeInterview
	InterviewMessage         = modpractice.InterviewMessage
	PracticeDeck             = modpractice.PracticeDeck
	PracticeCard             = modpractice.PracticeCard
	PracticeCardReview       = modpractice.PracticeCardReview
	PracticeSettings         = modpractice.PracticeSettings
	PracticeLocalSettings    = modpractice.PracticeLocalSettings
	PracticeContentCache     = modpractice.PracticeContentCache
	PracticeDailyCache       = modpractice.PracticeDailyCache
)

func DefaultPracticeSettings() PracticeSettings { return modpractice.DefaultPracticeSettings() }

func mapPracticeErr(err error) error {
	if errors.Is(err, modpractice.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// migratePractice preserves the exact legacy flagship SQLite DDL so SchemaVersion = 27
// and internal/store/testdata/schema_fingerprint.txt remain completely unchanged.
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
	_, _ = s.db.Exec(`INSERT OR IGNORE INTO practice_decks (id, name, suspended, sort, updated_at) VALUES ('default', '默认牌组', 0, 0, ?)`, time.Now().UTC().Unix())
	return nil
}

// PracticeStore returns a standalone *modpractice.Store bound to the flagship Workbench store.
func (s *Store) PracticeStore() *modpractice.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("PracticeStore: " + err.Error())
	}
	return modpractice.NewStore(wb)
}

// ---------- Thin compatibility forwarders to modules/practice ----------

func (s *Store) ListPracticeAttempts(slug string) ([]PracticeAttempt, error) {
	return s.PracticeStore().ListPracticeAttempts(slug)
}
func (s *Store) GetPracticeAttempt(id string) (*PracticeAttempt, error) {
	a, err := s.PracticeStore().GetPracticeAttempt(id)
	return a, mapPracticeErr(err)
}
func (s *Store) CreatePracticeAttempt(a PracticeAttempt) (*PracticeAttempt, error) {
	return s.PracticeStore().CreatePracticeAttempt(a)
}
func (s *Store) SetPracticeAttemptReview(id, review string) error {
	return mapPracticeErr(s.PracticeStore().SetPracticeAttemptReview(id, review))
}
func (s *Store) GetPracticeDraft(slug string) (*PracticeDraft, error) {
	d, err := s.PracticeStore().GetPracticeDraft(slug)
	return d, mapPracticeErr(err)
}
func (s *Store) SavePracticeDraft(slug, code string) error {
	return s.PracticeStore().SavePracticeDraft(slug, code)
}
func (s *Store) SyncDeletePracticeDraft(slug string) error {
	return s.PracticeStore().SyncDeletePracticeDraft(slug)
}
func (s *Store) GetPracticeAnswer(slug string) (*PracticeAnswer, error) {
	a, err := s.PracticeStore().GetPracticeAnswer(slug)
	return a, mapPracticeErr(err)
}
func (s *Store) SavePracticeAnswer(a PracticeAnswer) error {
	return s.PracticeStore().SavePracticeAnswer(a)
}
func (s *Store) ListPracticeInterviews() ([]PracticeInterview, error) {
	return s.PracticeStore().ListPracticeInterviews()
}
func (s *Store) SavePracticeInterview(iv PracticeInterview) (*PracticeInterview, error) {
	return s.PracticeStore().SavePracticeInterview(iv)
}
func (s *Store) AddInterviewMessage(m InterviewMessage) (*InterviewMessage, error) {
	return s.PracticeStore().AddInterviewMessage(m)
}
func (s *Store) ListInterviewMessages(interviewID string) ([]InterviewMessage, error) {
	return s.PracticeStore().ListInterviewMessages(interviewID)
}
func (s *Store) SavePracticeDeck(d PracticeDeck) (*PracticeDeck, error) {
	return s.PracticeStore().SavePracticeDeck(d)
}
func (s *Store) DeletePracticeDeck(id string) error {
	return mapPracticeErr(s.PracticeStore().DeletePracticeDeck(id))
}
func (s *Store) ListPracticeCards(deckID, status string) ([]PracticeCard, error) {
	return s.PracticeStore().ListPracticeCards(deckID, status)
}
func (s *Store) GetPracticeCard(id string) (*PracticeCard, error) {
	c, err := s.PracticeStore().GetPracticeCard(id)
	return c, mapPracticeErr(err)
}
func (s *Store) SavePracticeCard(c PracticeCard) (*PracticeCard, error) {
	return s.PracticeStore().SavePracticeCard(c)
}
func (s *Store) DeletePracticeCard(id string) error {
	return mapPracticeErr(s.PracticeStore().DeletePracticeCard(id))
}
func (s *Store) ListPracticeCardReviews(cardID string) ([]PracticeCardReview, error) {
	return s.PracticeStore().ListPracticeCardReviews(cardID)
}
func (s *Store) AddPracticeCardReview(r PracticeCardReview) (*PracticeCardReview, error) {
	return s.PracticeStore().AddPracticeCardReview(r)
}
func (s *Store) DeletePracticeCardReview(id string) error {
	return mapPracticeErr(s.PracticeStore().DeletePracticeCardReview(id))
}
func (s *Store) GetPracticeSettings() (PracticeSettings, error) {
	return s.PracticeStore().GetPracticeSettings()
}
func (s *Store) SavePracticeSettings(cfg PracticeSettings) error {
	return s.PracticeStore().SavePracticeSettings(cfg)
}
func (s *Store) GetPracticeLocalSettings() (PracticeLocalSettings, error) {
	return s.PracticeStore().GetPracticeLocalSettings()
}
func (s *Store) SavePracticeLocalSettings(cfg PracticeLocalSettings) error {
	return s.PracticeStore().SavePracticeLocalSettings(cfg)
}
