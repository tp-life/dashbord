package store

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Everything in this file lives in cache.db and is NEVER synced: rankings, source health, read marks
// and AI output are per-device and can be produced again.

// HotSourceState is the sampling state of one source. It survives restarts so they do not refetch
// every source.
type HotSourceState struct {
	Source        string `json:"-"`
	BaselineAt    int64  `json:"-"` // first sample after the source was added or down for long; its items are not "new"
	LastAttemptAt int64  `json:"last_attempt_at"`
	LastOKAt      int64  `json:"last_ok_at"` // equals last_seen of the items on the list right now
	LastError     string `json:"last_error,omitempty"`
	ItemCount     int    `json:"item_count"`
}

// hotBaselineGap: after a source was silent this long, its next list is a new baseline.
const hotBaselineGap = 6 * 3600

// bootstrapHotSourceState derives states from items cached before hot_source_state existed.
func (s *Store) bootstrapHotSourceState() error {
	_, err := s.cacheDB.Exec(`
		INSERT OR IGNORE INTO hot_source_state (source, baseline_at, last_attempt_at, last_ok_at, last_error, item_count)
		SELECT i.source, MIN(i.first_seen), m.ts, m.ts, '', SUM(i.last_seen = m.ts)
		FROM hot_items i JOIN (SELECT source, MAX(last_seen) ts FROM hot_items GROUP BY source) m ON m.source = i.source
		GROUP BY i.source`)
	return err
}

func (s *Store) ListHotSourceStates() (map[string]HotSourceState, error) {
	out := map[string]HotSourceState{}
	if s.cacheDB == nil {
		return out, nil
	}
	if err := s.bootstrapHotSourceState(); err != nil {
		return out, err
	}
	rows, err := s.cacheDB.Query(`SELECT source, baseline_at, last_attempt_at, last_ok_at, last_error, item_count FROM hot_source_state`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var st HotSourceState
		if err := rows.Scan(&st.Source, &st.BaselineAt, &st.LastAttemptAt, &st.LastOKAt, &st.LastError, &st.ItemCount); err != nil {
			return out, err
		}
		out[st.Source] = st
	}
	return out, rows.Err()
}

// RecordHotFetchOK notes a successful sample taken at ts.
func (s *Store) RecordHotFetchOK(source string, ts int64, count int) error {
	if s.cacheDB == nil {
		return nil
	}
	_, err := s.cacheDB.Exec(`
		INSERT INTO hot_source_state (source, baseline_at, last_attempt_at, last_ok_at, last_error, item_count) VALUES (?, ?, ?, ?, '', ?)
		ON CONFLICT(source) DO UPDATE SET
			baseline_at=CASE WHEN excluded.last_ok_at - hot_source_state.last_ok_at > ? THEN excluded.last_ok_at ELSE hot_source_state.baseline_at END,
			last_attempt_at=excluded.last_attempt_at, last_ok_at=excluded.last_ok_at, last_error='', item_count=excluded.item_count`,
		source, ts, ts, ts, count, hotBaselineGap)
	return err
}

// RecordHotFetchError notes a failed attempt and keeps the last good sample.
func (s *Store) RecordHotFetchError(source string, ts int64, msg string) error {
	if s.cacheDB == nil {
		return nil
	}
	_, err := s.cacheDB.Exec(`
		INSERT INTO hot_source_state (source, baseline_at, last_attempt_at, last_ok_at, last_error, item_count) VALUES (?, 0, ?, 0, ?, 0)
		ON CONFLICT(source) DO UPDATE SET last_attempt_at=excluded.last_attempt_at, last_error=excluded.last_error`,
		source, ts, msg)
	return err
}

