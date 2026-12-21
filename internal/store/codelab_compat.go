package store

import (
	"errors"

	modcodelab "github.com/tp-life/dashbord/modules/codelab"
)

type (
	CodelabRepo          = modcodelab.CodelabRepo
	CodelabRepoLocal     = modcodelab.CodelabRepoLocal
	CodelabMap           = modcodelab.CodelabMap
	CodelabRoute         = modcodelab.CodelabRoute
	CodelabRouteStep     = modcodelab.CodelabRouteStep
	CodelabProgress      = modcodelab.CodelabProgress
	CodelabMark          = modcodelab.CodelabMark
	CodelabQA            = modcodelab.CodelabQA
	CodelabFileRead      = modcodelab.CodelabFileRead
	CodelabQuiz          = modcodelab.CodelabQuiz
	CodelabQuizItem      = modcodelab.CodelabQuizItem
	CodelabSettings      = modcodelab.CodelabSettings
	CodelabLocalSettings = modcodelab.CodelabLocalSettings
)

func CanonicalRepoRemote(raw string) string { return modcodelab.CanonicalRepoRemote(raw) }
func CodelabRepoID(remote string) string    { return modcodelab.CodelabRepoID(remote) }
func CodelabQuizID(repoID, file string) string {
	return modcodelab.CodelabQuizID(repoID, file)
}

