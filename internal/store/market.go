package store

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Market boards: A 股 and crypto (spot + perpetual contracts).
const (
	MarketBoardCN     = "cn"
	MarketBoardCrypto = "crypto"
)

// MarketWatch is one starred symbol of the 行情 module. Ref identifies it across providers
// ("cn:sh600519", "bn:spot:BTCUSDT", "okx:perp:BTC-USDT-SWAP").
type MarketWatch struct {
	Ref       string    `json:"ref"`
	Board     string    `json:"board"`
	Name      string    `json:"name"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
}

// MarketSettings are the 行情 preferences (one app_settings row).
type MarketSettings struct {
	// UpColor is the colour of rising prices: "red" (red up / green down, the default) or "green".
	UpColor string `json:"up_color"`
}

const (
	marketSettingsKey = "market"
	// MaxMarketWatch caps the watchlist of one board.
	MaxMarketWatch = 200
)

func DefaultMarketSettings() MarketSettings { return MarketSettings{UpColor: "red"} }

func (s *Store) migrateMarket() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS market_watchlist (
	ref TEXT PRIMARY KEY,
	board TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_market_watchlist_board ON market_watchlist(board, sort_order);
`)
	return err
}

// ListMarketWatch returns the starred symbols of a board ("" = all) in display order.
func (s *Store) ListMarketWatch(board string) ([]MarketWatch, error) {
	q := `SELECT ref, board, name, sort_order, created_at FROM market_watchlist`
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
		if err := rows.Scan(&w.Ref, &w.Board, &w.Name, &w.SortOrder, &w.CreatedAt); err != nil {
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
	if w.Ref == "" || (w.Board != MarketBoardCN && w.Board != MarketBoardCrypto) {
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
	_, err := s.db.Exec(`INSERT INTO market_watchlist (ref, board, name, sort_order, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(ref) DO NOTHING`, w.Ref, w.Board, w.Name, w.SortOrder, w.CreatedAt)
	return w, err
}

// RemoveMarketWatch unstars a symbol.
func (s *Store) RemoveMarketWatch(ref string) error {
	_, err := s.db.Exec(`DELETE FROM market_watchlist WHERE ref=?`, ref)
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
	return tx.Commit()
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
	if out.UpColor != "green" {
		out.UpColor = "red"
	}
	return out, nil
}

func (s *Store) SaveMarketSettings(v MarketSettings) error {
	if v.UpColor != "green" {
		v.UpColor = "red"
	}
	return s.saveEncryptedSetting(marketSettingsKey, v)
}
