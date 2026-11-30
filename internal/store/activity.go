package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Activity is one entry of the workbench activity feed / notification center. Title and Detail
// are user-facing text written by the publisher and never contain credentials.
type Activity struct {
	Seq      int64         `json:"seq"`
	At       time.Time     `json:"at"`
	Type     string        `json:"type"`
	Module   string        `json:"module"`
	Severity string        `json:"severity"`
	Title    string        `json:"title"`
	Detail   string        `json:"detail,omitempty"`
	Link     *ActivityLink `json:"link,omitempty"`
	Read     bool          `json:"read"`
}

// ActivityLink points at a place in the web UI.
type ActivityLink struct {
	Module string `json:"module"`
	Tab    string `json:"tab,omitempty"`
	Ref    string `json:"ref,omitempty"`
}

// ActivityFilter narrows ListActivity. Before > 0 returns entries older than that seq.
type ActivityFilter struct {
	Before   int64
	Limit    int
	Module   string
	Severity string
}

const (
	maxActivityTitle  = 300
	maxActivityDetail = 2000
)

func (s *Store) migrateActivity() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS activity (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	at DATETIME NOT NULL,
	type TEXT NOT NULL,
	module TEXT NOT NULL,
	severity TEXT NOT NULL,
	title TEXT NOT NULL,
	detail TEXT NOT NULL DEFAULT '',
	link TEXT NOT NULL DEFAULT '',
	read_at DATETIME
);
CREATE INDEX IF NOT EXISTS idx_activity_at ON activity(at);
CREATE INDEX IF NOT EXISTS idx_activity_unread ON activity(read_at) WHERE read_at IS NULL;
`)
	return err
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// AddActivity stores a and returns it with Seq set.
func (s *Store) AddActivity(a Activity) (Activity, error) {
	if a.At.IsZero() {
		a.At = time.Now()
	}
	a.At = a.At.UTC()
	a.Title = truncateRunes(strings.TrimSpace(a.Title), maxActivityTitle)
	a.Detail = truncateRunes(strings.TrimSpace(a.Detail), maxActivityDetail)
	link := ""
	if a.Link != nil {
		b, err := json.Marshal(a.Link)
		if err != nil {
			return a, err
		}
		link = string(b)
	}
	res, err := s.db.Exec(`INSERT INTO activity (at, type, module, severity, title, detail, link) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		a.At, a.Type, a.Module, a.Severity, a.Title, a.Detail, link)
	if err != nil {
		return a, err
	}
	a.Seq, err = res.LastInsertId()
	a.Read = false
	return a, err
}

type rowScanner interface{ Scan(dest ...any) error }

func scanActivity(r rowScanner) (Activity, error) {
	var a Activity
	var link string
	var readAt *time.Time
	if err := r.Scan(&a.Seq, &a.At, &a.Type, &a.Module, &a.Severity, &a.Title, &a.Detail, &link, &readAt); err != nil {
		return a, err
	}
	a.Read = readAt != nil
	if link != "" {
		var l ActivityLink
		if json.Unmarshal([]byte(link), &l) == nil {
			a.Link = &l
		}
	}
	return a, nil
}

const activityCols = `seq, at, type, module, severity, title, detail, link, read_at`

func (s *Store) queryActivity(q string, args ...any) ([]Activity, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		a, err := scanActivity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListActivity returns entries newest first.
func (s *Store) ListActivity(f ActivityFilter) ([]Activity, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	var where []string
	var args []any
	if f.Before > 0 {
		where, args = append(where, "seq < ?"), append(args, f.Before)
	}
	if f.Module != "" {
		where, args = append(where, "module = ?"), append(args, f.Module)
	}
	if f.Severity != "" {
		where, args = append(where, "severity = ?"), append(args, f.Severity)
	}
	q := `SELECT ` + activityCols + ` FROM activity`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY seq DESC LIMIT ?"
	return s.queryActivity(q, append(args, f.Limit)...)
}

// ActivityAfter returns up to limit entries with seq > after, oldest first (SSE replay).
func (s *Store) ActivityAfter(after int64, limit int) ([]Activity, error) {
	return s.queryActivity(`SELECT `+activityCols+` FROM activity WHERE seq > ? ORDER BY seq ASC LIMIT ?`, after, limit)
}

// ActivityBounds returns the lowest and highest stored seq (0, 0 when empty).
func (s *Store) ActivityBounds() (min, max int64, err error) {
	err = s.db.QueryRow(`SELECT COALESCE(MIN(seq), 0), COALESCE(MAX(seq), 0) FROM activity`).Scan(&min, &max)
	return
}

// UnreadActivityCount counts entries not yet marked read.
func (s *Store) UnreadActivityCount() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM activity WHERE read_at IS NULL`).Scan(&n)
	return n, err
}

// MarkActivityRead marks entries read: every entry with seq <= upto (when upto > 0) plus ids.
func (s *Store) MarkActivityRead(upto int64, ids []int64) (int64, error) {
	now := time.Now().UTC()
	var total int64
	if upto > 0 {
		res, err := s.db.Exec(`UPDATE activity SET read_at = ? WHERE read_at IS NULL AND seq <= ?`, now, upto)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	if len(ids) > 0 {
		if len(ids) > 500 {
			return total, fmt.Errorf("一次最多标记 500 条")
		}
		ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
		args := []any{now}
		for _, id := range ids {
			args = append(args, id)
		}
		res, err := s.db.Exec(`UPDATE activity SET read_at = ? WHERE read_at IS NULL AND seq IN (`+ph+`)`, args...)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

// ClearActivity deletes every entry. Seq keeps increasing (AUTOINCREMENT) so SSE resume stays valid.
func (s *Store) ClearActivity() error {
	_, err := s.db.Exec(`DELETE FROM activity`)
	return err
}

// PruneActivity deletes entries older than maxAge and keeps at most maxRows newest ones.
func (s *Store) PruneActivity(maxAge time.Duration, maxRows int) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM activity WHERE at < ? OR seq <= (SELECT COALESCE(MAX(seq), 0) - ? FROM activity)`,
		time.Now().Add(-maxAge).UTC(), maxRows)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
