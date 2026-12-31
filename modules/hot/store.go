package hot

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	wbmodule "github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
)

// ErrNotFound is returned when a requested hot source, keyword, or cached AI entry does not exist.
var ErrNotFound = errors.New("not found")

const (
	SyncModHot     = "hot"
	TypeHotChanged = "hot.changed"

	hotSettingsKey = "hot"
	hotBaselineGap = 6 * 3600
)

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
	return wbstore.SyncDeterministicUUID5("hot-keyword", strings.TrimSpace(kind), strings.ToLower(strings.TrimSpace(word)))
}

// HotItem is a cached trending entry (local cache, NEVER synced).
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

// HotSample is one rank/heat observation of a HotItem (local cache, NEVER synced).
type HotSample struct {
	ItemID string  `json:"item_id"`
	TS     int64   `json:"ts"`
	Rank   int     `json:"rank"`
	Heat   float64 `json:"heat"`
}

// HotAIEntry is a cached AI explanation or HN comments summary (local cache, NEVER synced).
type HotAIEntry struct {
	TargetID  string `json:"target_id"`
	Kind      string `json:"kind"` // why | comments
	Content   string `json:"content"`
	Model     string `json:"model"`
	CreatedAt int64  `json:"created_at"`
}

// HotSourceState is the sampling state of one source.
type HotSourceState struct {
	Source        string `json:"-"`
	BaselineAt    int64  `json:"-"`
	LastAttemptAt int64  `json:"last_attempt_at"`
	LastOKAt      int64  `json:"last_ok_at"`
	LastError     string `json:"last_error,omitempty"`
	ItemCount     int    `json:"item_count"`
}

// HotDayStat summarizes the samples of one item inside a time range.
type HotDayStat struct {
	BestRank int
	MaxHeat  float64
	FirstTS  int64
	LastTS   int64
}

// Migrations returns module-scoped SQLite migrations strictly within the `hot_*` namespace.
func Migrations() []wbmodule.Migration {
	return []wbmodule.Migration{
		{
			Version: 1,
			UpSQL: `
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
`,
			// Regenerable caches (cache.db in the flagship; see module.Migration.CacheUpSQL).
			CacheUpSQL: `
CREATE TABLE IF NOT EXISTS hot_items (
	id            TEXT PRIMARY KEY,
	source        TEXT NOT NULL,
	title         TEXT NOT NULL,
	url           TEXT NOT NULL DEFAULT '',
	canonical_url TEXT NOT NULL DEFAULT '',
	desc          TEXT NOT NULL DEFAULT '',
	extra         TEXT NOT NULL DEFAULT '{}',
	first_seen    INTEGER NOT NULL,
	last_seen     INTEGER NOT NULL,
	last_rank     INTEGER NOT NULL,
	last_heat     REAL NOT NULL DEFAULT 0,
	cluster_id    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_hot_items_source ON hot_items(source, last_rank);
CREATE INDEX IF NOT EXISTS idx_hot_items_seen ON hot_items(last_seen);
CREATE INDEX IF NOT EXISTS idx_hot_items_cluster ON hot_items(cluster_id);
CREATE TABLE IF NOT EXISTS hot_samples (
	item_id TEXT NOT NULL,
	ts      INTEGER NOT NULL,
	rank    INTEGER NOT NULL,
	heat    REAL NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_hot_samples_item ON hot_samples(item_id, ts);
CREATE INDEX IF NOT EXISTS idx_hot_samples_ts ON hot_samples(ts);
CREATE TABLE IF NOT EXISTS hot_clusters (
	id          TEXT PRIMARY KEY,
	rep_item_id TEXT NOT NULL,
	title       TEXT NOT NULL,
	platforms   TEXT NOT NULL DEFAULT '[]',
	first_seen  INTEGER NOT NULL,
	last_seen   INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS hot_ai (
	target_id  TEXT NOT NULL,
	kind       TEXT NOT NULL,
	content    TEXT NOT NULL,
	model      TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	PRIMARY KEY(target_id, kind)
);
CREATE TABLE IF NOT EXISTS hot_seen (
	item_id TEXT PRIMARY KEY,
	seen_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS hot_source_state (
	source          TEXT PRIMARY KEY,
	baseline_at     INTEGER NOT NULL DEFAULT 0,
	last_attempt_at INTEGER NOT NULL DEFAULT 0,
	last_ok_at      INTEGER NOT NULL DEFAULT 0,
	last_error      TEXT NOT NULL DEFAULT '',
	item_count      INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS hot_merges (
	item_id    TEXT PRIMARY KEY,
	group_id   TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
`,
		},
	}
}

