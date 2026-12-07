package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const hotSettingsKey = "hot"

// HotSourceConfig is a persisted user-configured hot radar source (synced).
type HotSourceConfig struct {
	ID        string `json:"id"` // natural key: "hackernews", "reddit:programming", "dailyhot:ithome"
	Enabled   bool   `json:"enabled"`
	Sort      int    `json:"sort"`
	IntervalS int    `json:"interval_s,omitempty"` // 0 = use source default
	Options   string `json:"options,omitempty"`    // JSON object string
	UpdatedAt int64  `json:"updated_at"`
}

// HotKeyword is a watch (highlight) or block (hide) keyword rule (synced).
type HotKeyword struct {
	ID        string `json:"id"` // UUIDv5("hot-keyword", kind, lower(word))
	Word      string `json:"word"`
	Kind      string `json:"kind"` // watch | block
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// HotSettings stores global hot radar preferences (synced under app_settings["hot"]).
type HotSettings struct {
	DefaultView     string `json:"default_view"`      // aggregate | sources
	DefaultCategory string `json:"default_category"`  // all | tech | general
	DailyHotBaseURL string `json:"dailyhot_base_url"` // optional self-hosted DailyHotApi base URL
	RetentionDays   int    `json:"retention_days"`    // default 7
}

// DefaultHotSettings returns sensible defaults.
func DefaultHotSettings() HotSettings {
	return HotSettings{
		DefaultView:     "aggregate",
		DefaultCategory: "all",
		RetentionDays:   7,
	}
}

// HotKeywordSyncID returns the deterministic UUIDv5 entity ID for a hot keyword.
func HotKeywordSyncID(kind, word string) string {
	return SyncDeterministicUUID5("hot-keyword", strings.TrimSpace(kind), strings.ToLower(strings.TrimSpace(word)))
}

// HotItem is a cached trending entry in cache.db (NOT synced).
type HotItem struct {
	ID           string         `json:"id"`
	Source       string         `json:"source"`
	Title        string         `json:"title"`
	URL          string         `json:"url"`
	CanonicalURL string         `json:"canonical_url"`
	Desc         string         `json:"desc"`
	Extra        map[string]any `json:"extra,omitempty"`
	FirstSeen    int64          `json:"first_seen"`
	LastSeen     int64          `json:"last_seen"`
	LastRank     int            `json:"last_rank"`
	LastHeat     float64        `json:"last_heat"`
	ClusterID    string         `json:"cluster_id"`
}

// HotSample is one rank/heat observation of a HotItem in cache.db (NOT synced).
type HotSample struct {
	ItemID string  `json:"item_id"`
	TS     int64   `json:"ts"`
	Rank   int     `json:"rank"`
	Heat   float64 `json:"heat"`
}

// HotAIEntry is a cached AI explanation or HN comments summary in cache.db (NOT synced).
type HotAIEntry struct {
	TargetID  string `json:"target_id"`
	Kind      string `json:"kind"` // why | comments
	Content   string `json:"content"`
	Model     string `json:"model"`
	CreatedAt int64  `json:"created_at"`
}

func (s *Store) migrateHot() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS hot_sources (
	id         TEXT PRIMARY KEY,
	enabled    INTEGER NOT NULL DEFAULT 1,
	sort       INTEGER NOT NULL DEFAULT 0,
	interval_s INTEGER NOT NULL DEFAULT 0,
	options    TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS hot_keywords (
	id         TEXT PRIMARY KEY,
	word       TEXT NOT NULL,
	kind       TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
`)
	return err
}

// ---------------------------------------------------------------- Hot Sources (synced)

func (s *Store) ListHotSources() ([]HotSourceConfig, error) {
	rows, err := s.db.Query(`SELECT id, enabled, sort, interval_s, options, updated_at FROM hot_sources ORDER BY sort ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HotSourceConfig{}
	for rows.Next() {
		var c HotSourceConfig
		var en int
		if err := rows.Scan(&c.ID, &en, &c.Sort, &c.IntervalS, &c.Options, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.Enabled = en != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetHotSource(id string) (*HotSourceConfig, error) {
	var c HotSourceConfig
	var en int
	err := s.db.QueryRow(`SELECT id, enabled, sort, interval_s, options, updated_at FROM hot_sources WHERE id=?`, id).
		Scan(&c.ID, &en, &c.Sort, &c.IntervalS, &c.Options, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	c.Enabled = en != 0
	return &c, nil
}

func (s *Store) UpsertHotSource(c HotSourceConfig) (*HotSourceConfig, error) {
	c.ID = strings.TrimSpace(c.ID)
	if c.ID == "" {
		return nil, errors.New("源 ID 不能为空")
	}
	c.UpdatedAt = time.Now().UTC().Unix()
	if err := s.SyncUpsertHotSource(c); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModHot, "source", c.ID, false)
	return &c, nil
}

func (s *Store) DeleteHotSource(id string) error {
	if err := s.SyncDeleteHotSource(id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModHot, "source", id, true)
	return nil
}

func (s *Store) SyncUpsertHotSource(c HotSourceConfig) error {
	en := 0
	if c.Enabled {
		en = 1
	}
	if c.UpdatedAt == 0 {
		c.UpdatedAt = time.Now().UTC().Unix()
	}
	_, err := s.db.Exec(`
		INSERT INTO hot_sources (id, enabled, sort, interval_s, options, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			enabled=excluded.enabled, sort=excluded.sort, interval_s=excluded.interval_s,
			options=excluded.options, updated_at=excluded.updated_at
	`, c.ID, en, c.Sort, c.IntervalS, c.Options, c.UpdatedAt)
	return err
}

func (s *Store) SyncDeleteHotSource(id string) error {
	_, err := s.db.Exec(`DELETE FROM hot_sources WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- Hot Keywords (synced)

func (s *Store) ListHotKeywords() ([]HotKeyword, error) {
	rows, err := s.db.Query(`SELECT id, word, kind, created_at, updated_at FROM hot_keywords ORDER BY kind ASC, created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HotKeyword{}
	for rows.Next() {
		var k HotKeyword
		if err := rows.Scan(&k.ID, &k.Word, &k.Kind, &k.CreatedAt, &k.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) GetHotKeyword(id string) (*HotKeyword, error) {
	var k HotKeyword
	err := s.db.QueryRow(`SELECT id, word, kind, created_at, updated_at FROM hot_keywords WHERE id=?`, id).
		Scan(&k.ID, &k.Word, &k.Kind, &k.CreatedAt, &k.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &k, nil
}

func (s *Store) AddHotKeyword(word, kind string) (*HotKeyword, error) {
	word = strings.TrimSpace(word)
	if word == "" {
		return nil, errors.New("关键词不能为空")
	}
	if kind != "watch" && kind != "block" {
		kind = "watch"
	}
	now := time.Now().UTC().Unix()
	k := HotKeyword{
		ID:        HotKeywordSyncID(kind, word),
		Word:      word,
		Kind:      kind,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.SyncUpsertHotKeyword(k); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModHot, "keyword", k.ID, false)
	return &k, nil
}

func (s *Store) DeleteHotKeyword(id string) error {
	if err := s.SyncDeleteHotKeyword(id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModHot, "keyword", id, true)
	return nil
}

func (s *Store) SyncUpsertHotKeyword(k HotKeyword) error {
	if k.ID == "" {
		k.ID = HotKeywordSyncID(k.Kind, k.Word)
	}
	now := time.Now().UTC().Unix()
	if k.CreatedAt == 0 {
		k.CreatedAt = now
	}
	if k.UpdatedAt == 0 {
		k.UpdatedAt = now
	}
	_, err := s.db.Exec(`
		INSERT INTO hot_keywords (id, word, kind, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET word=excluded.word, kind=excluded.kind, updated_at=excluded.updated_at
	`, k.ID, k.Word, k.Kind, k.CreatedAt, k.UpdatedAt)
	return err
}

func (s *Store) SyncDeleteHotKeyword(id string) error {
	_, err := s.db.Exec(`DELETE FROM hot_keywords WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- Hot Settings (synced)

func (s *Store) GetHotSettings() (HotSettings, error) {
	cfg := DefaultHotSettings()
	ok, err := s.GetAppSettingJSON(hotSettingsKey, &cfg)
	if err != nil {
		return cfg, err
	}
	if !ok {
		return DefaultHotSettings(), nil
	}
	if cfg.DefaultView != "sources" {
		cfg.DefaultView = "aggregate"
	}
	if cfg.DefaultCategory != "tech" && cfg.DefaultCategory != "general" {
		cfg.DefaultCategory = "all"
	}
	if cfg.RetentionDays <= 0 || cfg.RetentionDays > 30 {
		cfg.RetentionDays = 7
	}
	return cfg, nil
}

func (s *Store) SaveHotSettings(cfg HotSettings) error {
	if err := s.SyncSaveHotSettings(cfg); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModHot, "settings", "hot", false)
	return nil
}

func (s *Store) SyncSaveHotSettings(cfg HotSettings) error {
	if cfg.DefaultView != "sources" {
		cfg.DefaultView = "aggregate"
	}
	if cfg.DefaultCategory != "tech" && cfg.DefaultCategory != "general" {
		cfg.DefaultCategory = "all"
	}
	if cfg.RetentionDays <= 0 || cfg.RetentionDays > 30 {
		cfg.RetentionDays = 7
	}
	cfg.DailyHotBaseURL = strings.TrimRight(strings.TrimSpace(cfg.DailyHotBaseURL), "/")
	return s.SaveAppSettingJSON(hotSettingsKey, cfg)
}

// ---------------------------------------------------------------- cache.db operations (NEVER synced)

func (s *Store) UpsertHotItemsAndSamples(items []HotItem, ts int64) error {
	if s.cacheDB == nil || len(items) == 0 {
		return nil
	}
	tx, err := s.cacheDB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, it := range items {
		extraRaw, _ := json.Marshal(it.Extra)
		if len(extraRaw) == 0 || string(extraRaw) == "null" {
			extraRaw = []byte("{}")
		}
		_, err := tx.Exec(`
			INSERT INTO hot_items (id, source, title, url, canonical_url, desc, extra, first_seen, last_seen, last_rank, last_heat, cluster_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				title=excluded.title, url=excluded.url, canonical_url=excluded.canonical_url,
				desc=CASE WHEN excluded.desc != '' THEN excluded.desc ELSE hot_items.desc END,
				extra=excluded.extra, last_seen=excluded.last_seen,
				last_rank=excluded.last_rank, last_heat=excluded.last_heat
		`, it.ID, it.Source, it.Title, it.URL, it.CanonicalURL, it.Desc, string(extraRaw), ts, ts, it.LastRank, it.LastHeat, it.ClusterID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO hot_samples (item_id, ts, rank, heat) VALUES (?, ?, ?, ?)`, it.ID, ts, it.LastRank, it.LastHeat); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListRecentHotItems(sinceUnix int64) ([]HotItem, error) {
	if s.cacheDB == nil {
		return nil, nil
	}
	rows, err := s.cacheDB.Query(
		`SELECT id, source, title, url, canonical_url, desc, extra, first_seen, last_seen, last_rank, last_heat, cluster_id FROM hot_items WHERE last_seen >= ? ORDER BY last_seen DESC, last_rank ASC`,
		sinceUnix,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HotItem{}
	for rows.Next() {
		var it HotItem
		var extraStr string
		if err := rows.Scan(&it.ID, &it.Source, &it.Title, &it.URL, &it.CanonicalURL, &it.Desc, &extraStr, &it.FirstSeen, &it.LastSeen, &it.LastRank, &it.LastHeat, &it.ClusterID); err != nil {
			return nil, err
		}
		if extraStr != "" && extraStr != "{}" {
			_ = json.Unmarshal([]byte(extraStr), &it.Extra)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) ListHotSamplesSince(sinceUnix int64) (map[string][]HotSample, error) {
	out := map[string][]HotSample{}
	if s.cacheDB == nil {
		return out, nil
	}
	rows, err := s.cacheDB.Query(`SELECT item_id, ts, rank, heat FROM hot_samples WHERE ts >= ? ORDER BY ts ASC`, sinceUnix)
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

func (s *Store) GetHotAI(targetID, kind string, maxAge time.Duration) (*HotAIEntry, error) {
	if s.cacheDB == nil {
		return nil, ErrNotFound
	}
	var e HotAIEntry
	err := s.cacheDB.QueryRow(`SELECT target_id, kind, content, model, created_at FROM hot_ai WHERE target_id=? AND kind=?`, targetID, kind).
		Scan(&e.TargetID, &e.Kind, &e.Content, &e.Model, &e.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if maxAge > 0 && time.Since(time.Unix(e.CreatedAt, 0)) > maxAge {
		return nil, ErrNotFound
	}
	return &e, nil
}

func (s *Store) SaveHotAI(e HotAIEntry) error {
	if s.cacheDB == nil {
		return nil
	}
	if e.CreatedAt == 0 {
		e.CreatedAt = time.Now().UTC().Unix()
	}
	_, err := s.cacheDB.Exec(`
		INSERT INTO hot_ai (target_id, kind, content, model, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(target_id, kind) DO UPDATE SET content=excluded.content, model=excluded.model, created_at=excluded.created_at
	`, e.TargetID, e.Kind, e.Content, e.Model, e.CreatedAt)
	return err
}

func (s *Store) MarkHotSeen(itemID string) error {
	if s.cacheDB == nil {
		return nil
	}
	_, err := s.cacheDB.Exec(`INSERT OR REPLACE INTO hot_seen (item_id, seen_at) VALUES (?, ?)`, itemID, time.Now().UTC().Unix())
	return err
}

func (s *Store) ListHotSeen() (map[string]bool, error) {
	out := map[string]bool{}
	if s.cacheDB == nil {
		return out, nil
	}
	rows, err := s.cacheDB.Query(`SELECT item_id FROM hot_seen`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out[id] = true
		}
	}
	return out, rows.Err()
}

func (s *Store) PruneHotCache(retentionDays int) error {
	if s.cacheDB == nil {
		return nil
	}
	if retentionDays <= 0 {
		retentionDays = 7
	}
	cut := time.Now().UTC().AddDate(0, 0, -retentionDays).Unix()
	_, _ = s.cacheDB.Exec(`DELETE FROM hot_samples WHERE ts < ?`, cut)
	_, _ = s.cacheDB.Exec(`DELETE FROM hot_items WHERE last_seen < ?`, cut)
	_, _ = s.cacheDB.Exec(`DELETE FROM hot_ai WHERE created_at < ?`, cut)
	_, _ = s.cacheDB.Exec(`DELETE FROM hot_seen WHERE seen_at < ?`, cut)
	return nil
}
