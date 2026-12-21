package store

import (
	"errors"

	modgithub "github.com/tp-life/dashbord/modules/github"
)

// All GitHub domain types are aliased directly from standalone modules/github so flagship
// callers and sync tests share one canonical definition.
type (
	GitHubWatchSettings = modgithub.GitHubWatchSettings
	GitHubStar          = modgithub.GitHubStar
	GitHubStarMeta      = modgithub.GitHubStarMeta
	GitHubCache         = modgithub.GitHubCache
)

const GitHubSettingsEntityID = modgithub.GitHubSettingsEntityID

func GitHubStarSyncID(repoID int64) string {
	return modgithub.GitHubStarSyncID(repoID)
}

func NormalizeGitHubTags(in []string) []string {
	return modgithub.NormalizeGitHubTags(in)
}

func mapGitHubErr(err error) error {
	if errors.Is(err, modgithub.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// migrateGitHub keeps flagship's historical schema_fingerprint and one-time devtools->github
// upgrade migration intact while standalone hosts use modules/github.Migrations().
func (s *Store) migrateGitHub() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS github_star_meta (
	id         TEXT PRIMARY KEY,
	repo_id    INTEGER NOT NULL UNIQUE,
	full_name  TEXT NOT NULL,
	tags_json  TEXT NOT NULL DEFAULT '[]',
	note       TEXT NOT NULL DEFAULT '',
	watch      INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
)`); err != nil {
		return err
	}
	// github_settings moved from the devtools sync module to github: drop its old tracking rows so
	// the engine does not mistake the move for a deletion and broadcast a tombstone.
	_, _ = s.db.Exec(`DELETE FROM sync_state WHERE module=? AND entity_type='github_settings'`, SyncModDevtools)
	_, _ = s.db.Exec(`DELETE FROM sync_outbox WHERE module=? AND entity_type='github_settings'`, SyncModDevtools)

	// Once, when upgrading from a version where GitHub was part of 开发: keep its switches.
	if v, err := userVersion(s.db); err != nil || v >= 21 {
		return err
	}
	if feats, err := s.GetLocalFeatures(); err == nil {
		dev, hasDev := feats["devtools"]
		if _, hasGH := feats["github"]; hasDev && !hasGH {
			feats["github"] = dev
			if err := s.SaveLocalFeatures(feats); err != nil {
				return err
			}
		}
	}
	cfg := DefaultSyncSettings()
	if found, err := s.getEncryptedSetting(syncSettingsKey, &cfg); err == nil && found && cfg.Modules.Devtools && !cfg.Modules.GitHub {
		cfg.Modules.GitHub = true
		return s.saveEncryptedSetting(syncSettingsKey, cfg)
	}
	return nil
}

func (s *Store) GitHubStore() *modgithub.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("GitHubStore: " + err.Error())
	}
	gs := modgithub.NewStore(wb)
	gs.SetHooks(modgithub.StoreHooks{
		CacheTable: "devtools_github_cache",
		GetTokenSettings: func() (modgithub.GitHubTokenSettings, error) {
			cfg, err := s.GetGitHubSettings()
			return modgithub.GitHubTokenSettings{
				Token:       cfg.Token,
				PreferToken: cfg.PreferToken,
			}, err
		},
	})
	return gs
}

// ---------- Thin compatibility forwarders to modules/github ----------

func (s *Store) GetGitHubWatchSettings() (GitHubWatchSettings, error) {
	return s.GitHubStore().GetGitHubWatchSettings()
}

func (s *Store) SaveGitHubWatchSettings(cfg GitHubWatchSettings) error {
	return s.GitHubStore().SaveGitHubWatchSettings(cfg)
}

func (s *Store) SyncSaveGitHubWatchSettings(cfg GitHubWatchSettings) error {
	return s.GitHubStore().SyncSaveGitHubWatchSettings(cfg)
}

func (s *Store) ListGitHubStarMeta() ([]GitHubStarMeta, error) {
	return s.GitHubStore().ListGitHubStarMeta()
}

func (s *Store) GetGitHubStarMeta(id string) (*GitHubStarMeta, error) {
	m, err := s.GitHubStore().GetGitHubStarMeta(id)
	return m, mapGitHubErr(err)
}

func (s *Store) SaveGitHubStarMeta(m GitHubStarMeta) (GitHubStarMeta, error) {
	return s.GitHubStore().SaveGitHubStarMeta(m)
}

func (s *Store) SyncUpsertGitHubStarMeta(m GitHubStarMeta) error {
	return s.GitHubStore().SyncUpsertGitHubStarMeta(m)
}

func (s *Store) SyncDeleteGitHubStarMeta(id string) error {
	return s.GitHubStore().SyncDeleteGitHubStarMeta(id)
}

func (s *Store) ListGitHubStars() ([]GitHubStar, error) {
	return s.GitHubStore().ListGitHubStars()
}

func (s *Store) SaveGitHubStars(stars []GitHubStar, replace bool) error {
	return s.GitHubStore().SaveGitHubStars(stars, replace)
}

func (s *Store) DeleteGitHubStar(repoID int64) error {
	return s.GitHubStore().DeleteGitHubStar(repoID)
}

func (s *Store) GetGitHubCache(key string) (*GitHubCache, error) {
	c, err := s.GitHubStore().GetGitHubCache(key)
	return c, mapGitHubErr(err)
}

func (s *Store) SaveGitHubCache(c GitHubCache) error {
	return s.GitHubStore().SaveGitHubCache(c)
}

func (s *Store) ClearGitHubCache() error {
	return s.GitHubStore().ClearGitHubCache()
}