type Store struct {
	wb *wbstore.Store
}

func NewStore(wb *wbstore.Store) *Store { return &Store{wb: wb} }

func (s *Store) DB() *sql.DB { return s.wb.DB() }

func (s *Store) cacheDB() *sql.DB {
	if s.wb != nil && s.wb.CacheDB() != nil {
		return s.wb.CacheDB()
	}
	return s.wb.DB()
}

func (s *Store) RecordSyncChange(module, entityType, entityID string, deleted bool) {
	if s != nil && s.wb != nil {
		_ = s.wb.RecordSyncChange(module, entityType, entityID, deleted)
	}
}

func (s *Store) GetSyncState(module, entityType, entityID string) (*wbstore.SyncState, error) {
	if s == nil || s.wb == nil {
		return nil, nil
	}
	return s.wb.GetSyncState(module, entityType, entityID)
}

// ---------------------------------------------------------------- Keyword Matching

func HotKeywordMatch(title, word string) bool {
	t, w := strings.ToLower(title), strings.ToLower(strings.TrimSpace(word))
	if w == "" {
		return false
	}
	first, _ := utf8.DecodeRuneInString(w)
	last, _ := utf8.DecodeLastRuneInString(w)
	for off := 0; off <= len(t)-len(w); {
		i := strings.Index(t[off:], w)
		if i < 0 {
			return false
		}
		i += off
		before, _ := utf8.DecodeLastRuneInString(t[:i])
		after, _ := utf8.DecodeRuneInString(t[i+len(w):])
		if !(i > 0 && sameWord(before, first)) && !(i+len(w) < len(t) && sameWord(last, after)) {
			return true
		}
		_, size := utf8.DecodeRuneInString(t[i:])
		off = i + size
	}
	return false
}

func sameWord(a, b rune) bool {
	letter := func(r rune) bool {
		return unicode.IsLetter(r) && !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana)
	}
	return letter(a) && letter(b) || unicode.IsDigit(a) && unicode.IsDigit(b)
}

func HotWords(list []HotKeyword) (watch, block []string) {
	for _, k := range list {
		if k.Kind == "block" {
			block = append(block, k.Word)
		} else {
			watch = append(watch, k.Word)
		}
	}
	return watch, block
}

func HotMatches(title string, words []string) []string {
	var out []string
	for _, w := range words {
		if HotKeywordMatch(title, w) {
			out = append(out, w)
		}
	}
	return out
}

// ---------------------------------------------------------------- Hot Sources (synced)

func (s *Store) ListHotSources() ([]HotSourceConfig, error) {
	rows, err := s.wb.DB().Query(`SELECT id, enabled, sort, interval_s, options, updated_at FROM hot_sources ORDER BY sort ASC, id ASC`)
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
	err := s.wb.DB().QueryRow(`SELECT id, enabled, sort, interval_s, options, updated_at FROM hot_sources WHERE id=?`, id).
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
	_, err := s.wb.DB().Exec(`
		INSERT INTO hot_sources (id, enabled, sort, interval_s, options, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			enabled=excluded.enabled, sort=excluded.sort, interval_s=excluded.interval_s,
			options=excluded.options, updated_at=excluded.updated_at
	`, c.ID, en, c.Sort, c.IntervalS, c.Options, c.UpdatedAt)
	return err
}

