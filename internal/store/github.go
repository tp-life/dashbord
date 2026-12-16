package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Storage of the GitHub module (Star 管理 + 动态).
//
// Multi-device sync (AGENTS.md 1.1-2): own sync module "github" with two entity types:
//   - settings: watched repositories (app_settings "devtools_github"; the key predates the module)
//   - star:     tags / note / release watch of a repository, ID = UUIDv5("github","star",<repo id>)
//
// Not synced: github_stars and devtools_github_cache in cache.db. Both are copies of what GitHub
// returns for the signed-in account and are fetched again on every device; the "releases seen"
// watermark lives there too because it describes what was read on this device.

const gitHubWatchSettingsKey = "devtools_github"

// GitHubSettingsEntityID is the sync entity ID of the settings record.
const GitHubSettingsEntityID = "settings"

type GitHubWatchSettings struct {
	WatchedRepos      []string `json:"watched_repos"`       // "owner/repo" for issue tracking
	WatchStarReleases bool     `json:"watch_star_releases"` // releases of every star (off: only marked ones)
	ReleaseRepos      []string `json:"release_repos"`       // extra repos for release tracking
}

// GitHubStar is one starred repository as returned by GitHub (cache.db, never synced).
type GitHubStar struct {
	RepoID        int64    `json:"repo_id"`
	NodeID        string   `json:"node_id"`
	FullName      string   `json:"full_name"`
	Description   string   `json:"description"`
	Language      string   `json:"language"`
	Topics        []string `json:"topics"`
	Stars         int      `json:"stars"`
	Forks         int      `json:"forks"`
	License       string   `json:"license,omitempty"`
	Homepage      string   `json:"homepage,omitempty"`
	DefaultBranch string   `json:"default_branch"`
	Archived      bool     `json:"archived"`
	Private       bool     `json:"private"`
	PushedAt      int64    `json:"pushed_at"`
	StarredAt     int64    `json:"starred_at"`
}

// GitHubStarMeta is the user's own data about a repository. It outlives the star, so starring the
// repository again brings tags and note back.
type GitHubStarMeta struct {
	RepoID   int64    `json:"repo_id"`
	FullName string   `json:"full_name"`
	Tags     []string `json:"tags"`
	Note     string   `json:"note"`
	Watch    bool     `json:"watch"`
}

func (m GitHubStarMeta) empty() bool { return len(m.Tags) == 0 && m.Note == "" && !m.Watch }

// GitHubStarSyncID is the sync entity ID of a repository; the numeric ID survives renames.
func GitHubStarSyncID(repoID int64) string {
	return SyncDeterministicUUID5("github", "star", strconv.FormatInt(repoID, 10))
}

