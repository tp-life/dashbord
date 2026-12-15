package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// CodelabQuizItem is one question of a quiz with the reader's last answer.
type CodelabQuizItem struct {
	Question  string `json:"question"`
	KeyPoints string `json:"key_points"`
	Answer    string `json:"answer"`
	Verdict   string `json:"verdict"` // good | partial | poor; empty before grading or when unknown
	Feedback  string `json:"feedback"`
	GradedAt  int64  `json:"graded_at"`
}

// CodelabQuiz is the latest comprehension quiz of one file (synced as codelab/quiz).
// ID is deterministic UUIDv5("codelab-quiz", repoID, file): a new quiz replaces the previous one.
type CodelabQuiz struct {
	ID        string            `json:"id"`
	RepoID    string            `json:"repo_id"`
	Commit    string            `json:"commit"`
	File      string            `json:"file"`
	Items     []CodelabQuizItem `json:"items"`
	CreatedAt int64             `json:"created_at"`
}

func CodelabQuizID(repoID, file string) string {
	return SyncDeterministicUUID5("codelab-quiz", repoID, file)
}

const codelabQuizSchema = `
CREATE TABLE IF NOT EXISTS codelab_quizzes (
	id         TEXT PRIMARY KEY,
	repo_id    TEXT NOT NULL,
	commit_sha TEXT NOT NULL DEFAULT '',
	file       TEXT NOT NULL,
	items_json TEXT NOT NULL DEFAULT '[]',
	created_at INTEGER NOT NULL
);`

func (s *Store) SaveCodelabQuiz(q CodelabQuiz) (*CodelabQuiz, error) {
	q.ID = CodelabQuizID(q.RepoID, q.File)
	if q.CreatedAt == 0 {
		q.CreatedAt = time.Now().UTC().Unix()
	}
	if err := s.SyncUpsertCodelabQuiz(q); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModCodelab, "quiz", q.ID, false)
	return &q, nil
}

func (s *Store) SyncUpsertCodelabQuiz(q CodelabQuiz) error {
	if q.Items == nil {
		q.Items = []CodelabQuizItem{}
	}
	raw, err := json.Marshal(q.Items)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO codelab_quizzes (id, repo_id, commit_sha, file, items_json, created_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET commit_sha=excluded.commit_sha, items_json=excluded.items_json, created_at=excluded.created_at
	`, q.ID, q.RepoID, q.Commit, q.File, string(raw), q.CreatedAt)
	return err
}

func (s *Store) SyncDeleteCodelabQuiz(id string) error {
	_, err := s.db.Exec(`DELETE FROM codelab_quizzes WHERE id=?`, id)
	return err
}

func scanCodelabQuiz(scan func(...any) error) (CodelabQuiz, error) {
	var q CodelabQuiz
	var raw string
	if err := scan(&q.ID, &q.RepoID, &q.Commit, &q.File, &raw, &q.CreatedAt); err != nil {
		return q, err
	}
	_ = json.Unmarshal([]byte(raw), &q.Items)
	if q.Items == nil {
		q.Items = []CodelabQuizItem{}
	}
	return q, nil
}

// ListCodelabQuizzes lists the quizzes of one repository, or all with an empty repoID.
func (s *Store) ListCodelabQuizzes(repoID string) ([]CodelabQuiz, error) {
	rows, err := s.db.Query(`SELECT id, repo_id, commit_sha, file, items_json, created_at FROM codelab_quizzes
		WHERE ?='' OR repo_id=? ORDER BY created_at DESC, id`, repoID, repoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CodelabQuiz{}
	for rows.Next() {
		q, err := scanCodelabQuiz(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (s *Store) GetCodelabQuiz(id string) (*CodelabQuiz, error) {
	q, err := scanCodelabQuiz(s.db.QueryRow(`SELECT id, repo_id, commit_sha, file, items_json, created_at FROM codelab_quizzes WHERE id=?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &q, nil
}