// SetHotClusterIDs stores the cluster each item belongs to.
func (s *Store) SetHotClusterIDs(byItem map[string]string) error {
	if s.cacheDB == nil || len(byItem) == 0 {
		return nil
	}
	tx, err := s.cacheDB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, cid := range byItem {
		if _, err := tx.Exec(`UPDATE hot_items SET cluster_id=? WHERE id=?`, cid, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListHotClusterItems returns the items of a cluster, on the lists or not. Items sampled before
// clusters were stored are found by their own ID.
func (s *Store) ListHotClusterItems(id string) ([]HotItem, error) {
	return s.queryHotItems(`WHERE cluster_id=? OR id=? ORDER BY last_seen DESC, last_rank ASC`, id, id)
}

// ListHotItemSamples returns the samples of the given items since sinceUnix, oldest first.
func (s *Store) ListHotItemSamples(ids []string, sinceUnix int64) (map[string][]HotSample, error) {
	out := map[string][]HotSample{}
	if s.cacheDB == nil || len(ids) == 0 {
		return out, nil
	}
	args := []any{sinceUnix}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.cacheDB.Query(`SELECT item_id, ts, rank, heat FROM hot_samples WHERE ts >= ? AND item_id IN (?`+strings.Repeat(",?", len(ids)-1)+`) ORDER BY ts ASC`, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var sp HotSample
		if err := rows.Scan(&sp.ItemID, &sp.TS, &sp.Rank, &sp.Heat); err != nil {
			return out, err
		}
		out[sp.ItemID] = append(out[sp.ItemID], sp)
	}
	return out, rows.Err()
}

// SearchHotItems finds cached items, on the lists or not, whose title contains every word of q.
func (s *Store) SearchHotItems(q string, limit int) ([]HotItem, error) {
	var conds []string
	var args []any
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	for _, w := range strings.Fields(q) {
		conds = append(conds, `title LIKE ? ESCAPE '\'`)
		args = append(args, "%"+esc.Replace(w)+"%")
	}
	if len(conds) == 0 {
		return []HotItem{}, nil
	}
	args = append(args, limit)
	return s.queryHotItems(`WHERE `+strings.Join(conds, " AND ")+` ORDER BY last_seen DESC, last_rank ASC LIMIT ?`, args...)
}

// HotDayStat summarizes the samples of one item inside a time range.
type HotDayStat struct {
	BestRank int
	MaxHeat  float64
	FirstTS  int64
	LastTS   int64
}

// ListHotItemsBetween returns the items sampled in [from, to) with their stats for that range.
func (s *Store) ListHotItemsBetween(from, to int64) ([]HotItem, map[string]HotDayStat, error) {
	stats := map[string]HotDayStat{}
	if s.cacheDB == nil {
		return nil, stats, nil
	}
	rows, err := s.cacheDB.Query(`SELECT item_id, MIN(rank), MAX(heat), MIN(ts), MAX(ts) FROM hot_samples WHERE ts >= ? AND ts < ? GROUP BY item_id`, from, to)
	if err != nil {
		return nil, stats, err
	}
	for rows.Next() {
		var id string
		var st HotDayStat
		if err := rows.Scan(&id, &st.BestRank, &st.MaxHeat, &st.FirstTS, &st.LastTS); err != nil {
			rows.Close()
			return nil, stats, err
		}
		stats[id] = st
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, stats, err
	}
	all, err := s.queryHotItems(`WHERE last_seen >= ? AND first_seen < ?`, from, to)
	if err != nil {
		return nil, stats, err
	}
	out := all[:0]
	for _, it := range all {
		if _, ok := stats[it.ID]; ok {
			out = append(out, it)
		}
	}
	return out, stats, nil
}

// OldestHotSample returns the time of the oldest sample kept, or 0.
func (s *Store) OldestHotSample() int64 {
	if s.cacheDB == nil {
		return 0
	}
	var ts int64
	_ = s.cacheDB.QueryRow(`SELECT COALESCE(MIN(ts), 0) FROM hot_samples`).Scan(&ts)
	return ts
}

// MarkHotSeen marks items as read. Marks belong to items, so they survive any regrouping.
func (s *Store) MarkHotSeen(itemIDs ...string) error {
	if s.cacheDB == nil || len(itemIDs) == 0 {
		return nil
	}
	tx, err := s.cacheDB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Unix()
	for _, id := range itemIDs {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO hot_seen (item_id, seen_at) VALUES (?, ?)`, id, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListHotMerges returns item ID → group ID of the AI merges in effect.
func (s *Store) ListHotMerges() (map[string]string, error) {
	out := map[string]string{}
	if s.cacheDB == nil {
		return out, nil
	}
	rows, err := s.cacheDB.Query(`SELECT item_id, group_id FROM hot_merges`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, g string
		if err := rows.Scan(&id, &g); err != nil {
			return out, err
		}
		out[id] = g
	}
	return out, rows.Err()
}

// SaveHotMerges adds AI merges (item ID → group ID).
func (s *Store) SaveHotMerges(byItem map[string]string) error {
	if s.cacheDB == nil || len(byItem) == 0 {
		return nil
	}
	tx, err := s.cacheDB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Unix()
	for id, g := range byItem {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO hot_merges (item_id, group_id, created_at) VALUES (?, ?, ?)`, id, g, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ClearHotMerges undoes every AI merge.
func (s *Store) ClearHotMerges() error {
	if s.cacheDB == nil {
		return nil
	}
	_, err := s.cacheDB.Exec(`DELETE FROM hot_merges`)
	return err
}

func (s *Store) queryHotItems(where string, args ...any) ([]HotItem, error) {
	out := []HotItem{}
	if s.cacheDB == nil {
		return out, nil
	}
	rows, err := s.cacheDB.Query(`SELECT id, source, title, url, canonical_url, desc, extra, first_seen, last_seen, last_rank, last_heat, cluster_id FROM hot_items `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var it HotItem
		var extra string
		if err := rows.Scan(&it.ID, &it.Source, &it.Title, &it.URL, &it.CanonicalURL, &it.Desc, &extra, &it.FirstSeen, &it.LastSeen, &it.LastRank, &it.LastHeat, &it.ClusterID); err != nil {
			return nil, err
		}
		if extra != "" && extra != "{}" {
			_ = json.Unmarshal([]byte(extra), &it.Extra)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// PruneHotCache drops cached rows older than the retention period.
func (s *Store) PruneHotCache(retentionDays int) error {
	if s.cacheDB == nil {
		return nil
	}
	if retentionDays <= 0 {
		retentionDays = 7
	}
	cut := time.Now().UTC().AddDate(0, 0, -retentionDays).Unix()
	var errs []error
	for _, q := range []string{
		`DELETE FROM hot_samples WHERE ts < ?`,
		`DELETE FROM hot_items WHERE last_seen < ?`,
		`DELETE FROM hot_ai WHERE created_at < ?`,
		// A read mark lives as long as its item: a topic can stay listed longer than the retention.
		`DELETE FROM hot_seen WHERE seen_at < ? AND item_id NOT IN (SELECT id FROM hot_items)`,
		`DELETE FROM hot_merges WHERE created_at < ? AND item_id NOT IN (SELECT id FROM hot_items)`,
	} {
		if _, err := s.cacheDB.Exec(q, cut); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