// NormalizeGitHubTags trims, de-duplicates (ignoring case) and sorts tags. Commas separate tags in
// the sync merge base, so they cannot be part of one.
func NormalizeGitHubTags(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range in {
		t = strings.Join(strings.Fields(strings.ReplaceAll(t, ",", " ")), " ")
		if r := []rune(t); len(r) > 40 {
			t = strings.TrimSpace(string(r[:40]))
		}
		k := strings.ToLower(t)
		if t == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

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

// ---------------------------------------------------------------- Settings

func (c GitHubWatchSettings) normalized() GitHubWatchSettings {
	if c.WatchedRepos == nil {
		c.WatchedRepos = []string{}
	}
	if c.ReleaseRepos == nil {
		c.ReleaseRepos = []string{}
	}
	return c
}

func (s *Store) GetGitHubWatchSettings() (GitHubWatchSettings, error) {
	cfg := GitHubWatchSettings{WatchStarReleases: true}
	if _, err := s.GetAppSettingJSON(gitHubWatchSettingsKey, &cfg); err != nil {
		return GitHubWatchSettings{WatchStarReleases: true}.normalized(), err
	}
	return cfg.normalized(), nil
}

func (s *Store) SaveGitHubWatchSettings(cfg GitHubWatchSettings) error {
	if err := s.SyncSaveGitHubWatchSettings(cfg); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModGitHub, "settings", GitHubSettingsEntityID, false)
	return nil
}

// SyncSaveGitHubWatchSettings is the sync engine's write path (no outbox entry).
func (s *Store) SyncSaveGitHubWatchSettings(cfg GitHubWatchSettings) error {
	return s.SaveAppSettingJSON(gitHubWatchSettingsKey, cfg.normalized())
}

// ---------------------------------------------------------------- Star metadata (synced)

const gitHubStarMetaCols = `id, repo_id, full_name, tags_json, note, watch`

func scanGitHubStarMeta(r rowScanner) (string, GitHubStarMeta, error) {
	var id, tags string
	var watch int
	var m GitHubStarMeta
	if err := r.Scan(&id, &m.RepoID, &m.FullName, &tags, &m.Note, &watch); err != nil {
		return "", m, err
	}
	_ = json.Unmarshal([]byte(tags), &m.Tags)
	if m.Tags == nil {
		m.Tags = []string{}
	}
	m.Watch = watch != 0
	return id, m, nil
}

// ListGitHubStarMeta returns all metadata rows ordered by repository ID.
func (s *Store) ListGitHubStarMeta() ([]GitHubStarMeta, error) {
	rows, err := s.db.Query(`SELECT ` + gitHubStarMetaCols + ` FROM github_star_meta ORDER BY repo_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GitHubStarMeta{}
	for rows.Next() {
		_, m, err := scanGitHubStarMeta(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetGitHubStarMeta looks a row up by its sync entity ID.
func (s *Store) GetGitHubStarMeta(id string) (*GitHubStarMeta, error) {
	_, m, err := scanGitHubStarMeta(s.db.QueryRow(`SELECT `+gitHubStarMetaCols+` FROM github_star_meta WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// SaveGitHubStarMeta stores the user's edit; metadata without any content is removed.
func (s *Store) SaveGitHubStarMeta(m GitHubStarMeta) (GitHubStarMeta, error) {
	if m.RepoID <= 0 || m.FullName == "" {
		return m, errors.New("缺少仓库信息")
	}
	m.Tags = NormalizeGitHubTags(m.Tags)
	m.Note = strings.TrimSpace(m.Note)
	id := GitHubStarSyncID(m.RepoID)
	prev, err := s.GetGitHubStarMeta(id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return m, err
	}
	if m.empty() {
		if prev == nil {
			return m, nil
		}
		if err := s.SyncDeleteGitHubStarMeta(id); err != nil {
			return m, err
		}
		s.RecordSyncChange(SyncModGitHub, "star", id, true)
		return m, nil
	}
	if prev != nil && jsonEq(*prev, m) {
		return m, nil
	}
	if err := s.SyncUpsertGitHubStarMeta(m); err != nil {
		return m, err
	}
	s.RecordSyncChange(SyncModGitHub, "star", id, false)
	return m, nil
}

// SyncUpsertGitHubStarMeta is the sync engine's write path (no outbox entry).
func (s *Store) SyncUpsertGitHubStarMeta(m GitHubStarMeta) error {
	tags, _ := json.Marshal(NormalizeGitHubTags(m.Tags))
	_, err := s.db.Exec(`
		INSERT INTO github_star_meta (id, repo_id, full_name, tags_json, note, watch, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET full_name=excluded.full_name, tags_json=excluded.tags_json, note=excluded.note,
			watch=excluded.watch, updated_at=excluded.updated_at
	`, GitHubStarSyncID(m.RepoID), m.RepoID, m.FullName, string(tags), m.Note, boolToInt(m.Watch), time.Now().UTC().Unix())
	return err
}

// SyncDeleteGitHubStarMeta is the sync engine's delete path (no outbox entry).
func (s *Store) SyncDeleteGitHubStarMeta(id string) error {
	_, err := s.db.Exec(`DELETE FROM github_star_meta WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- Star list (cache.db)

func (s *Store) ListGitHubStars() ([]GitHubStar, error) {
	out := []GitHubStar{}
	if s.cacheDB == nil {
		return out, nil
	}
	rows, err := s.cacheDB.Query(`SELECT data_json FROM github_stars ORDER BY starred_at DESC, repo_id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var r GitHubStar
		if json.Unmarshal([]byte(raw), &r) == nil {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

// SaveGitHubStars upserts stars; with replace set, every star not in the list is dropped.
func (s *Store) SaveGitHubStars(stars []GitHubStar, replace bool) error {
	if s.cacheDB == nil {
		return nil
	}
	tx, err := s.cacheDB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if replace {
		if _, err := tx.Exec(`DELETE FROM github_stars`); err != nil {
			return err
		}
	}
	for _, r := range stars {
		raw, _ := json.Marshal(r)
		if _, err := tx.Exec(`INSERT OR REPLACE INTO github_stars (repo_id, full_name, starred_at, data_json) VALUES (?, ?, ?, ?)`,
			r.RepoID, r.FullName, r.StarredAt, string(raw)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteGitHubStar(repoID int64) error {
	if s.cacheDB == nil {
		return nil
	}
	_, err := s.cacheDB.Exec(`DELETE FROM github_stars WHERE repo_id=?`, repoID)
	return err
}

// ---------------------------------------------------------------- API response cache (cache.db)

type GitHubCache struct {
	Key          string
	PayloadJSON  string
	LastModified string
	ETag         string
	PollInterval int
	FetchedAt    int64
}

func (s *Store) GetGitHubCache(key string) (*GitHubCache, error) {
	if s.cacheDB == nil {
		return nil, ErrNotFound
	}
	var c GitHubCache
	err := s.cacheDB.QueryRow(`SELECT cache_key, payload_json, last_modified, etag, poll_interval, fetched_at FROM devtools_github_cache WHERE cache_key=?`, key).
		Scan(&c.Key, &c.PayloadJSON, &c.LastModified, &c.ETag, &c.PollInterval, &c.FetchedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Store) SaveGitHubCache(c GitHubCache) error {
	if s.cacheDB == nil {
		return nil
	}
	if c.FetchedAt == 0 {
		c.FetchedAt = time.Now().UTC().Unix()
	}
	if c.PollInterval <= 0 {
		c.PollInterval = 600
	}
	_, err := s.cacheDB.Exec(`
		INSERT INTO devtools_github_cache (cache_key, payload_json, last_modified, etag, poll_interval, fetched_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(cache_key) DO UPDATE SET payload_json=excluded.payload_json, last_modified=excluded.last_modified,
			etag=excluded.etag, poll_interval=excluded.poll_interval, fetched_at=excluded.fetched_at
	`, c.Key, c.PayloadJSON, c.LastModified, c.ETag, c.PollInterval, c.FetchedAt)
	return err
}

// ClearGitHubCache drops everything cached for the signed-in account (account switched).
func (s *Store) ClearGitHubCache() error {
	if s.cacheDB == nil {
		return nil
	}
	if _, err := s.cacheDB.Exec(`DELETE FROM github_stars`); err != nil {
		return err
	}
	_, err := s.cacheDB.Exec(`DELETE FROM devtools_github_cache`)
	return err
}
