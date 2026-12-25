package market

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	wbmodule "github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
)

// ErrNotFound is returned when a requested market watch entry or price alert does not exist.
var ErrNotFound = errors.New("not found")

const (
	SyncModMarket     = "market"
	TypeMarketChanged = "market.changed"
	TypeMarketAlert   = "market.alert"
	TypeNotesChanged  = "notes.changed"

	// Market boards: A 股, 港股, 美股 and crypto (spot + perpetual contracts).
	MarketBoardCN     = "cn"
	MarketBoardHK     = "hk"
	MarketBoardUS     = "us"
	MarketBoardCrypto = "crypto"

	marketSettingsKey = "market"
	MaxMarketWatch    = 200
	MaxMarketAlerts   = 300

	AlertPriceAbove = "price_above" // price >= value
	AlertPriceBelow = "price_below" // price <= value
	AlertPctAbove   = "pct_above"   // |change %| >= value
	AlertPctUp      = "pct_up"      // change % >= +value
	AlertPctDown    = "pct_down"    // change % <= -value
	AlertFunding    = "funding"     // |funding rate| >= value (percent)

	MaxAlertCooldownMin = 10080 // 7 days
)

type rowScanner interface {
	Scan(dest ...any) error
}

// ValidMarketBoard reports whether b is one of the supported market boards.
func ValidMarketBoard(b string) bool {
	switch b {
	case MarketBoardCN, MarketBoardHK, MarketBoardUS, MarketBoardCrypto:
		return true
	}
	return false
}

// MarketWatch is one starred symbol of the 行情 module.
type MarketWatch struct {
	Ref       string    `json:"ref"`
	Board     string    `json:"board"`
	Name      string    `json:"name"`
	Group     string    `json:"group"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
}

// MarketSettings are the 行情 preferences (one app_settings row).
type MarketSettings struct {
	UpColor     string         `json:"up_color"`
	Ticker      TickerSettings `json:"ticker"`
	CalendarOff bool           `json:"calendar_off"`
}

// TickerSettings configure the site-wide bottom ticker bar.
type TickerSettings struct {
	Hidden       bool     `json:"hidden"`
	Boards       string   `json:"boards"`
	Speed        string   `json:"speed"`
	ShowOnMarket bool     `json:"show_on_market"`
	PctOnly      bool     `json:"pct_only"`
	Groups       []string `json:"groups,omitempty"`
	MoversOnly   bool     `json:"movers_only"`
}

// MarketAlert is a price alert: one-shot by default (CooldownMin == 0), or repeating with a
// minimum cooldown interval in minutes between triggers (CooldownMin > 0).
type MarketAlert struct {
	ID             string     `json:"id"`
	Ref            string     `json:"ref"`
	Name           string     `json:"name"`
	Kind           string     `json:"kind"`
	Value          float64    `json:"value"`
	Note           string     `json:"note"`
	Enabled        bool       `json:"enabled"`
	CooldownMin    int        `json:"cooldown_min,omitempty"`
	TriggeredAt    *time.Time `json:"triggered_at,omitempty"`
	TriggeredPrice float64    `json:"triggered_price,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

// MarketNoteLink represents one row of market_note_links.
type MarketNoteLink struct {
	Ref       string    `json:"ref"`
	NoteID    string    `json:"note_id"`
	CreatedAt time.Time `json:"created_at"`
}

func (v *MarketSettings) normalize() {
	if v.UpColor != "green" {
		v.UpColor = "red"
	}
	v.Ticker.Boards = normalizeTickerBoards(v.Ticker.Boards)
	switch v.Ticker.Speed {
	case "slow", "fast":
	default:
		v.Ticker.Speed = "normal"
	}
	if len(v.Ticker.Groups) > 0 {
		seen := map[string]bool{}
		clean := make([]string, 0, len(v.Ticker.Groups))
		for _, g := range v.Ticker.Groups {
			g = cleanWatchGroup(g)
			if g != "" && !seen[g] {
				seen[g] = true
				clean = append(clean, g)
			}
		}
		v.Ticker.Groups = clean
	}
}

func normalizeTickerBoards(raw string) string {
	raw = strings.TrimSpace(raw)
	switch raw {
	case "", "both", "all":
		return "both"
	case MarketBoardCN, MarketBoardHK, MarketBoardUS, MarketBoardCrypto:
		return raw
	}
	var kept []string
	seen := map[string]bool{}
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(p)
		if ValidMarketBoard(p) && !seen[p] {
			seen[p] = true
			kept = append(kept, p)
		}
	}
	if len(kept) == 0 {
		return "both"
	}
	return strings.Join(kept, ",")
}

