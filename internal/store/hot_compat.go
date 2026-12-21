package store

import (
	"errors"
	"time"

	modhot "github.com/tp-life/dashbord/modules/hot"
)

// All Hot domain types are aliased directly from standalone modules/hot so flagship
// callers and sync tests share one canonical definition.
type (
	HotSourceConfig = modhot.HotSourceConfig
	HotKeyword      = modhot.HotKeyword
	HotSettings     = modhot.HotSettings
	HotItem         = modhot.HotItem
	HotSample       = modhot.HotSample
	HotAIEntry      = modhot.HotAIEntry
	HotSourceState  = modhot.HotSourceState
	HotDayStat      = modhot.HotDayStat
)

func DefaultHotSettings() HotSettings            { return modhot.DefaultHotSettings() }
func HotKeywordSyncID(kind, word string) string  { return modhot.HotKeywordSyncID(kind, word) }
func HotKeywordMatch(title, word string) bool    { return modhot.HotKeywordMatch(title, word) }
func HotWords(list []HotKeyword) ([]string, []string) { return modhot.HotWords(list) }
func HotMatches(title string, words []string) []string { return modhot.HotMatches(title, words) }

func mapHotErr(err error) error {
	if errors.Is(err, modhot.ErrNotFound) {
		return ErrNotFound
	}
	return err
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

func (s *Store) HotStore() *modhot.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("HotStore: " + err.Error())
	}
	return modhot.NewStore(wb)
}

// ---------- Thin compatibility forwarders to modules/hot ----------

func (s *Store) ListHotSources() ([]HotSourceConfig, error) {
	return s.HotStore().ListHotSources()
}

func (s *Store) GetHotSource(id string) (*HotSourceConfig, error) {
	c, err := s.HotStore().GetHotSource(id)
	return c, mapHotErr(err)
}

func (s *Store) UpsertHotSource(c HotSourceConfig) (*HotSourceConfig, error) {
	return s.HotStore().UpsertHotSource(c)
}

func (s *Store) DeleteHotSource(id string) error {
	return s.HotStore().DeleteHotSource(id)
}

func (s *Store) SyncUpsertHotSource(c HotSourceConfig) error {
	return s.HotStore().SyncUpsertHotSource(c)
}

func (s *Store) SyncDeleteHotSource(id string) error {
	return s.HotStore().SyncDeleteHotSource(id)
}

func (s *Store) ListHotKeywords() ([]HotKeyword, error) {
	return s.HotStore().ListHotKeywords()
}

func (s *Store) GetHotKeyword(id string) (*HotKeyword, error) {
	k, err := s.HotStore().GetHotKeyword(id)
	return k, mapHotErr(err)
}

func (s *Store) AddHotKeyword(word, kind string) (*HotKeyword, error) {
	return s.HotStore().AddHotKeyword(word, kind)
}

func (s *Store) DeleteHotKeyword(id string) error {
	return s.HotStore().DeleteHotKeyword(id)
}

func (s *Store) SyncUpsertHotKeyword(k HotKeyword) error {
	return s.HotStore().SyncUpsertHotKeyword(k)
}

func (s *Store) SyncDeleteHotKeyword(id string) error {
	return s.HotStore().SyncDeleteHotKeyword(id)
}

func (s *Store) GetHotSettings() (HotSettings, error) {
	return s.HotStore().GetHotSettings()
}

func (s *Store) SaveHotSettings(cfg HotSettings) error {
	return s.HotStore().SaveHotSettings(cfg)
}

func (s *Store) SyncSaveHotSettings(cfg HotSettings) error {
	return s.HotStore().SyncSaveHotSettings(cfg)
}

func (s *Store) UpsertHotItemsAndSamples(items []HotItem, ts int64) error {
	return s.HotStore().UpsertHotItemsAndSamples(items, ts)
}

func (s *Store) ListRecentHotItems(sinceUnix int64) ([]HotItem, error) {
	return s.HotStore().ListRecentHotItems(sinceUnix)
}

func (s *Store) ListHotSamplesSince(sinceUnix int64) (map[string][]HotSample, error) {
	return s.HotStore().ListHotSamplesSince(sinceUnix)
}

func (s *Store) GetHotAI(targetID, kind string, maxAge time.Duration) (*HotAIEntry, error) {
	e, err := s.HotStore().GetHotAI(targetID, kind, maxAge)
	return e, mapHotErr(err)
}

func (s *Store) SaveHotAI(e HotAIEntry) error {
	return s.HotStore().SaveHotAI(e)
}

func (s *Store) ListHotSeen() (map[string]bool, error) {
	return s.HotStore().ListHotSeen()
}

func (s *Store) ListHotSourceStates() (map[string]HotSourceState, error) {
	return s.HotStore().ListHotSourceStates()
}

func (s *Store) RecordHotFetchOK(source string, ts int64, count int) error {
	return s.HotStore().RecordHotFetchOK(source, ts, count)
}

func (s *Store) RecordHotFetchError(source string, ts int64, msg string) error {
	return s.HotStore().RecordHotFetchError(source, ts, msg)
}

func (s *Store) SetHotClusterIDs(byItem map[string]string) error {
	return s.HotStore().SetHotClusterIDs(byItem)
}

func (s *Store) ListHotClusterItems(id string) ([]HotItem, error) {
	return s.HotStore().ListHotClusterItems(id)
}

func (s *Store) ListHotItemSamples(ids []string, sinceUnix int64) (map[string][]HotSample, error) {
	return s.HotStore().ListHotItemSamples(ids, sinceUnix)
}

func (s *Store) SearchHotItems(q string, limit int) ([]HotItem, error) {
	return s.HotStore().SearchHotItems(q, limit)
}

func (s *Store) ListHotItemsBetween(from, to int64) ([]HotItem, map[string]HotDayStat, error) {
	return s.HotStore().ListHotItemsBetween(from, to)
}

func (s *Store) OldestHotSample() int64 {
	return s.HotStore().OldestHotSample()
}

func (s *Store) MarkHotSeen(itemIDs ...string) error {
	return s.HotStore().MarkHotSeen(itemIDs...)
}

func (s *Store) ListHotMerges() (map[string]string, error) {
	return s.HotStore().ListHotMerges()
}

func (s *Store) SaveHotMerges(byItem map[string]string) error {
	return s.HotStore().SaveHotMerges(byItem)
}

func (s *Store) ClearHotMerges() error {
	return s.HotStore().ClearHotMerges()
}

func (s *Store) PruneHotCache(retentionDays int) error {
	return s.HotStore().PruneHotCache(retentionDays)
}
