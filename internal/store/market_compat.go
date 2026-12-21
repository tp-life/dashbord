package store

import (
	"errors"
	"time"

	modmarket "github.com/tp-life/dashbord/modules/market"
)

// All Market domain types are aliased directly from standalone modules/market so flagship
// callers and sync tests share one canonical definition.
type (
	MarketWatch    = modmarket.MarketWatch
	MarketSettings = modmarket.MarketSettings
	TickerSettings = modmarket.TickerSettings
	MarketAlert    = modmarket.MarketAlert
	MarketNoteLink = modmarket.MarketNoteLink
)

const (
	MarketBoardCN     = modmarket.MarketBoardCN
	MarketBoardHK     = modmarket.MarketBoardHK
	MarketBoardUS     = modmarket.MarketBoardUS
	MarketBoardCrypto = modmarket.MarketBoardCrypto

	MaxMarketWatch  = modmarket.MaxMarketWatch
	MaxMarketAlerts = modmarket.MaxMarketAlerts

	AlertPriceAbove = modmarket.AlertPriceAbove
	AlertPriceBelow = modmarket.AlertPriceBelow
	AlertPctAbove   = modmarket.AlertPctAbove
	AlertFunding    = modmarket.AlertFunding
)

func ValidMarketBoard(b string) bool          { return modmarket.ValidMarketBoard(b) }
func DefaultMarketSettings() MarketSettings   { return modmarket.DefaultMarketSettings() }

func mapMarketErr(err error) error {
	if errors.Is(err, modmarket.ErrNotFound) {
		return ErrNotFound
	}
	return err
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

func (s *Store) MarketStore() *modmarket.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("MarketStore: " + err.Error())
	}
	ms := modmarket.NewStore(wb)
	ms.SetHooks(modmarket.StoreHooks{
		ListLinkedNotes: func(ref string) (any, error) {
			return s.ListMarketNotes(ref)
		},
		NoteCounts: func() (map[string]int, error) {
			return s.MarketNoteCounts()
		},
		NoteExists: func(id string) bool {
			_, err := s.GetNote(id)
			return err == nil
		},
	})
	return ms
}

// ListMarketNotes returns the notes linked to ref, newest edit first (without content).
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

// ---------- Thin compatibility forwarders to modules/market ----------

func (s *Store) ListMarketWatch(board string) ([]MarketWatch, error) {
	return s.MarketStore().ListMarketWatch(board)
}

func (s *Store) GetMarketWatch(ref string) (*MarketWatch, error) {
	w, err := s.MarketStore().GetMarketWatch(ref)
	return w, mapMarketErr(err)
}

func (s *Store) AddMarketWatch(w MarketWatch) (MarketWatch, error) {
	return s.MarketStore().AddMarketWatch(w)
}

func (s *Store) SetMarketWatchGroup(ref, group string) error {
	return mapMarketErr(s.MarketStore().SetMarketWatchGroup(ref, group))
}

func (s *Store) RenameMarketWatchGroup(board, from, to string) error {
	return s.MarketStore().RenameMarketWatchGroup(board, from, to)
}

func (s *Store) RemoveMarketWatch(ref string) error {
	return s.MarketStore().RemoveMarketWatch(ref)
}

func (s *Store) ReorderMarketWatch(board string, refs []string) error {
	return s.MarketStore().ReorderMarketWatch(board, refs)
}

func (s *Store) GetMarketSettings() (MarketSettings, error) {
	return s.MarketStore().GetMarketSettings()
}

func (s *Store) SaveMarketSettings(v MarketSettings) error {
	return s.MarketStore().SaveMarketSettings(v)
}

func (s *Store) SyncSaveMarketSettings(v MarketSettings) error {
	return s.MarketStore().SyncSaveMarketSettings(v)
}

func (s *Store) LinkMarketNote(ref, noteID string) error {
	return s.MarketStore().LinkMarketNote(ref, noteID)
}

func (s *Store) UnlinkMarketNote(ref, noteID string) error {
	return s.MarketStore().UnlinkMarketNote(ref, noteID)
}

func (s *Store) ListAllMarketNoteLinks() ([]MarketNoteLink, error) {
	return s.MarketStore().ListAllMarketNoteLinks()
}

func (s *Store) SyncUpsertMarketWatch(w MarketWatch) error {
	return s.MarketStore().SyncUpsertMarketWatch(w)
}

func (s *Store) SyncDeleteMarketWatch(ref string) error {
	return s.MarketStore().SyncDeleteMarketWatch(ref)
}

func (s *Store) SyncUpsertMarketNoteLink(ref, noteID string, createdAt time.Time) error {
	return s.MarketStore().SyncUpsertMarketNoteLink(ref, noteID, createdAt)
}

func (s *Store) SyncDeleteMarketNoteLink(ref, noteID string) error {
	return s.MarketStore().SyncDeleteMarketNoteLink(ref, noteID)
}

func (s *Store) ListMarketAlerts(ref string) ([]MarketAlert, error) {
	return s.MarketStore().ListMarketAlerts(ref)
}

func (s *Store) SaveMarketAlert(a MarketAlert) (*MarketAlert, error) {
	al, err := s.MarketStore().SaveMarketAlert(a)
	return al, mapMarketErr(err)
}

func (s *Store) GetMarketAlert(id string) (*MarketAlert, error) {
	al, err := s.MarketStore().GetMarketAlert(id)
	return al, mapMarketErr(err)
}

func (s *Store) DeleteMarketAlert(id string) error {
	return s.MarketStore().DeleteMarketAlert(id)
}

func (s *Store) FireMarketAlert(id string, price float64, at time.Time) (bool, error) {
	return s.MarketStore().FireMarketAlert(id, price, at)
}

func (s *Store) SyncUpsertMarketAlert(a MarketAlert) error {
	return s.MarketStore().SyncUpsertMarketAlert(a)
}

func (s *Store) SyncDeleteMarketAlert(id string) error {
	return s.MarketStore().SyncDeleteMarketAlert(id)
}