func cleanWatchGroup(g string) string {
	g = strings.TrimSpace(g)
	if r := []rune(g); len(r) > 20 {
		g = string(r[:20])
	}
	return g
}

func DefaultMarketSettings() MarketSettings {
	v := MarketSettings{}
	v.normalize()
	return v
}

// Migrations returns module-scoped SQLite migrations strictly within the `market_*` namespace.
func Migrations() []wbmodule.Migration {
	return []wbmodule.Migration{
		{
			Version: 1,
			UpSQL: `
CREATE TABLE IF NOT EXISTS market_watchlist (
	ref TEXT PRIMARY KEY,
	board TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	group_name TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_market_watchlist_board ON market_watchlist(board, sort_order);
CREATE TABLE IF NOT EXISTS market_note_links (
	ref TEXT NOT NULL,
	note_id TEXT NOT NULL,
	created_at DATETIME NOT NULL,
	PRIMARY KEY (ref, note_id)
);
CREATE TABLE IF NOT EXISTS market_alerts (
	id TEXT PRIMARY KEY,
	ref TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	value REAL NOT NULL,
	note TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	triggered_at DATETIME,
	triggered_price REAL NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_market_alerts_ref ON market_alerts(ref);
`,
			UpFunc: func(tx *sql.Tx) error {
				rows, err := tx.Query(`PRAGMA table_info(market_watchlist)`)
				if err != nil {
					return err
				}
				found := false
				for rows.Next() {
					var cid, notnull, pk int
					var name, typ string
					var dflt sql.NullString
					if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil && name == "group_name" {
						found = true
					}
				}
				_ = rows.Close()
				if found {
					return nil
				}
				_, err = tx.Exec(`ALTER TABLE market_watchlist ADD COLUMN group_name TEXT NOT NULL DEFAULT ''`)
				return err
			},
		},
		{
			Version: 2,
			// Repeating alert cooldown column (synced with alert) + local-only AI cache table
			// (regenerable cache in cache.db, explicitly excluded from multi-device sync).
			UpFunc: func(tx *sql.Tx) error {
				rows, err := tx.Query(`PRAGMA table_info(market_alerts)`)
				if err != nil {
					return err
				}
				found := false
				for rows.Next() {
					var cid, notnull, pk int
					var name, typ string
					var dflt sql.NullString
					if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil && name == "cooldown_min" {
						found = true
					}
				}
				_ = rows.Close()
				if found {
					return nil
				}
				_, err = tx.Exec(`ALTER TABLE market_alerts ADD COLUMN cooldown_min INTEGER NOT NULL DEFAULT 0`)
				return err
			},
			CacheUpSQL: `
CREATE TABLE IF NOT EXISTS market_ai_cache (
	ref TEXT PRIMARY KEY,
	text TEXT NOT NULL,
	model TEXT NOT NULL DEFAULT '',
	cached_at DATETIME NOT NULL
);
`,
		},
	}
}

// StoreHooks lets host distributions (such as flagship Dashbord) resolve linked notes from
// the notes module without coupling modules/market to notes SQLite tables.
type StoreHooks struct {
	ListLinkedNotes func(ref string) (any, error)
	NoteCounts      func() (map[string]int, error)
	NoteExists      func(id string) bool
}

type Store struct {
	wb    *wbstore.Store
	hooks StoreHooks
}

func NewStore(wb *wbstore.Store) *Store { return &Store{wb: wb} }

func (s *Store) SetHooks(h StoreHooks) { s.hooks = h }

func (s *Store) DB() *sql.DB { return s.wb.DB() }

func (s *Store) cacheDB() *sql.DB {
	if s == nil || s.wb == nil {
		return nil
	}
	if cdb := s.wb.CacheDB(); cdb != nil {
		return cdb
	}
	return s.wb.DB()
}

// GetAICache loads a regenerable AI analysis cached locally in cache.db (never synced).
func (s *Store) GetAICache(ref string) (text, model string, at time.Time, ok bool) {
	db := s.cacheDB()
	if db == nil {
		return "", "", time.Time{}, false
	}
	err := db.QueryRow(`SELECT text, model, cached_at FROM market_ai_cache WHERE ref=?`, ref).Scan(&text, &model, &at)
	if err != nil {
		return "", "", time.Time{}, false
	}
	return text, model, at, true
}

