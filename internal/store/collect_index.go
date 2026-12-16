package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// Machine-local collect tables (AGENTS.md 1.1-3, never synced):
//   - collect_snapshot_text(+_fts): plain text of each web snapshot for search. Regenerable.
//   - collect_link_checks: what this device saw when it last requested a link. Reachability depends on
//     this device's network and proxy, so another device must not inherit it.

// collectSnapshotTextMax caps the indexed text of one snapshot (runes).
const collectSnapshotTextMax = 200_000

// Link check results. Reachable links are stored too, so the last check time is known.
const (
	CollectLinkOK      = "ok"
	CollectLinkDead    = "dead"    // 404, 410 or a domain that does not exist
	CollectLinkUnknown = "unknown" // refused, rate limited, server error, timeout: may well still work
)

func (s *Store) migrateCollectIndexes() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS collect_snapshot_text (
	id      INTEGER PRIMARY KEY,
	item_id TEXT NOT NULL UNIQUE,
	gz_hash TEXT NOT NULL,
	body    TEXT NOT NULL
);
CREATE VIRTUAL TABLE IF NOT EXISTS collect_snapshot_fts USING fts5(
	body, content='collect_snapshot_text', content_rowid='id', tokenize='trigram'
);
CREATE TRIGGER IF NOT EXISTS trg_collect_snapshot_text_ai AFTER INSERT ON collect_snapshot_text BEGIN
	INSERT INTO collect_snapshot_fts (rowid, body) VALUES (new.id, new.body);
END;
CREATE TRIGGER IF NOT EXISTS trg_collect_snapshot_text_ad AFTER DELETE ON collect_snapshot_text BEGIN
	INSERT INTO collect_snapshot_fts (collect_snapshot_fts, rowid, body) VALUES ('delete', old.id, old.body);
END;
CREATE TRIGGER IF NOT EXISTS trg_collect_snapshot_text_au AFTER UPDATE ON collect_snapshot_text BEGIN
	INSERT INTO collect_snapshot_fts (collect_snapshot_fts, rowid, body) VALUES ('delete', old.id, old.body);
	INSERT INTO collect_snapshot_fts (rowid, body) VALUES (new.id, new.body);
END;

CREATE TABLE IF NOT EXISTS collect_link_checks (
	item_id    TEXT PRIMARY KEY,
	url_norm   TEXT NOT NULL,
	status     TEXT NOT NULL,
	code       INTEGER NOT NULL DEFAULT 0,
	checked_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_collect_link_checks_status ON collect_link_checks(status);
`)
	return err
}

// snapshotPlainText returns the visible text of a snapshot with whitespace collapsed. Only block
// elements separate words: "<b>Re</b>act" stays one word.
func snapshotPlainText(h string) string {
	z := html.NewTokenizer(strings.NewReader(h))
	var b strings.Builder
	skip := 0
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		switch tt {
		case html.TextToken:
			if skip == 0 {
				b.Write(z.Text())
			}
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "script", "style":
				if tt == html.StartTagToken {
					skip++
				} else if tt == html.EndTagToken && skip > 0 {
					skip--
				}
			case "a", "abbr", "b", "bdi", "cite", "code", "del", "em", "font", "i", "ins", "kbd", "mark", "q", "s", "small", "span", "strong", "sub", "sup", "u", "wbr":
			default:
				b.WriteByte(' ')
			}
		}
	}
	return clipCollect(strings.Join(strings.Fields(b.String()), " "), collectSnapshotTextMax)
}

// indexCollectSnapshot brings the search text of one snapshot up to date (no-op when unchanged).
func (s *Store) indexCollectSnapshot(itemID string) error {
	gz := s.getCollectSnapshotGz(itemID)
	if len(gz) == 0 {
		_, err := s.db.Exec(`DELETE FROM collect_snapshot_text WHERE item_id=?`, itemID)
		return err
	}
	sum := sha256.Sum256(gz)
	hash := hex.EncodeToString(sum[:])
	var have string
	err := s.db.QueryRow(`SELECT gz_hash FROM collect_snapshot_text WHERE item_id=?`, itemID).Scan(&have)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if have == hash {
		return nil
	}
	body, err := gzipDecompress(gz)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO collect_snapshot_text (item_id, gz_hash, body) VALUES (?,?,?)
		ON CONFLICT(item_id) DO UPDATE SET gz_hash=excluded.gz_hash, body=excluded.body`, itemID, hash, snapshotPlainText(body))
	return err
}