func mapCodelabErr(err error) error {
	if errors.Is(err, modcodelab.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// migrateCodelab preserves the exact legacy flagship SQLite DDL so SchemaVersion = 27
// and internal/store/testdata/schema_fingerprint.txt remain completely unchanged.
func (s *Store) migrateCodelab() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS codelab_repos (
	id           TEXT PRIMARY KEY,
	remote_url   TEXT NOT NULL,
	display_name TEXT NOT NULL,
	ref          TEXT NOT NULL DEFAULT '',
	commit_sha   TEXT NOT NULL DEFAULT '',
	subdir       TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL,
	updated_at   INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS codelab_repo_local (
	repo_id    TEXT PRIMARY KEY,
	local_dir  TEXT NOT NULL DEFAULT '',
	source     TEXT NOT NULL DEFAULT 'clone',
	project_id TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS codelab_maps (
	id         TEXT PRIMARY KEY,
	repo_id    TEXT NOT NULL,
	commit_sha TEXT NOT NULL DEFAULT '',
	one_liner  TEXT NOT NULL DEFAULT '',
	summary_md TEXT NOT NULL DEFAULT '',
	mermaid    TEXT NOT NULL DEFAULT '',
	model      TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS codelab_routes (
	id         TEXT PRIMARY KEY,
	repo_id    TEXT NOT NULL,
	commit_sha TEXT NOT NULL DEFAULT '',
	goal       TEXT NOT NULL,
	steps_json TEXT NOT NULL DEFAULT '[]',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS codelab_progress (
	id         TEXT PRIMARY KEY,
	route_id   TEXT NOT NULL,
	step_index INTEGER NOT NULL,
	done_at    INTEGER NOT NULL,
	notes      TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS codelab_marks (
	id         TEXT PRIMARY KEY,
	repo_id    TEXT NOT NULL,
	commit_sha TEXT NOT NULL DEFAULT '',
	file       TEXT NOT NULL,
	line       INTEGER NOT NULL,
	kind       TEXT NOT NULL DEFAULT 'note',
	content    TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS codelab_qa (
	id         TEXT PRIMARY KEY,
	repo_id    TEXT NOT NULL,
	file       TEXT NOT NULL DEFAULT '',
	start_line INTEGER NOT NULL DEFAULT 0,
	end_line   INTEGER NOT NULL DEFAULT 0,
	question   TEXT NOT NULL,
	answer     TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS codelab_files_read (
	id         TEXT PRIMARY KEY,
	repo_id    TEXT NOT NULL,
	commit_sha TEXT NOT NULL DEFAULT '',
	path       TEXT NOT NULL,
	read_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS codelab_quizzes (
	id         TEXT PRIMARY KEY,
	repo_id    TEXT NOT NULL,
	commit_sha TEXT NOT NULL DEFAULT '',
	file       TEXT NOT NULL,
	items_json TEXT NOT NULL DEFAULT '[]',
	created_at INTEGER NOT NULL
);`)
	return err
}

// CodelabStore returns a standalone *modcodelab.Store bound to the flagship Workbench store.
func (s *Store) CodelabStore() *modcodelab.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("CodelabStore: " + err.Error())
	}
	return modcodelab.NewStore(wb)
}

// ---------- Thin compatibility forwarders to modules/codelab ----------

func (s *Store) ListCodelabRepos() ([]CodelabRepo, error) {
	return s.CodelabStore().ListCodelabRepos()
}
func (s *Store) GetCodelabRepo(id string) (*CodelabRepo, error) {
	r, err := s.CodelabStore().GetCodelabRepo(id)
	return r, mapCodelabErr(err)
}
func (s *Store) SaveCodelabRepo(r CodelabRepo) (*CodelabRepo, error) {
	return s.CodelabStore().SaveCodelabRepo(r)
}
func (s *Store) DeleteCodelabRepo(id string) error {
	return mapCodelabErr(s.CodelabStore().DeleteCodelabRepo(id))
}
func (s *Store) SyncDeleteCodelabRepo(id string) error {
	return mapCodelabErr(s.CodelabStore().SyncDeleteCodelabRepo(id))
}
func (s *Store) SaveCodelabRepoLocal(l CodelabRepoLocal) error {
	return s.CodelabStore().SaveCodelabRepoLocal(l)
}
func (s *Store) SaveCodelabRoute(rt CodelabRoute) (*CodelabRoute, error) {
	return s.CodelabStore().SaveCodelabRoute(rt)
}
func (s *Store) ListCodelabProgress(routeID string) ([]CodelabProgress, error) {
	return s.CodelabStore().ListCodelabProgress(routeID)
}
func (s *Store) SaveCodelabProgress(p CodelabProgress) (*CodelabProgress, error) {
	return s.CodelabStore().SaveCodelabProgress(p)
}
func (s *Store) ListCodelabMarks(repoID, file string) ([]CodelabMark, error) {
	return s.CodelabStore().ListCodelabMarks(repoID, file)
}
func (s *Store) SaveCodelabMark(m CodelabMark) (*CodelabMark, error) {
	return s.CodelabStore().SaveCodelabMark(m)
}
func (s *Store) ListCodelabQA(repoID string) ([]CodelabQA, error) {
	return s.CodelabStore().ListCodelabQA(repoID)
}
func (s *Store) AddCodelabQA(q CodelabQA) (*CodelabQA, error) {
	return s.CodelabStore().AddCodelabQA(q)
}
func (s *Store) ListCodelabFilesRead(repoID, commit string) ([]CodelabFileRead, error) {
	return s.CodelabStore().ListCodelabFilesRead(repoID, commit)
}
func (s *Store) MarkCodelabFileRead(repoID, commit, path string) (*CodelabFileRead, error) {
	return s.CodelabStore().MarkCodelabFileRead(repoID, commit, path)
}
func (s *Store) GetCodelabQuiz(id string) (*CodelabQuiz, error) {
	q, err := s.CodelabStore().GetCodelabQuiz(id)
	return q, mapCodelabErr(err)
}
func (s *Store) SaveCodelabQuiz(q CodelabQuiz) (*CodelabQuiz, error) {
	return s.CodelabStore().SaveCodelabQuiz(q)
}
func (s *Store) GetCodelabLocalSettings() (CodelabLocalSettings, error) {
	return s.CodelabStore().GetCodelabLocalSettings()
}
func (s *Store) SaveCodelabLocalSettings(cfg CodelabLocalSettings) error {
	return s.CodelabStore().SaveCodelabLocalSettings(cfg)
}