// SaveAICache stores a regenerable AI analysis in cache.db (never synced).
func (s *Store) SaveAICache(ref, text, model string, at time.Time) {
	db := s.cacheDB()
	if db == nil {
		return
	}
	_, _ = db.Exec(`
		INSERT INTO market_ai_cache(ref, text, model, cached_at) VALUES(?, ?, ?, ?)
		ON CONFLICT(ref) DO UPDATE SET text=excluded.text, model=excluded.model, cached_at=excluded.cached_at
	`, ref, text, model, at.UTC())
}

// PruneAICache removes stale cached AI analyses older than maxAge.
func (s *Store) PruneAICache(maxAge time.Duration) {
	db := s.cacheDB()
	if db == nil {
		return
	}
	_, _ = db.Exec(`DELETE FROM market_ai_cache WHERE cached_at < ?`, time.Now().UTC().Add(-maxAge))
}

func (s *Store) RecordSyncChange(module, entityType, entityID string, deleted bool) {
	if s != nil && s.wb != nil {
		_ = s.wb.RecordSyncChange(module, entityType, entityID, deleted)
	}
}

func placeholders(n int) string {
	if n == 0 {
		return "''"
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func stringsToAny(v []string) []any {
	out := make([]any, len(v))
	for i, s := range v {
		out[i] = s
	}
	return out
}

func timeArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}

// ---------------------------------------------------------------- Watchlist

func (s *Store) ListMarketWatch(board string) ([]MarketWatch, error) {
	q := `SELECT ref, board, name, group_name, sort_order, created_at FROM market_watchlist`
	var args []any
	if board != "" {
		q += ` WHERE board=?`
		args = append(args, board)
	}
	q += ` ORDER BY board, sort_order, created_at`
	rows, err := s.wb.DB().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MarketWatch{}
	for rows.Next() {
		var w MarketWatch
		if err := rows.Scan(&w.Ref, &w.Board, &w.Name, &w.Group, &w.SortOrder, &w.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) GetMarketWatch(ref string) (*MarketWatch, error) {
	var w MarketWatch
	err := s.wb.DB().QueryRow(`SELECT ref, board, name, group_name, sort_order, created_at FROM market_watchlist WHERE ref=?`, ref).
		Scan(&w.Ref, &w.Board, &w.Name, &w.Group, &w.SortOrder, &w.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (s *Store) AddMarketWatch(w MarketWatch) (MarketWatch, error) {
	w.Ref = strings.TrimSpace(w.Ref)
	w.Name = strings.TrimSpace(w.Name)
	w.Group = cleanWatchGroup(w.Group)
	if w.Ref == "" || !ValidMarketBoard(w.Board) {
		return w, errors.New("标的不正确")
	}
	if len([]rune(w.Name)) > 60 {
		w.Name = string([]rune(w.Name)[:60])
	}
	var n, maxOrder int
	if err := s.wb.DB().QueryRow(`SELECT COUNT(*), COALESCE(MAX(sort_order), 0) FROM market_watchlist WHERE board=?`, w.Board).Scan(&n, &maxOrder); err != nil {
		return w, err
	}
	if n >= MaxMarketWatch {
		return w, fmt.Errorf("每个分组最多收藏 %d 个标的", MaxMarketWatch)
	}
	w.SortOrder, w.CreatedAt = maxOrder+1, time.Now().UTC()
	_, err := s.wb.DB().Exec(`INSERT INTO market_watchlist (ref, board, name, group_name, sort_order, created_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(ref) DO NOTHING`, w.Ref, w.Board, w.Name, w.Group, w.SortOrder, w.CreatedAt)
	if err == nil {
		s.RecordSyncChange(SyncModMarket, "watch", w.Ref, false)
	}
	return w, err
}

func (s *Store) SetMarketWatchGroup(ref, group string) error {
	group = cleanWatchGroup(group)
	ref = strings.TrimSpace(ref)
	res, err := s.wb.DB().Exec(`UPDATE market_watchlist SET group_name=? WHERE ref=?`, group, ref)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModMarket, "watch", ref, false)
	return nil
}

func (s *Store) RenameMarketWatchGroup(board, from, to string) error {
	from, to = cleanWatchGroup(from), cleanWatchGroup(to)
	if !ValidMarketBoard(board) || from == "" {
		return errors.New("参数不正确")
	}
	var refs []string
	if rows, qerr := s.wb.DB().Query(`SELECT ref FROM market_watchlist WHERE board=? AND group_name=?`, board, from); qerr == nil {
		for rows.Next() {
			var r string
			if rows.Scan(&r) == nil {
				refs = append(refs, r)
			}
		}
		_ = rows.Close()
	}
	_, err := s.wb.DB().Exec(`UPDATE market_watchlist SET group_name=? WHERE board=? AND group_name=?`, to, board, from)
	if err == nil {
		for _, ref := range refs {
			s.RecordSyncChange(SyncModMarket, "watch", ref, false)
		}
		// Keep TickerSettings.Groups in sync when a group is renamed or dissolved.
		if cfg, serr := s.GetMarketSettings(); serr == nil && len(cfg.Ticker.Groups) > 0 {
			changed := false
			next := make([]string, 0, len(cfg.Ticker.Groups))
			for _, g := range cfg.Ticker.Groups {
				if g == from {
					changed = true
					if to != "" {
						next = append(next, to)
					}
				} else {
					next = append(next, g)
				}
			}
			if changed {
				cfg.Ticker.Groups = next
				_ = s.SaveMarketSettings(cfg)
			}
		}
	}
	return err
}

func (s *Store) RemoveMarketWatch(ref string) error {
	_, err := s.wb.DB().Exec(`DELETE FROM market_watchlist WHERE ref=?`, ref)
	if err == nil {
		s.RecordSyncChange(SyncModMarket, "watch", ref, true)
	}
	return err
}

func (s *Store) ReorderMarketWatch(board string, refs []string) error {
	tx, err := s.wb.DB().Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Collect all existing refs on this board so shifted tail rows also emit sync changes.
	var allRefs []string
	if rows, qerr := tx.Query(`SELECT ref FROM market_watchlist WHERE board=?`, board); qerr == nil {
		for rows.Next() {
			var r string
			if rows.Scan(&r) == nil {
				allRefs = append(allRefs, r)
			}
		}
		_ = rows.Close()
	}
	for i, ref := range refs {
		if _, err := tx.Exec(`UPDATE market_watchlist SET sort_order=? WHERE ref=? AND board=?`, i+1, ref, board); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE market_watchlist SET sort_order=sort_order+? WHERE board=? AND ref NOT IN (`+placeholders(len(refs))+`)`,
		append([]any{len(refs) + 1, board}, stringsToAny(refs)...)...); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	seen := make(map[string]bool, len(allRefs)+len(refs))
	for _, ref := range refs {
		if !seen[ref] {
			seen[ref] = true
			s.RecordSyncChange(SyncModMarket, "watch", ref, false)
		}
	}
	for _, ref := range allRefs {
		if !seen[ref] {
			seen[ref] = true
			s.RecordSyncChange(SyncModMarket, "watch", ref, false)
		}
	}
	return nil
}

func (s *Store) SyncUpsertMarketWatch(w MarketWatch) error {
	if w.CreatedAt.IsZero() {
		w.CreatedAt = time.Now().UTC()
	}
	_, err := s.wb.DB().Exec(`
		INSERT INTO market_watchlist (ref, board, name, group_name, sort_order, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(ref) DO UPDATE SET board=excluded.board, name=excluded.name, group_name=excluded.group_name, sort_order=excluded.sort_order
	`, w.Ref, w.Board, w.Name, w.Group, w.SortOrder, w.CreatedAt.UTC())
	return err
}

func (s *Store) SyncDeleteMarketWatch(ref string) error {
	_, err := s.wb.DB().Exec(`DELETE FROM market_watchlist WHERE ref=?`, ref)
	return err
}

// ---------------------------------------------------------------- Settings

func (s *Store) GetMarketSettings() (MarketSettings, error) {
	out := DefaultMarketSettings()
	raw, found, err := s.wb.GetSealedSetting(marketSettingsKey)
	if err != nil {
		return DefaultMarketSettings(), err
	}
	if found && strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return DefaultMarketSettings(), err
		}
	}
	out.normalize()
	return out, nil
}

func (s *Store) SaveMarketSettings(v MarketSettings) error {
	if err := s.SyncSaveMarketSettings(v); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModMarket, "settings", "market", false)
	return nil
}

func (s *Store) SyncSaveMarketSettings(v MarketSettings) error {
	v.normalize()
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.wb.SyncPutSealedSetting(marketSettingsKey, string(raw))
}

// ---------------------------------------------------------------- Note links

func (s *Store) LinkMarketNote(ref, noteID string) error {
	_, err := s.wb.DB().Exec(`INSERT INTO market_note_links(ref, note_id, created_at) VALUES(?,?,?) ON CONFLICT DO NOTHING`, ref, noteID, time.Now().UTC())
	if err == nil {
		s.RecordSyncChange(SyncModMarket, "note_link", ref+"|"+noteID, false)
	}
	return err
}

func (s *Store) UnlinkMarketNote(ref, noteID string) error {
	_, err := s.wb.DB().Exec(`DELETE FROM market_note_links WHERE ref=? AND note_id=?`, ref, noteID)
	if err == nil {
		s.RecordSyncChange(SyncModMarket, "note_link", ref+"|"+noteID, true)
	}
	return err
}

func (s *Store) ListAllMarketNoteLinks() ([]MarketNoteLink, error) {
	rows, err := s.wb.DB().Query(`SELECT ref, note_id, created_at FROM market_note_links ORDER BY ref, note_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MarketNoteLink{}
	for rows.Next() {
		var l MarketNoteLink
		if err := rows.Scan(&l.Ref, &l.NoteID, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) SyncUpsertMarketNoteLink(ref, noteID string, createdAt time.Time) error {
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	_, err := s.wb.DB().Exec(`INSERT INTO market_note_links (ref, note_id, created_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, ref, noteID, createdAt.UTC())
	return err
}

func (s *Store) SyncDeleteMarketNoteLink(ref, noteID string) error {
	_, err := s.wb.DB().Exec(`DELETE FROM market_note_links WHERE ref=? AND note_id=?`, ref, noteID)
	return err
}

func (s *Store) ListLinkedNotes(ref string) (any, error) {
	if s.hooks.ListLinkedNotes != nil {
		return s.hooks.ListLinkedNotes(ref)
	}
	rows, err := s.wb.DB().Query(`SELECT note_id, created_at FROM market_note_links WHERE ref=? ORDER BY created_at DESC`, ref)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id string
		var at time.Time
		if rows.Scan(&id, &at) == nil {
			out = append(out, map[string]any{"id": id, "created_at": at})
		}
	}
	return out, rows.Err()
}

func (s *Store) MarketNoteCounts() (map[string]int, error) {
	if s.hooks.NoteCounts != nil {
		return s.hooks.NoteCounts()
	}
	return s.rawNoteCounts()
}

// rawNoteCounts counts links per instrument without checking the notes still exist.
func (s *Store) rawNoteCounts() (map[string]int, error) {
	rows, err := s.wb.DB().Query(`SELECT ref, COUNT(*) FROM market_note_links GROUP BY ref`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var ref string
		var n int
		if err := rows.Scan(&ref, &n); err != nil {
			return nil, err
		}
		out[ref] = n
	}
	return out, rows.Err()
}

func (s *Store) NoteExists(id string) bool {
	if s.hooks.NoteExists != nil {
		return s.hooks.NoteExists(id)
	}
	return strings.TrimSpace(id) != ""
}

// ---------------------------------------------------------------- Price alerts

const alertCols = `id, ref, name, kind, value, note, enabled, cooldown_min, triggered_at, triggered_price, created_at`

func scanAlert(r rowScanner) (MarketAlert, error) {
	var a MarketAlert
	var trig sql.NullTime
	err := r.Scan(&a.ID, &a.Ref, &a.Name, &a.Kind, &a.Value, &a.Note, &a.Enabled, &a.CooldownMin, &trig, &a.TriggeredPrice, &a.CreatedAt)
	if trig.Valid {
		t := trig.Time
		a.TriggeredAt = &t
	}
	return a, err
}

func (s *Store) ListMarketAlerts(ref string) ([]MarketAlert, error) {
	q := `SELECT ` + alertCols + ` FROM market_alerts`
	var args []any
	if ref != "" {
		q += ` WHERE ref=?`
		args = append(args, ref)
	}
	q += ` ORDER BY enabled DESC, created_at DESC`
	rows, err := s.wb.DB().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MarketAlert{}
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func validateAlert(a *MarketAlert) error {
	switch a.Kind {
	case AlertPriceAbove, AlertPriceBelow:
		if a.Value <= 0 {
			return errors.New("价格必须大于 0")
		}
	case AlertPctAbove, AlertPctUp, AlertPctDown:
		if a.Value <= 0 || a.Value > 100 {
			return errors.New("涨跌幅需在 0–100% 之间")
		}
	case AlertFunding:
		if a.Value <= 0 || a.Value > 10 {
			return errors.New("资金费率阈值需在 0–10% 之间")
		}
	default:
		return errors.New("未知的提醒类型")
	}
	if a.CooldownMin < 0 || a.CooldownMin > MaxAlertCooldownMin {
		return errors.New("冷却时间需在 0–10080 分钟之间")
	}
	if a.Ref == "" {
		return errors.New("缺少标的")
	}
	a.Note = strings.TrimSpace(a.Note)
	if len([]rune(a.Note)) > 200 {
		return errors.New("备注最多 200 字")
	}
	return nil
}

func (s *Store) SaveMarketAlert(a MarketAlert) (*MarketAlert, error) {
	if err := validateAlert(&a); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if a.ID == "" {
		var n int
		if err := s.wb.DB().QueryRow(`SELECT COUNT(*) FROM market_alerts`).Scan(&n); err != nil {
			return nil, err
		}
		if n >= MaxMarketAlerts {
			return nil, fmt.Errorf("最多 %d 条提醒", MaxMarketAlerts)
		}
		a.ID = uuid.NewString()
		a.CreatedAt = now
		_, err := s.wb.DB().Exec(`INSERT INTO market_alerts(id, ref, name, kind, value, note, enabled, cooldown_min, created_at) VALUES(?,?,?,?,?,?,1,?,?)`,
			a.ID, a.Ref, a.Name, a.Kind, a.Value, a.Note, a.CooldownMin, now)
		if err != nil {
			return nil, err
		}
	} else {
		res, err := s.wb.DB().Exec(`
			UPDATE market_alerts
			SET kind=?, value=?, note=?, enabled=?, cooldown_min=?,
				triggered_at=CASE WHEN ? THEN NULL ELSE triggered_at END,
				triggered_price=CASE WHEN ? THEN 0 ELSE triggered_price END
			WHERE id=?`,
			a.Kind, a.Value, a.Note, a.Enabled, a.CooldownMin, a.Enabled, a.Enabled, a.ID)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil, ErrNotFound
		}
	}
	s.RecordSyncChange(SyncModMarket, "alert", a.ID, false)
	return s.GetMarketAlert(a.ID)
}

func (s *Store) GetMarketAlert(id string) (*MarketAlert, error) {
	a, err := scanAlert(s.wb.DB().QueryRow(`SELECT `+alertCols+` FROM market_alerts WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Store) DeleteMarketAlert(id string) error {
	_, err := s.wb.DB().Exec(`DELETE FROM market_alerts WHERE id=?`, id)
	if err == nil {
		s.RecordSyncChange(SyncModMarket, "alert", id, true)
	}
	return err
}

func (s *Store) FireMarketAlert(id string, price float64, at time.Time) (bool, error) {
	res, err := s.wb.DB().Exec(`
		UPDATE market_alerts
		SET enabled = CASE WHEN cooldown_min > 0 THEN 1 ELSE 0 END,
			triggered_at = ?,
			triggered_price = ?
		WHERE id = ? AND enabled = 1`, at.UTC(), price, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.RecordSyncChange(SyncModMarket, "alert", id, false)
	}
	return n > 0, nil
}

func (s *Store) SyncUpsertMarketAlert(a MarketAlert) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	_, err := s.wb.DB().Exec(`
		INSERT INTO market_alerts (id, ref, name, kind, value, note, enabled, cooldown_min, triggered_at, triggered_price, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			ref=excluded.ref, name=excluded.name, kind=excluded.kind, value=excluded.value, note=excluded.note,
			enabled=excluded.enabled, cooldown_min=excluded.cooldown_min,
			triggered_at=excluded.triggered_at, triggered_price=excluded.triggered_price
	`, a.ID, a.Ref, a.Name, a.Kind, a.Value, a.Note, a.Enabled, a.CooldownMin, timeArg(a.TriggeredAt), a.TriggeredPrice, a.CreatedAt.UTC())
	return err
}

func (s *Store) SyncDeleteMarketAlert(id string) error {
	_, err := s.wb.DB().Exec(`DELETE FROM market_alerts WHERE id=?`, id)
	return err
}