// IndexCollectSnapshots indexes the snapshots that have no search text yet (first start after an
// upgrade) and drops text whose snapshot is gone.
func (s *Store) IndexCollectSnapshots() error {
	if _, err := s.db.Exec(`DELETE FROM collect_snapshot_text WHERE item_id NOT IN (SELECT item_id FROM collect_snapshots)`); err != nil {
		return err
	}
	rows, err := s.db.Query(`SELECT item_id FROM collect_snapshots WHERE item_id NOT IN (SELECT item_id FROM collect_snapshot_text)`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var firstErr error
	for _, id := range ids {
		// One damaged snapshot must not keep the others out of the index.
		if err := s.indexCollectSnapshot(id); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// collectSearchWhere builds the condition for free text: every word must match somewhere in the item
// (its fields, tags or snapshot text); a quoted part is one phrase. Words under 3 characters cannot
// use the trigram indexes and fall back to LIKE.
func collectSearchWhere(q string) (where []string, args []any) {
	for _, tok := range splitCollectQuery(q) {
		t := unquoteCollectTerm(tok)
		if t == "" {
			continue
		}
		if utf8.RuneCountInString(t) >= 3 {
			m := `"` + strings.ReplaceAll(t, `"`, `""`) + `"`
			where = append(where, `(id IN (SELECT item_id FROM collect_fts WHERE collect_fts MATCH ?)
				OR id IN (SELECT item_id FROM collect_snapshot_text WHERE id IN (SELECT rowid FROM collect_snapshot_fts WHERE collect_snapshot_fts MATCH ?)))`)
			args = append(args, m, m)
			continue
		}
		like := "%" + collectLikeEscaper.Replace(t) + "%"
		where = append(where, `(title LIKE ? ESCAPE '\' OR content LIKE ? ESCAPE '\' OR note LIKE ? ESCAPE '\' OR url LIKE ? ESCAPE '\' OR source_label LIKE ? ESCAPE '\'
			OR id IN (SELECT it.item_id FROM collect_item_tags it JOIN collect_tags t ON t.id=it.tag_id WHERE t.name LIKE ? ESCAPE '\')
			OR id IN (SELECT item_id FROM collect_snapshot_text WHERE body LIKE ? ESCAPE '\'))`)
		args = append(args, like, like, like, like, like, like, like)
	}
	return where, args
}

// CollectLinkTarget is one distinct link to check with every item that has it.
type CollectLinkTarget struct {
	URL     string
	URLNorm string
	ItemIDs []string
}

// CollectLinkTargets lists the links of the active, unarchived items.
func (s *Store) CollectLinkTargets() ([]CollectLinkTarget, error) {
	rows, err := s.db.Query(`SELECT id, url, url_norm FROM collect_items WHERE url<>'' AND archived=0 AND deleted_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CollectLinkTarget
	at := map[string]int{}
	for rows.Next() {
		var id, u, norm string
		if err := rows.Scan(&id, &u, &norm); err != nil {
			return nil, err
		}
		i, ok := at[norm]
		if !ok {
			i = len(out)
			at[norm] = i
			out = append(out, CollectLinkTarget{URL: u, URLNorm: norm})
		}
		out[i].ItemIDs = append(out[i].ItemIDs, id)
	}
	return out, rows.Err()
}

// SaveCollectLinkCheck stores the result for every item of t (no outbox: machine-local).
func (s *Store) SaveCollectLinkCheck(t CollectLinkTarget, status string, code int) error {
	now := time.Now().UTC()
	for _, id := range t.ItemIDs {
		if _, err := s.db.Exec(`INSERT INTO collect_link_checks (item_id, url_norm, status, code, checked_at) VALUES (?,?,?,?,?)
			ON CONFLICT(item_id) DO UPDATE SET url_norm=excluded.url_norm, status=excluded.status, code=excluded.code, checked_at=excluded.checked_at`,
			id, t.URLNorm, status, code, now); err != nil {
			return err
		}
	}
	return nil
}

// collectLinkCond matches items whose current link has the given check result; a result for a link the
// item no longer has does not count.
const collectLinkCond = `EXISTS (SELECT 1 FROM collect_link_checks c WHERE c.item_id=collect_items.id AND c.url_norm=collect_items.url_norm AND c.status=?)`

// CollectLinkSummary counts the active, unarchived items per check result.
type CollectLinkSummary struct {
	Dead      int        `json:"dead"`
	Unknown   int        `json:"unknown"`
	OK        int        `json:"ok"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
}

// CollectLinkSummary returns the stored results of the last link check.
func (s *Store) CollectLinkSummary() (CollectLinkSummary, error) {
	var out CollectLinkSummary
	rows, err := s.db.Query(`SELECT c.status, c.checked_at FROM collect_link_checks c JOIN collect_items i ON i.id=c.item_id AND i.url_norm=c.url_norm
		WHERE i.archived=0 AND i.deleted_at IS NULL`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var at time.Time
		if err := rows.Scan(&status, &at); err != nil {
			return out, err
		}
		switch status {
		case CollectLinkDead:
			out.Dead++
		case CollectLinkUnknown:
			out.Unknown++
		default:
			out.OK++
		}
		if out.CheckedAt == nil || at.After(*out.CheckedAt) {
			out.CheckedAt = &at
		}
	}
	return out, rows.Err()
}
