package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Market boards: A 股, 港股, 美股 and crypto (spot + perpetual contracts).
const (
	MarketBoardCN     = "cn"
	MarketBoardHK     = "hk"
	MarketBoardUS     = "us"
	MarketBoardCrypto = "crypto"
)

// ValidMarketBoard reports whether b is one of the supported market boards.
func ValidMarketBoard(b string) bool {
	switch b {
	case MarketBoardCN, MarketBoardHK, MarketBoardUS, MarketBoardCrypto:
		return true
	}
	return false
}

// MarketWatch is one starred symbol of the 行情 module. Ref identifies it across providers
// ("cn:sh600519", "hk:00700", "us:AAPL", "bn:spot:BTCUSDT", "okx:perp:BTC-USDT-SWAP").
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
	// UpColor is the colour of rising prices: "red" (red up / green down, the default) or "green".
	UpColor string `json:"up_color"`
	// Ticker configures the bottom scrolling bar shown on every page.
	Ticker TickerSettings `json:"ticker"`
	// CalendarOff stops putting the starred stocks' report and dividend dates on the 日程 calendar.
	CalendarOff bool `json:"calendar_off"`
}

// TickerSettings configure the site-wide bottom ticker bar.
type TickerSettings struct {
	// Hidden turns the bar off (the zero value keeps it on).
	Hidden bool `json:"hidden"`
	// Boards is "both" (default: all active boards), "all", one board ("cn"|"hk"|"us"|"crypto"),
	// or a comma-separated subset like "cn,us,crypto".
	Boards string `json:"boards"`
	// Speed is "slow", "normal" (default) or "fast".
	Speed string `json:"speed"`
	// ShowOnMarket keeps the bar on the 行情 page itself (hidden there by default).
	ShowOnMarket bool `json:"show_on_market"`
	// PctOnly drops prices and shows only the change percentage.
	PctOnly bool `json:"pct_only"`
	// Groups restricts starred ticker items to the listed watchlist groups (empty = all groups).
	Groups []string `json:"groups,omitempty"`
	// MoversOnly keeps only symbols whose |change_pct| >= 3%.
	MoversOnly bool `json:"movers_only"`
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

const (
	marketSettingsKey = "market"
	// MaxMarketWatch caps the watchlist of one board.
	MaxMarketWatch = 200
)

func DefaultMarketSettings() MarketSettings {
	v := MarketSettings{}
	v.normalize()
	return v
}

func (s *Store) migrateMarket() error {
	_, err := s.db.Exec(`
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
`)
	if err != nil {
		return err
	}
	return s.ensureColumn("market_watchlist", "group_name", "TEXT NOT NULL DEFAULT ''")
}

// ListMarketWatch returns the starred symbols of a board ("" = all) in display order.
func (s *Store) ListMarketWatch(board string) ([]MarketWatch, error) {
	q := `SELECT ref, board, name, group_name, sort_order, created_at FROM market_watchlist`
	var args []any
	if board != "" {
		q += ` WHERE board=?`
		args = append(args, board)
	}
	q += ` ORDER BY board, sort_order, created_at`
	rows, err := s.db.Query(q, args...)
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

// AddMarketWatch stars a symbol at the end of its board (no-op when already starred).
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
	var n, max int
	if err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(MAX(sort_order), 0) FROM market_watchlist WHERE board=?`, w.Board).Scan(&n, &max); err != nil {
		return w, err
	}
	if n >= MaxMarketWatch {
		return w, fmt.Errorf("每个分组最多收藏 %d 个标的", MaxMarketWatch)
	}
	w.SortOrder, w.CreatedAt = max+1, time.Now().UTC()
	_, err := s.db.Exec(`INSERT INTO market_watchlist (ref, board, name, group_name, sort_order, created_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(ref) DO NOTHING`, w.Ref, w.Board, w.Name, w.Group, w.SortOrder, w.CreatedAt)
	if err == nil {
		s.RecordSyncChange(SyncModMarket, "watch", w.Ref, false)
	}
	return w, err
}

// SetMarketWatchGroup assigns (or clears when group is empty) the watchlist group of a starred symbol.
func (s *Store) SetMarketWatchGroup(ref, group string) error {
	group = cleanWatchGroup(group)
	ref = strings.TrimSpace(ref)
	res, err := s.db.Exec(`UPDATE market_watchlist SET group_name=? WHERE ref=?`, group, ref)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModMarket, "watch", ref, false)
	return nil
}

// RenameMarketWatchGroup renames a watchlist group on one board (or clears it when to is empty).
func (s *Store) RenameMarketWatchGroup(board, from, to string) error {
	from, to = cleanWatchGroup(from), cleanWatchGroup(to)
	if !ValidMarketBoard(board) || from == "" {
		return errors.New("参数不正确")
	}
	var refs []string
	if rows, qerr := s.db.Query(`SELECT ref FROM market_watchlist WHERE board=? AND group_name=?`, board, from); qerr == nil {
		for rows.Next() {
			var r string
			if rows.Scan(&r) == nil {
				refs = append(refs, r)
			}
		}
		_ = rows.Close()
	}
	_, err := s.db.Exec(`UPDATE market_watchlist SET group_name=? WHERE board=? AND group_name=?`, to, board, from)
	if err == nil {
		for _, ref := range refs {
			s.RecordSyncChange(SyncModMarket, "watch", ref, false)
		}
	}
	return err
}

// RemoveMarketWatch unstars a symbol.
func (s *Store) RemoveMarketWatch(ref string) error {
	_, err := s.db.Exec(`DELETE FROM market_watchlist WHERE ref=?`, ref)
	if err == nil {
		s.RecordSyncChange(SyncModMarket, "watch", ref, true)
	}
	return err
}

// ReorderMarketWatch sets the display order of a board; refs not listed keep their relative order after.
func (s *Store) ReorderMarketWatch(board string, refs []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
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
	for _, ref := range refs {
		s.RecordSyncChange(SyncModMarket, "watch", ref, false)
	}
	return nil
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

// GetMarketSettings returns the saved 行情 settings merged over the defaults.
func (s *Store) GetMarketSettings() (MarketSettings, error) {
	out := DefaultMarketSettings()
	if _, err := s.getEncryptedSetting(marketSettingsKey, &out); err != nil {
		return DefaultMarketSettings(), err
	}
	out.normalize()
	return out, nil
}

func (s *Store) SaveMarketSettings(v MarketSettings) error {
	v.normalize()
	err := s.saveEncryptedSetting(marketSettingsKey, v)
	if err == nil {
		s.RecordSyncChange(SyncModMarket, "settings", "market", false)
	}
	return err
}

// ---------------------------------------------------------------- notes linked to an instrument

// LinkMarketNote links a note to an instrument (no-op when already linked).
func (s *Store) LinkMarketNote(ref, noteID string) error {
	_, err := s.db.Exec(`INSERT INTO market_note_links(ref, note_id, created_at) VALUES(?,?,?) ON CONFLICT DO NOTHING`, ref, noteID, time.Now().UTC())
	if err == nil {
		s.RecordSyncChange(SyncModMarket, "note_link", ref+"|"+noteID, false)
	}
	return err
}

// UnlinkMarketNote removes a link (the note itself stays).
func (s *Store) UnlinkMarketNote(ref, noteID string) error {
	_, err := s.db.Exec(`DELETE FROM market_note_links WHERE ref=? AND note_id=?`, ref, noteID)
	if err == nil {
		s.RecordSyncChange(SyncModMarket, "note_link", ref+"|"+noteID, true)
	}
	return err
}

// ListMarketNotes returns the notes linked to ref, newest edit first (without content). Links
// to deleted notes are skipped.
func (s *Store) ListMarketNotes(ref string) ([]Note, error) {
	rows, err := s.db.Query(`SELECT n.id, COALESCE(n.parent_id, ''), n.title, n.icon, n.content, n.pinned, n.sort_order, n.ai_exclude, n.lock_iter > 0, n.deleted_at, COALESCE(n.trash_batch, ''), COALESCE(n.trash_device, ''), n.tags_json, n.created_at, n.updated_at FROM market_note_links l JOIN notes_pages n ON n.id=l.note_id WHERE l.ref=? AND n.deleted_at IS NULL ORDER BY n.updated_at DESC`, ref)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Note{}
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		if !n.Locked {
			n.Excerpt = NoteExcerpt(n.Content)
		}
		n.Content = ""
		out = append(out, n)
	}
	return out, rows.Err()
}

// MarketNoteCounts returns how many existing notes each instrument has.
func (s *Store) MarketNoteCounts() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT l.ref, COUNT(*) FROM market_note_links l JOIN notes_pages n ON n.id=l.note_id GROUP BY l.ref`)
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

// ---------------------------------------------------------------- price alerts

// Alert kinds.
const (
	AlertPriceAbove = "price_above" // price ≥ value
	AlertPriceBelow = "price_below" // price ≤ value
	AlertPctAbove   = "pct_above"   // |change %| ≥ value
	AlertFunding    = "funding"     // |funding rate| ≥ value (percent)
)

// MarketAlert is a one-shot price alert: it switches itself off when it fires.
type MarketAlert struct {
	ID             string     `json:"id"`
	Ref            string     `json:"ref"`
	Name           string     `json:"name"`
	Kind           string     `json:"kind"`
	Value          float64    `json:"value"`
	Note           string     `json:"note"`
	Enabled        bool       `json:"enabled"`
	TriggeredAt    *time.Time `json:"triggered_at,omitempty"`
	TriggeredPrice float64    `json:"triggered_price,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

// MaxMarketAlerts caps the number of alerts.
const MaxMarketAlerts = 300

const alertCols = `id, ref, name, kind, value, note, enabled, triggered_at, triggered_price, created_at`

func scanAlert(r rowScanner) (MarketAlert, error) {
	var a MarketAlert
	var trig sql.NullTime
	err := r.Scan(&a.ID, &a.Ref, &a.Name, &a.Kind, &a.Value, &a.Note, &a.Enabled, &trig, &a.TriggeredPrice, &a.CreatedAt)
	if trig.Valid {
		t := trig.Time
		a.TriggeredAt = &t
	}
	return a, err
}

// ListMarketAlerts returns alerts (of one ref when ref != ""), enabled first, newest first.
func (s *Store) ListMarketAlerts(ref string) ([]MarketAlert, error) {
	q := `SELECT ` + alertCols + ` FROM market_alerts`
	var args []any
	if ref != "" {
		q += ` WHERE ref=?`
		args = append(args, ref)
	}
	q += ` ORDER BY enabled DESC, created_at DESC`
	rows, err := s.db.Query(q, args...)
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
	case AlertPctAbove:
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
	if a.Ref == "" {
		return errors.New("缺少标的")
	}
	a.Note = strings.TrimSpace(a.Note)
	if len([]rune(a.Note)) > 200 {
		return errors.New("备注最多 200 字")
	}
	return nil
}

// SaveMarketAlert creates (empty ID) or updates an alert. Saving re-arms it.
func (s *Store) SaveMarketAlert(a MarketAlert) (*MarketAlert, error) {
	if err := validateAlert(&a); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if a.ID == "" {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM market_alerts`).Scan(&n); err != nil {
			return nil, err
		}
		if n >= MaxMarketAlerts {
			return nil, fmt.Errorf("最多 %d 条提醒", MaxMarketAlerts)
		}
		a.ID = uuid.NewString()
		a.CreatedAt = now
		_, err := s.db.Exec(`INSERT INTO market_alerts(id, ref, name, kind, value, note, enabled, created_at) VALUES(?,?,?,?,?,?,1,?)`,
			a.ID, a.Ref, a.Name, a.Kind, a.Value, a.Note, now)
		if err != nil {
			return nil, err
		}
	} else {
		res, err := s.db.Exec(`UPDATE market_alerts SET kind=?, value=?, note=?, enabled=?, triggered_at=CASE WHEN ? THEN NULL ELSE triggered_at END WHERE id=?`,
			a.Kind, a.Value, a.Note, a.Enabled, a.Enabled, a.ID)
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

// GetMarketAlert returns one alert.
func (s *Store) GetMarketAlert(id string) (*MarketAlert, error) {
	a, err := scanAlert(s.db.QueryRow(`SELECT `+alertCols+` FROM market_alerts WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// DeleteMarketAlert removes an alert.
func (s *Store) DeleteMarketAlert(id string) error {
	_, err := s.db.Exec(`DELETE FROM market_alerts WHERE id=?`, id)
	if err == nil {
		s.RecordSyncChange(SyncModMarket, "alert", id, true)
	}
	return err
}

// FireMarketAlert records that an enabled alert fired and switches it off. It reports false
// when the alert was already off (fired by a concurrent check).
func (s *Store) FireMarketAlert(id string, price float64, at time.Time) (bool, error) {
	res, err := s.db.Exec(`UPDATE market_alerts SET enabled=0, triggered_at=?, triggered_price=? WHERE id=? AND enabled=1`, at.UTC(), price, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.RecordSyncChange(SyncModMarket, "alert", id, false)
	}
	return n > 0, nil
}

// ---------------------------------------------------------------- sync helpers (no outbox emission)

// MarketNoteLink represents one row of market_note_links.
type MarketNoteLink struct {
	Ref       string    `json:"ref"`
	NoteID    string    `json:"note_id"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Store) GetMarketWatch(ref string) (*MarketWatch, error) {
	var w MarketWatch
	err := s.db.QueryRow(`SELECT ref, board, name, group_name, sort_order, created_at FROM market_watchlist WHERE ref=?`, ref).
		Scan(&w.Ref, &w.Board, &w.Name, &w.Group, &w.SortOrder, &w.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func (s *Store) SyncUpsertMarketWatch(w MarketWatch) error {
	if w.CreatedAt.IsZero() {
		w.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(`
		INSERT INTO market_watchlist (ref, board, name, group_name, sort_order, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(ref) DO UPDATE SET board=excluded.board, name=excluded.name, group_name=excluded.group_name, sort_order=excluded.sort_order
	`, w.Ref, w.Board, w.Name, w.Group, w.SortOrder, w.CreatedAt.UTC())
	return err
}

func (s *Store) SyncDeleteMarketWatch(ref string) error {
	_, err := s.db.Exec(`DELETE FROM market_watchlist WHERE ref=?`, ref)
	return err
}

func (s *Store) ListAllMarketNoteLinks() ([]MarketNoteLink, error) {
	rows, err := s.db.Query(`SELECT ref, note_id, created_at FROM market_note_links ORDER BY ref, note_id`)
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
	_, err := s.db.Exec(`INSERT INTO market_note_links (ref, note_id, created_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, ref, noteID, createdAt.UTC())
	return err
}

func (s *Store) SyncDeleteMarketNoteLink(ref, noteID string) error {
	_, err := s.db.Exec(`DELETE FROM market_note_links WHERE ref=? AND note_id=?`, ref, noteID)
	return err
}

func (s *Store) SyncUpsertMarketAlert(a MarketAlert) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(`
		INSERT INTO market_alerts (id, ref, name, kind, value, note, enabled, triggered_at, triggered_price, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			ref=excluded.ref, name=excluded.name, kind=excluded.kind, value=excluded.value, note=excluded.note,
			enabled=excluded.enabled, triggered_at=excluded.triggered_at, triggered_price=excluded.triggered_price
	`, a.ID, a.Ref, a.Name, a.Kind, a.Value, a.Note, a.Enabled, timeArg(a.TriggeredAt), a.TriggeredPrice, a.CreatedAt.UTC())
	return err
}

func (s *Store) SyncDeleteMarketAlert(id string) error {
	_, err := s.db.Exec(`DELETE FROM market_alerts WHERE id=?`, id)
	return err
}

func (s *Store) SyncSaveMarketSettings(v MarketSettings) error {
	v.normalize()
	return s.saveEncryptedSetting(marketSettingsKey, v)
}