func (s *Store) SyncDeleteHotSource(id string) error {
	_, err := s.wb.DB().Exec(`DELETE FROM hot_sources WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- Hot Keywords (synced)

func (s *Store) ListHotKeywords() ([]HotKeyword, error) {
	rows, err := s.wb.DB().Query(`SELECT id, word, kind, created_at, updated_at FROM hot_keywords ORDER BY kind ASC, created_at DESC`)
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
	err := s.wb.DB().QueryRow(`SELECT id, word, kind, created_at, updated_at FROM hot_keywords WHERE id=?`, id).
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
	_, err := s.wb.DB().Exec(`
		INSERT INTO hot_keywords (id, word, kind, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET word=excluded.word, kind=excluded.kind, updated_at=excluded.updated_at
	`, k.ID, k.Word, k.Kind, k.CreatedAt, k.UpdatedAt)
	return err
}

func (s *Store) SyncDeleteHotKeyword(id string) error {
	_, err := s.wb.DB().Exec(`DELETE FROM hot_keywords WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- Hot Settings (synced)

func (s *Store) GetHotSettings() (HotSettings, error) {
	cfg := DefaultHotSettings()
	raw, ok, err := s.wb.GetSetting(hotSettingsKey)
	if err != nil {
		return cfg, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return DefaultHotSettings(), nil
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultHotSettings(), err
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
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.wb.SyncPutSetting(hotSettingsKey, string(raw))
}

// ---------------------------------------------------------------- Local Cache operations (NEVER synced)

func (s *Store) UpsertHotItemsAndSamples(items []HotItem, ts int64) error {
	cdb := s.cacheDB()
	if cdb == nil || len(items) == 0 {
		return nil
	}
	tx, err := cdb.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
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
	return s.queryHotItems(`WHERE last_seen >= ? ORDER BY last_seen DESC, last_rank ASC`, sinceUnix)
}

func (s *Store) ListHotSamplesSince(sinceUnix int64) (map[string][]HotSample, error) {
	out := map[string][]HotSample{}
	cdb := s.cacheDB()
	if cdb == nil {
		return out, nil
	}
	rows, err := cdb.Query(`SELECT item_id, ts, rank, heat FROM hot_samples WHERE ts >= ? ORDER BY ts ASC`, sinceUnix)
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
	cdb := s.cacheDB()
	if cdb == nil {
		return nil, ErrNotFound
	}
	var e HotAIEntry
	err := cdb.QueryRow(`SELECT target_id, kind, content, model, created_at FROM hot_ai WHERE target_id=? AND kind=?`, targetID, kind).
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
	cdb := s.cacheDB()
	if cdb == nil {
		return nil
	}
	if e.CreatedAt == 0 {
		e.CreatedAt = time.Now().UTC().Unix()
	}
	_, err := cdb.Exec(`
		INSERT INTO hot_ai (target_id, kind, content, model, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(target_id, kind) DO UPDATE SET content=excluded.content, model=excluded.model, created_at=excluded.created_at
	`, e.TargetID, e.Kind, e.Content, e.Model, e.CreatedAt)
	return err
}

func (s *Store) ListHotSeen() (map[string]bool, error) {
	out := map[string]bool{}
	cdb := s.cacheDB()
	if cdb == nil {
		return out, nil
	}
	rows, err := cdb.Query(`SELECT item_id FROM hot_seen`)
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

func (s *Store) bootstrapHotSourceState() error {
	_, err := s.cacheDB().Exec(`
		INSERT OR IGNORE INTO hot_source_state (source, baseline_at, last_attempt_at, last_ok_at, last_error, item_count)
		SELECT i.source, MIN(i.first_seen), m.ts, m.ts, '', SUM(i.last_seen = m.ts)
		FROM hot_items i JOIN (SELECT source, MAX(last_seen) ts FROM hot_items GROUP BY source) m ON m.source = i.source
		GROUP BY i.source`)
	return err
}

func (s *Store) ListHotSourceStates() (map[string]HotSourceState, error) {
	out := map[string]HotSourceState{}
	cdb := s.cacheDB()
	if cdb == nil {
		return out, nil
	}
	if err := s.bootstrapHotSourceState(); err != nil {
		return out, err
	}
	rows, err := cdb.Query(`SELECT source, baseline_at, last_attempt_at, last_ok_at, last_error, item_count FROM hot_source_state`)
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

func (s *Store) RecordHotFetchOK(source string, ts int64, count int) error {
	cdb := s.cacheDB()
	if cdb == nil {
		return nil
	}
	_, err := cdb.Exec(`
		INSERT INTO hot_source_state (source, baseline_at, last_attempt_at, last_ok_at, last_error, item_count) VALUES (?, ?, ?, ?, '', ?)
		ON CONFLICT(source) DO UPDATE SET
			baseline_at=CASE WHEN excluded.last_ok_at - hot_source_state.last_ok_at > ? THEN excluded.last_ok_at ELSE hot_source_state.baseline_at END,
			last_attempt_at=excluded.last_attempt_at, last_ok_at=excluded.last_ok_at, last_error='', item_count=excluded.item_count`,
		source, ts, ts, ts, count, hotBaselineGap)
	return err
}

func (s *Store) RecordHotFetchError(source string, ts int64, msg string) error {
	cdb := s.cacheDB()
	if cdb == nil {
		return nil
	}
	_, err := cdb.Exec(`
		INSERT INTO hot_source_state (source, baseline_at, last_attempt_at, last_ok_at, last_error, item_count) VALUES (?, 0, ?, 0, ?, 0)
		ON CONFLICT(source) DO UPDATE SET last_attempt_at=excluded.last_attempt_at, last_error=excluded.last_error`,
		source, ts, msg)
	return err
}

func (s *Store) SetHotClusterIDs(byItem map[string]string) error {
	cdb := s.cacheDB()
	if cdb == nil || len(byItem) == 0 {
		return nil
	}
	tx, err := cdb.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`UPDATE hot_items SET cluster_id=? WHERE id=? AND cluster_id!=?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for id, cid := range byItem {
		if _, err := stmt.Exec(cid, id, cid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListHotClusterItems(id string) ([]HotItem, error) {
	return s.queryHotItems(`WHERE cluster_id=? OR id=? ORDER BY last_seen DESC, last_rank ASC`, id, id)
}

func (s *Store) ListHotItemSamples(ids []string, sinceUnix int64) (map[string][]HotSample, error) {
	out := map[string][]HotSample{}
	cdb := s.cacheDB()
	if cdb == nil || len(ids) == 0 {
		return out, nil
	}
	args := []any{sinceUnix}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := cdb.Query(`SELECT item_id, ts, rank, heat FROM hot_samples WHERE ts >= ? AND item_id IN (?`+strings.Repeat(",?", len(ids)-1)+`) ORDER BY ts ASC`, args...)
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

func (s *Store) ListHotItemsBetween(from, to int64) ([]HotItem, map[string]HotDayStat, error) {
	stats := map[string]HotDayStat{}
	cdb := s.cacheDB()
	if cdb == nil {
		return nil, stats, nil
	}
	rows, err := cdb.Query(`SELECT item_id, MIN(rank), MAX(heat), MIN(ts), MAX(ts) FROM hot_samples WHERE ts >= ? AND ts < ? GROUP BY item_id`, from, to)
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

func (s *Store) OldestHotSample() int64 {
	cdb := s.cacheDB()
	if cdb == nil {
		return 0
	}
	var ts int64
	_ = cdb.QueryRow(`SELECT COALESCE(MIN(ts), 0) FROM hot_samples`).Scan(&ts)
	return ts
}

func (s *Store) MarkHotSeen(itemIDs ...string) error {
	cdb := s.cacheDB()
	if cdb == nil || len(itemIDs) == 0 {
		return nil
	}
	tx, err := cdb.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UTC().Unix()
	for _, id := range itemIDs {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO hot_seen (item_id, seen_at) VALUES (?, ?)`, id, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListHotMerges() (map[string]string, error) {
	out := map[string]string{}
	cdb := s.cacheDB()
	if cdb == nil {
		return out, nil
	}
	rows, err := cdb.Query(`SELECT item_id, group_id FROM hot_merges`)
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

func (s *Store) SaveHotMerges(byItem map[string]string) error {
	cdb := s.cacheDB()
	if cdb == nil || len(byItem) == 0 {
		return nil
	}
	tx, err := cdb.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UTC().Unix()
	for id, g := range byItem {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO hot_merges (item_id, group_id, created_at) VALUES (?, ?, ?)`, id, g, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ClearHotMerges() error {
	cdb := s.cacheDB()
	if cdb == nil {
		return nil
	}
	_, err := cdb.Exec(`DELETE FROM hot_merges`)
	return err
}

func (s *Store) queryHotItems(where string, args ...any) ([]HotItem, error) {
	out := []HotItem{}
	cdb := s.cacheDB()
	if cdb == nil {
		return out, nil
	}
	rows, err := cdb.Query(`SELECT id, source, title, url, canonical_url, desc, extra, first_seen, last_seen, last_rank, last_heat, cluster_id FROM hot_items `+where, args...)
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

func (s *Store) PruneHotCache(retentionDays int) error {
	cdb := s.cacheDB()
	if cdb == nil {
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
		`DELETE FROM hot_seen WHERE seen_at < ? AND item_id NOT IN (SELECT id FROM hot_items)`,
		`DELETE FROM hot_merges WHERE created_at < ? AND item_id NOT IN (SELECT id FROM hot_items)`,
	} {
		if _, err := cdb.Exec(q, cut); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
