package codelab

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	wbstore "github.com/tp-life/workbench/store"
)

const (
	codelabSettingsKey      = "codelab"
	codelabLocalSettingsKey = "codelab_local" // machine-local clone root, strictly excluded from sync!
)

// CodelabRepo is a synced Go repository tracked for source reading.
// ID is deterministic UUIDv5("codelab-repo", CanonicalRemoteURL(remoteURL)).
type CodelabRepo struct {
	ID          string `json:"id"`
	RemoteURL   string `json:"remote_url"`
	DisplayName string `json:"display_name"`
	Ref         string `json:"ref"`    // tag / branch
	Commit      string `json:"commit"` // pinned commit SHA
	Subdir      string `json:"subdir"` // optional focus subdir (e.g. "transport")
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
	// Machine-local fields populated on read (never synced):
	LocalDir  string `json:"local_dir,omitempty"`
	Source    string `json:"source,omitempty"` // project | clone
	ProjectID string `json:"project_id,omitempty"`
	Cloned    bool   `json:"cloned"`
}

// CodelabRepoLocal binds a repo to a machine-local directory (NEVER synced).
type CodelabRepoLocal struct {
	RepoID    string `json:"repo_id"`
	LocalDir  string `json:"local_dir"`
	Source    string `json:"source"` // project | clone
	ProjectID string `json:"project_id"`
}

// CodelabGuide holds the structured global overview attached to a CodelabMap.
type CodelabGuide struct {
	Subdir            string             `json:"subdir,omitempty"`
	TechStack         []string           `json:"tech_stack,omitempty"`
	EntryFiles        []GuideEntry       `json:"entry_files,omitempty"`
	Modules           []GuideModule      `json:"modules,omitempty"`
	DiagramLinks      []GuideDiagramLink `json:"diagram_links,omitempty"`
	RecommendedRoutes []GuideRoutePreset `json:"recommended_routes,omitempty"`
	ExploredFiles     []string           `json:"explored_files,omitempty"`
}

type GuideEntry struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
	Role string `json:"role"`
}

type GuideModule struct {
	Name          string   `json:"name"`
	Role          string   `json:"role"`
	KeyFiles      []string `json:"key_files,omitempty"`
	SuggestedGoal string   `json:"suggested_goal,omitempty"`
}

type GuideDiagramLink struct {
	Label string `json:"label"`
	Path  string `json:"path"`
	Line  int    `json:"line,omitempty"`
}

type GuideRoutePreset struct {
	Title      string `json:"title"`
	Goal       string `json:"goal"`
	Difficulty string `json:"difficulty,omitempty"`
	EstMin     int    `json:"est_min,omitempty"`
}

// CodelabMap stores an AI-generated architecture map keyed deterministically by (repo, commit).
type CodelabMap struct {
	ID        string        `json:"id"`
	RepoID    string        `json:"repo_id"`
	Commit    string        `json:"commit"`
	OneLiner  string        `json:"one_liner"`
	SummaryMD string        `json:"summary_md"`
	Mermaid   string        `json:"mermaid"`
	Guide     *CodelabGuide `json:"guide,omitempty"`
	Model     string        `json:"model"`
	CreatedAt int64         `json:"created_at"`
}

type CodelabRouteStep struct {
	Title       string   `json:"title,omitempty"`
	File        string   `json:"file"`
	Symbol      string   `json:"symbol,omitempty"`
	Line        int      `json:"line,omitempty"`
	EndLine     int      `json:"end_line,omitempty"`
	Guide       string   `json:"guide,omitempty"`
	Transition  string   `json:"transition,omitempty"`
	FocusPoints []string `json:"focus_points,omitempty"`
	Question    string   `json:"question,omitempty"`
	EstMin      int      `json:"est_min"`
}

// CodelabRoute is an AI-generated reading route for a goal (synced).
type CodelabRoute struct {
	ID        string             `json:"id"`
	RepoID    string             `json:"repo_id"`
	Commit    string             `json:"commit"`
	Goal      string             `json:"goal"`
	Steps     []CodelabRouteStep `json:"steps"`
	CreatedAt int64              `json:"created_at"`
	UpdatedAt int64              `json:"updated_at"`
}

// CodelabProgress marks one step in a route as done with optional notes.
// ID is deterministic UUIDv5("codelab-progress", routeID, strconv.Itoa(stepIndex)).
type CodelabProgress struct {
	ID        string `json:"id"`
	RouteID   string `json:"route_id"`
	StepIndex int    `json:"step_index"`
	DoneAt    int64  `json:"done_at"`
	Notes     string `json:"notes"`
}

// CodelabMark is a line-level reading note on a file at a commit (synced).
type CodelabMark struct {
	ID        string `json:"id"`
	RepoID    string `json:"repo_id"`
	Commit    string `json:"commit"`
	File      string `json:"file"`
	Line      int    `json:"line"`
	Kind      string `json:"kind"` // note | question | important
	Content   string `json:"content"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// CodelabQA records an AI code Q&A turn attached to a code location (synced).
type CodelabQA struct {
	ID        string `json:"id"`
	RepoID    string `json:"repo_id"`
	File      string `json:"file"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Question  string `json:"question"`
	Answer    string `json:"answer"`
	CreatedAt int64  `json:"created_at"`
}

// CodelabFileRead records a file marked as read.
// ID is deterministic UUIDv5("codelab-read", repoID, commit, path).
type CodelabFileRead struct {
	ID     string `json:"id"`
	RepoID string `json:"repo_id"`
	Commit string `json:"commit"`
	Path   string `json:"path"`
	ReadAt int64  `json:"read_at"`
}

type CodelabSettings struct {
	CallGraphDepth int  `json:"call_graph_depth"`
	AutoGenMap     bool `json:"auto_gen_map"`
}

type CodelabLocalSettings struct {
	CloneRoot string `json:"clone_root"`
}

func DefaultCodelabSettings() CodelabSettings {
	return CodelabSettings{CallGraphDepth: 3, AutoGenMap: false}
}

func CanonicalRepoRemote(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimSuffix(s, "/")
	s = strings.TrimSuffix(s, ".git")
	if strings.HasPrefix(s, "git@github.com:") {
		s = "https://github.com/" + strings.TrimPrefix(s, "git@github.com:")
	}
	return strings.ToLower(s)
}

func CodelabRepoID(remoteURL string) string {
	return wbstore.SyncDeterministicUUID5("codelab-repo", CanonicalRepoRemote(remoteURL))
}

func CodelabMapID(repoID, commit string) string {
	return wbstore.SyncDeterministicUUID5("codelab-map", repoID, commit)
}

func CodelabProgressID(routeID string, stepIndex int) string {
	return wbstore.SyncDeterministicUUID5("codelab-progress", routeID, strconv.Itoa(stepIndex))
}

func CodelabFileReadID(repoID, commit, path string) string {
	return wbstore.SyncDeterministicUUID5("codelab-read", repoID, commit, path)
}


// ---------------------------------------------------------------- Repos + Local Binding

func (s *Store) SaveCodelabRepo(r CodelabRepo) (*CodelabRepo, error) {
	r.RemoteURL = strings.TrimSpace(r.RemoteURL)
	if r.ID == "" {
		if r.RemoteURL != "" {
			r.ID = CodelabRepoID(r.RemoteURL)
		} else {
			r.ID = uuid.NewString()
		}
	}
	if r.DisplayName == "" {
		r.DisplayName = r.RemoteURL
	}
	now := time.Now().UTC().Unix()
	if r.CreatedAt == 0 {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	if err := s.SyncUpsertCodelabRepo(r); err != nil {
		return nil, err
	}
	s.recordSyncChange("repo", r.ID, false)
	return &r, nil
}

func (s *Store) DeleteCodelabRepo(id string) error {
	routes, _ := s.ListCodelabRoutes(id)
	marks, _ := s.ListCodelabMarks(id, "")
	qas, _ := s.ListCodelabQA(id)
	reads, _ := s.ListCodelabFilesRead(id, "")
	maps, _ := s.ListCodelabMaps(id)
	quizzes, _ := s.ListCodelabQuizzes(id)
	sessions, _ := s.ListCodelabChatSessions(id)
	chatMsgs, _ := s.ListCodelabChatMessagesByRepo(id)
	var progs []CodelabProgress // read before the delete removes them with their routes
	for _, rt := range routes {
		ps, _ := s.ListCodelabProgress(rt.ID)
		progs = append(progs, ps...)
	}

	if err := s.SyncDeleteCodelabRepo(id); err != nil {
		return err
	}
	s.recordSyncChange("repo", id, true)
	for _, p := range progs {
		s.recordSyncChange("progress", p.ID, true)
	}
	for _, rt := range routes {
		s.recordSyncChange("route", rt.ID, true)
	}
	for _, m := range marks {
		s.recordSyncChange("mark", m.ID, true)
	}
	for _, q := range qas {
		s.recordSyncChange("qa", q.ID, true)
	}
	for _, rd := range reads {
		s.recordSyncChange("file_read", rd.ID, true)
	}
	for _, mp := range maps {
		s.recordSyncChange("map", mp.ID, true)
	}
	for _, q := range quizzes {
		s.recordSyncChange("quiz", q.ID, true)
	}
	for _, sess := range sessions {
		s.recordSyncChange("chat_session", sess.ID, true)
	}
	for _, cm := range chatMsgs {
		s.recordSyncChange("chat_message", cm.ID, true)
	}
	return nil
}

func (s *Store) SyncUpsertCodelabRepo(r CodelabRepo) error {
	now := time.Now().UTC().Unix()
	if r.CreatedAt == 0 {
		r.CreatedAt = now
	}
	if r.UpdatedAt == 0 {
		r.UpdatedAt = now
	}
	_, err := s.db().Exec(`
		INSERT INTO codelab_repos (id, remote_url, display_name, ref, commit_sha, subdir, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			remote_url=excluded.remote_url, display_name=excluded.display_name, ref=excluded.ref,
			commit_sha=excluded.commit_sha, subdir=excluded.subdir, updated_at=excluded.updated_at
	`, r.ID, r.RemoteURL, r.DisplayName, r.Ref, r.Commit, r.Subdir, r.CreatedAt, r.UpdatedAt)
	return err
}

func (s *Store) SyncDeleteCodelabRepo(id string) error {
	_, _ = s.db().Exec(`DELETE FROM codelab_repo_local WHERE repo_id=?`, id)
	_, _ = s.db().Exec(`DELETE FROM codelab_progress WHERE route_id IN (SELECT id FROM codelab_routes WHERE repo_id=?)`, id)
	_, _ = s.db().Exec(`DELETE FROM codelab_routes WHERE repo_id=?`, id)
	_, _ = s.db().Exec(`DELETE FROM codelab_maps WHERE repo_id=?`, id)
	_, _ = s.db().Exec(`DELETE FROM codelab_marks WHERE repo_id=?`, id)
	_, _ = s.db().Exec(`DELETE FROM codelab_qa WHERE repo_id=?`, id)
	_, _ = s.db().Exec(`DELETE FROM codelab_quizzes WHERE repo_id=?`, id)
	_, _ = s.db().Exec(`DELETE FROM codelab_chat_messages WHERE repo_id=?`, id)
	_, _ = s.db().Exec(`DELETE FROM codelab_chat_sessions WHERE repo_id=?`, id)
	_, _ = s.db().Exec(`DELETE FROM codelab_files_read WHERE repo_id=?`, id)
	_, err := s.db().Exec(`DELETE FROM codelab_repos WHERE id=?`, id)
	return err
}

// SyncClearCodelabForRestore clears all synced codelab tables before snapshot restore while
// preserving machine-local clone/project bindings in codelab_repo_local.
func (s *Store) SyncClearCodelabForRestore() error {
	for _, q := range []string{
		`DELETE FROM codelab_progress`,
		`DELETE FROM codelab_routes`,
		`DELETE FROM codelab_maps`,
		`DELETE FROM codelab_marks`,
		`DELETE FROM codelab_qa`,
		`DELETE FROM codelab_quizzes`,
		`DELETE FROM codelab_chat_messages`,
		`DELETE FROM codelab_chat_sessions`,
		`DELETE FROM codelab_files_read`,
		`DELETE FROM codelab_repos`,
	} {
		if _, err := s.db().Exec(q); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) SaveCodelabRepoLocal(loc CodelabRepoLocal) error {
	// Machine-local only: NEVER calls RecordSyncChange!
	_, err := s.db().Exec(`
		INSERT INTO codelab_repo_local (repo_id, local_dir, source, project_id) VALUES (?, ?, ?, ?)
		ON CONFLICT(repo_id) DO UPDATE SET local_dir=excluded.local_dir, source=excluded.source, project_id=excluded.project_id
	`, loc.RepoID, loc.LocalDir, loc.Source, loc.ProjectID)
	return err
}

func (s *Store) GetCodelabRepoLocal(repoID string) (*CodelabRepoLocal, error) {
	var l CodelabRepoLocal
	err := s.db().QueryRow(`SELECT repo_id, local_dir, source, project_id FROM codelab_repo_local WHERE repo_id=?`, repoID).
		Scan(&l.RepoID, &l.LocalDir, &l.Source, &l.ProjectID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &l, err
}

func (s *Store) ListCodelabRepos() ([]CodelabRepo, error) {
	rows, err := s.db().Query(`
		SELECT r.id, r.remote_url, r.display_name, r.ref, r.commit_sha, r.subdir, r.created_at, r.updated_at,
		       COALESCE(l.local_dir, ''), COALESCE(l.source, ''), COALESCE(l.project_id, '')
		FROM codelab_repos r
		LEFT JOIN codelab_repo_local l ON l.repo_id = r.id
		ORDER BY r.updated_at DESC, r.id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CodelabRepo{}
	for rows.Next() {
		var r CodelabRepo
		if rows.Scan(&r.ID, &r.RemoteURL, &r.DisplayName, &r.Ref, &r.Commit, &r.Subdir, &r.CreatedAt, &r.UpdatedAt, &r.LocalDir, &r.Source, &r.ProjectID) == nil {
			r.Cloned = r.LocalDir != ""
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetCodelabRepo(id string) (*CodelabRepo, error) {
	var r CodelabRepo
	err := s.db().QueryRow(`
		SELECT r.id, r.remote_url, r.display_name, r.ref, r.commit_sha, r.subdir, r.created_at, r.updated_at,
		       COALESCE(l.local_dir, ''), COALESCE(l.source, ''), COALESCE(l.project_id, '')
		FROM codelab_repos r
		LEFT JOIN codelab_repo_local l ON l.repo_id = r.id
		WHERE r.id=?
	`, id).Scan(&r.ID, &r.RemoteURL, &r.DisplayName, &r.Ref, &r.Commit, &r.Subdir, &r.CreatedAt, &r.UpdatedAt, &r.LocalDir, &r.Source, &r.ProjectID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.Cloned = r.LocalDir != ""
	return &r, nil
}

// ---------------------------------------------------------------- Architecture Maps (synced)

func (s *Store) SaveCodelabMap(mp CodelabMap) (*CodelabMap, error) {
	if mp.ID == "" {
		mp.ID = CodelabMapID(mp.RepoID, mp.Commit)
	}
	if mp.CreatedAt == 0 {
		mp.CreatedAt = time.Now().UTC().Unix()
	}
	if err := s.SyncUpsertCodelabMap(mp); err != nil {
		return nil, err
	}
	s.recordSyncChange("map", mp.ID, false)
	return &mp, nil
}

func marshalGuideJSON(g *CodelabGuide) string {
	if g == nil {
		return ""
	}
	b, err := json.Marshal(g)
	if err != nil {
		return ""
	}
	return string(b)
}

func unmarshalGuideJSON(raw string) *CodelabGuide {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var g CodelabGuide
	if json.Unmarshal([]byte(raw), &g) != nil {
		return nil
	}
	return &g
}

func (s *Store) SyncUpsertCodelabMap(mp CodelabMap) error {
	if mp.CreatedAt == 0 {
		mp.CreatedAt = time.Now().UTC().Unix()
	}
	_, err := s.db().Exec(`
		INSERT INTO codelab_maps (id, repo_id, commit_sha, one_liner, summary_md, mermaid, guide_json, model, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET one_liner=excluded.one_liner, summary_md=excluded.summary_md, mermaid=excluded.mermaid, guide_json=excluded.guide_json, model=excluded.model, created_at=excluded.created_at
	`, mp.ID, mp.RepoID, mp.Commit, mp.OneLiner, mp.SummaryMD, mp.Mermaid, marshalGuideJSON(mp.Guide), mp.Model, mp.CreatedAt)
	return err
}

func (s *Store) SyncDeleteCodelabMap(id string) error {
	_, err := s.db().Exec(`DELETE FROM codelab_maps WHERE id=?`, id)
	return err
}

func (s *Store) ListCodelabMaps(repoID string) ([]CodelabMap, error) {
	q := `SELECT id, repo_id, commit_sha, one_liner, summary_md, mermaid, guide_json, model, created_at FROM codelab_maps`
	var args []any
	if repoID != "" {
		q += ` WHERE repo_id=?`
		args = append(args, repoID)
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CodelabMap{}
	for rows.Next() {
		var mp CodelabMap
		var guideRaw string
		if rows.Scan(&mp.ID, &mp.RepoID, &mp.Commit, &mp.OneLiner, &mp.SummaryMD, &mp.Mermaid, &guideRaw, &mp.Model, &mp.CreatedAt) == nil {
			mp.Guide = unmarshalGuideJSON(guideRaw)
			out = append(out, mp)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetCodelabMap(id string) (*CodelabMap, error) {
	var mp CodelabMap
	var guideRaw string
	err := s.db().QueryRow(`SELECT id, repo_id, commit_sha, one_liner, summary_md, mermaid, guide_json, model, created_at FROM codelab_maps WHERE id=?`, id).
		Scan(&mp.ID, &mp.RepoID, &mp.Commit, &mp.OneLiner, &mp.SummaryMD, &mp.Mermaid, &guideRaw, &mp.Model, &mp.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	mp.Guide = unmarshalGuideJSON(guideRaw)
	return &mp, err
}

// ---------------------------------------------------------------- Routes & Progress (synced)

func (s *Store) SaveCodelabRoute(rt CodelabRoute) (*CodelabRoute, error) {
	if rt.ID == "" {
		rt.ID = uuid.NewString()
	}
	now := time.Now().UTC().Unix()
	if rt.CreatedAt == 0 {
		rt.CreatedAt = now
	}
	rt.UpdatedAt = now
	if err := s.SyncUpsertCodelabRoute(rt); err != nil {
		return nil, err
	}
	s.recordSyncChange("route", rt.ID, false)
	return &rt, nil
}

func (s *Store) DeleteCodelabRoute(id string) error {
	progs, _ := s.ListCodelabProgress(id)
	// Also collect route-scoped quizzes (file = "route:<id>") so sync tombstones are emitted.
	var quizIDs []string
	if rows, err := s.db().Query(`SELECT id FROM codelab_quizzes WHERE file=?`, "route:"+id); err == nil {
		for rows.Next() {
			var qid string
			if rows.Scan(&qid) == nil {
				quizIDs = append(quizIDs, qid)
			}
		}
		rows.Close()
	}
	if err := s.SyncDeleteCodelabRoute(id); err != nil {
		return err
	}
	s.recordSyncChange("route", id, true)
	for _, p := range progs {
		s.recordSyncChange("progress", p.ID, true)
	}
	for _, qid := range quizIDs {
		s.recordSyncChange("quiz", qid, true)
	}
	return nil
}

func (s *Store) SyncUpsertCodelabRoute(rt CodelabRoute) error {
	if rt.Steps == nil {
		rt.Steps = []CodelabRouteStep{}
	}
	raw, _ := json.Marshal(rt.Steps)
	now := time.Now().UTC().Unix()
	if rt.CreatedAt == 0 {
		rt.CreatedAt = now
	}
	if rt.UpdatedAt == 0 {
		rt.UpdatedAt = now
	}
	_, err := s.db().Exec(`
		INSERT INTO codelab_routes (id, repo_id, commit_sha, goal, steps_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET goal=excluded.goal, steps_json=excluded.steps_json, commit_sha=excluded.commit_sha, updated_at=excluded.updated_at
	`, rt.ID, rt.RepoID, rt.Commit, rt.Goal, string(raw), rt.CreatedAt, rt.UpdatedAt)
	return err
}

func (s *Store) SyncDeleteCodelabRoute(id string) error {
	_, _ = s.db().Exec(`DELETE FROM codelab_progress WHERE route_id=?`, id)
	_, _ = s.db().Exec(`DELETE FROM codelab_quizzes WHERE file=?`, "route:"+id)
	_, err := s.db().Exec(`DELETE FROM codelab_routes WHERE id=?`, id)
	return err
}

func (s *Store) ListCodelabRoutes(repoID string) ([]CodelabRoute, error) {
	q := `SELECT id, repo_id, commit_sha, goal, steps_json, created_at, updated_at FROM codelab_routes`
	var args []any
	if repoID != "" {
		q += ` WHERE repo_id=?`
		args = append(args, repoID)
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CodelabRoute{}
	for rows.Next() {
		var rt CodelabRoute
		var raw string
		if rows.Scan(&rt.ID, &rt.RepoID, &rt.Commit, &rt.Goal, &raw, &rt.CreatedAt, &rt.UpdatedAt) == nil {
			_ = json.Unmarshal([]byte(raw), &rt.Steps)
			if rt.Steps == nil {
				rt.Steps = []CodelabRouteStep{}
			}
			out = append(out, rt)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetCodelabRoute(id string) (*CodelabRoute, error) {
	var rt CodelabRoute
	var raw string
	err := s.db().QueryRow(`SELECT id, repo_id, commit_sha, goal, steps_json, created_at, updated_at FROM codelab_routes WHERE id=?`, id).
		Scan(&rt.ID, &rt.RepoID, &rt.Commit, &rt.Goal, &raw, &rt.CreatedAt, &rt.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	_ = json.Unmarshal([]byte(raw), &rt.Steps)
	if rt.Steps == nil {
		rt.Steps = []CodelabRouteStep{}
	}
	return &rt, err
}

func (s *Store) SaveCodelabProgress(p CodelabProgress) (*CodelabProgress, error) {
	p.ID = CodelabProgressID(p.RouteID, p.StepIndex)
	if p.DoneAt == 0 {
		p.DoneAt = time.Now().UTC().Unix()
	}
	if err := s.SyncUpsertCodelabProgress(p); err != nil {
		return nil, err
	}
	s.recordSyncChange("progress", p.ID, false)
	return &p, nil
}

func (s *Store) DeleteCodelabProgress(routeID string, stepIndex int) error {
	id := CodelabProgressID(routeID, stepIndex)
	if err := s.SyncDeleteCodelabProgress(id); err != nil {
		return err
	}
	s.recordSyncChange("progress", id, true)
	return nil
}

func (s *Store) SyncUpsertCodelabProgress(p CodelabProgress) error {
	_, err := s.db().Exec(`
		INSERT INTO codelab_progress (id, route_id, step_index, done_at, notes) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET done_at=excluded.done_at, notes=excluded.notes
	`, p.ID, p.RouteID, p.StepIndex, p.DoneAt, p.Notes)
	return err
}

func (s *Store) SyncDeleteCodelabProgress(id string) error {
	_, err := s.db().Exec(`DELETE FROM codelab_progress WHERE id=?`, id)
	return err
}

func (s *Store) ListCodelabProgress(routeID string) ([]CodelabProgress, error) {
	q := `SELECT id, route_id, step_index, done_at, notes FROM codelab_progress`
	var args []any
	if routeID != "" {
		q += ` WHERE route_id=?`
		args = append(args, routeID)
	}
	q += ` ORDER BY step_index ASC`
	rows, err := s.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CodelabProgress{}
	for rows.Next() {
		var p CodelabProgress
		if rows.Scan(&p.ID, &p.RouteID, &p.StepIndex, &p.DoneAt, &p.Notes) == nil {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetCodelabProgress(id string) (*CodelabProgress, error) {
	var p CodelabProgress
	err := s.db().QueryRow(`SELECT id, route_id, step_index, done_at, notes FROM codelab_progress WHERE id=?`, id).
		Scan(&p.ID, &p.RouteID, &p.StepIndex, &p.DoneAt, &p.Notes)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &p, err
}

// ---------------------------------------------------------------- Marks, QA, FilesRead (synced)

func (s *Store) SaveCodelabMark(m CodelabMark) (*CodelabMark, error) {
	if m.ID == "" {
		m.ID = uuid.NewString()
	}
	if m.Kind == "" {
		m.Kind = "note"
	}
	now := time.Now().UTC().Unix()
	if m.CreatedAt == 0 {
		m.CreatedAt = now
	}
	m.UpdatedAt = now
	if err := s.SyncUpsertCodelabMark(m); err != nil {
		return nil, err
	}
	s.recordSyncChange("mark", m.ID, false)
	return &m, nil
}

func (s *Store) DeleteCodelabMark(id string) error {
	if err := s.SyncDeleteCodelabMark(id); err != nil {
		return err
	}
	s.recordSyncChange("mark", id, true)
	return nil
}

func (s *Store) SyncUpsertCodelabMark(m CodelabMark) error {
	now := time.Now().UTC().Unix()
	if m.CreatedAt == 0 {
		m.CreatedAt = now
	}
	if m.UpdatedAt == 0 {
		m.UpdatedAt = now
	}
	_, err := s.db().Exec(`
		INSERT INTO codelab_marks (id, repo_id, commit_sha, file, line, kind, content, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, content=excluded.content, updated_at=excluded.updated_at
	`, m.ID, m.RepoID, m.Commit, m.File, m.Line, m.Kind, m.Content, m.CreatedAt, m.UpdatedAt)
	return err
}

func (s *Store) SyncDeleteCodelabMark(id string) error {
	_, err := s.db().Exec(`DELETE FROM codelab_marks WHERE id=?`, id)
	return err
}

func (s *Store) ListCodelabMarks(repoID, file string) ([]CodelabMark, error) {
	q := `SELECT id, repo_id, commit_sha, file, line, kind, content, created_at, updated_at FROM codelab_marks WHERE 1=1`
	var args []any
	if repoID != "" {
		q += ` AND repo_id=?`
		args = append(args, repoID)
	}
	if file != "" {
		q += ` AND file=?`
		args = append(args, file)
	}
	q += ` ORDER BY file ASC, line ASC, created_at ASC`
	rows, err := s.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CodelabMark{}
	for rows.Next() {
		var m CodelabMark
		if rows.Scan(&m.ID, &m.RepoID, &m.Commit, &m.File, &m.Line, &m.Kind, &m.Content, &m.CreatedAt, &m.UpdatedAt) == nil {
			out = append(out, m)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetCodelabMark(id string) (*CodelabMark, error) {
	var m CodelabMark
	err := s.db().QueryRow(`SELECT id, repo_id, commit_sha, file, line, kind, content, created_at, updated_at FROM codelab_marks WHERE id=?`, id).
		Scan(&m.ID, &m.RepoID, &m.Commit, &m.File, &m.Line, &m.Kind, &m.Content, &m.CreatedAt, &m.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &m, err
}

func (s *Store) AddCodelabQA(q CodelabQA) (*CodelabQA, error) {
	if q.ID == "" {
		q.ID = uuid.NewString()
	}
	if q.CreatedAt == 0 {
		q.CreatedAt = time.Now().UTC().Unix()
	}
	if err := s.SyncUpsertCodelabQA(q); err != nil {
		return nil, err
	}
	s.recordSyncChange("qa", q.ID, false)
	return &q, nil
}

func (s *Store) DeleteCodelabQA(id string) error {
	if err := s.SyncDeleteCodelabQA(id); err != nil {
		return err
	}
	s.recordSyncChange("qa", id, true)
	return nil
}

func (s *Store) SyncUpsertCodelabQA(q CodelabQA) error {
	if q.CreatedAt == 0 {
		q.CreatedAt = time.Now().UTC().Unix()
	}
	_, err := s.db().Exec(`
		INSERT INTO codelab_qa (id, repo_id, file, start_line, end_line, question, answer, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET answer=excluded.answer
	`, q.ID, q.RepoID, q.File, q.StartLine, q.EndLine, q.Question, q.Answer, q.CreatedAt)
	return err
}

func (s *Store) SyncDeleteCodelabQA(id string) error {
	_, err := s.db().Exec(`DELETE FROM codelab_qa WHERE id=?`, id)
	return err
}

func (s *Store) ListCodelabQA(repoID string) ([]CodelabQA, error) {
	q := `SELECT id, repo_id, file, start_line, end_line, question, answer, created_at FROM codelab_qa`
	var args []any
	if repoID != "" {
		q += ` WHERE repo_id=?`
		args = append(args, repoID)
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CodelabQA{}
	for rows.Next() {
		var item CodelabQA
		if rows.Scan(&item.ID, &item.RepoID, &item.File, &item.StartLine, &item.EndLine, &item.Question, &item.Answer, &item.CreatedAt) == nil {
			out = append(out, item)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetCodelabQA(id string) (*CodelabQA, error) {
	var item CodelabQA
	err := s.db().QueryRow(`SELECT id, repo_id, file, start_line, end_line, question, answer, created_at FROM codelab_qa WHERE id=?`, id).
		Scan(&item.ID, &item.RepoID, &item.File, &item.StartLine, &item.EndLine, &item.Question, &item.Answer, &item.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &item, err
}

func (s *Store) MarkCodelabFileRead(repoID, commit, path string) (*CodelabFileRead, error) {
	rd := CodelabFileRead{
		ID:     CodelabFileReadID(repoID, commit, path),
		RepoID: repoID,
		Commit: commit,
		Path:   path,
		ReadAt: time.Now().UTC().Unix(),
	}
	if err := s.SyncUpsertCodelabFileRead(rd); err != nil {
		return nil, err
	}
	s.recordSyncChange("file_read", rd.ID, false)
	return &rd, nil
}

func (s *Store) UnmarkCodelabFileRead(repoID, commit, path string) error {
	id := CodelabFileReadID(repoID, commit, path)
	if err := s.SyncDeleteCodelabFileRead(id); err != nil {
		return err
	}
	s.recordSyncChange("file_read", id, true)
	return nil
}

func (s *Store) SyncUpsertCodelabFileRead(rd CodelabFileRead) error {
	_, err := s.db().Exec(`
		INSERT INTO codelab_files_read (id, repo_id, commit_sha, path, read_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET read_at=excluded.read_at
	`, rd.ID, rd.RepoID, rd.Commit, rd.Path, rd.ReadAt)
	return err
}

func (s *Store) SyncDeleteCodelabFileRead(id string) error {
	_, err := s.db().Exec(`DELETE FROM codelab_files_read WHERE id=?`, id)
	return err
}

func (s *Store) ListCodelabFilesRead(repoID, commit string) ([]CodelabFileRead, error) {
	q := `SELECT id, repo_id, commit_sha, path, read_at FROM codelab_files_read WHERE 1=1`
	var args []any
	if repoID != "" {
		q += ` AND repo_id=?`
		args = append(args, repoID)
	}
	if commit != "" {
		q += ` AND commit_sha=?`
		args = append(args, commit)
	}
	q += ` ORDER BY read_at DESC`
	rows, err := s.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CodelabFileRead{}
	for rows.Next() {
		var rd CodelabFileRead
		if rows.Scan(&rd.ID, &rd.RepoID, &rd.Commit, &rd.Path, &rd.ReadAt) == nil {
			out = append(out, rd)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetCodelabFileRead(id string) (*CodelabFileRead, error) {
	var rd CodelabFileRead
	err := s.db().QueryRow(`SELECT id, repo_id, commit_sha, path, read_at FROM codelab_files_read WHERE id=?`, id).
		Scan(&rd.ID, &rd.RepoID, &rd.Commit, &rd.Path, &rd.ReadAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &rd, err
}

// ---------------------------------------------------------------- Settings & Cache

func (s *Store) GetCodelabSettings() (CodelabSettings, error) {
	cfg := DefaultCodelabSettings()
	ok, err := s.getSettingJSON(codelabSettingsKey, &cfg)
	if err != nil || !ok {
		return DefaultCodelabSettings(), err
	}
	if cfg.CallGraphDepth < 1 || cfg.CallGraphDepth > 6 {
		cfg.CallGraphDepth = 3
	}
	return cfg, nil
}

func (s *Store) SaveCodelabSettings(cfg CodelabSettings) error {
	if err := s.SyncSaveCodelabSettings(cfg); err != nil {
		return err
	}
	s.recordSyncChange("settings", "codelab", false)
	return nil
}

func (s *Store) SyncSaveCodelabSettings(cfg CodelabSettings) error {
	if cfg.CallGraphDepth < 1 || cfg.CallGraphDepth > 6 {
		cfg.CallGraphDepth = 3
	}
	return s.saveSettingJSON(codelabSettingsKey, cfg)
}

func (s *Store) GetCodelabLocalSettings() (CodelabLocalSettings, error) {
	var cfg CodelabLocalSettings
	_, err := s.getSettingJSON(codelabLocalSettingsKey, &cfg)
	return cfg, err
}

func (s *Store) SaveCodelabLocalSettings(cfg CodelabLocalSettings) error {
	// Machine-local clone root: NEVER calls RecordSyncChange!
	cfg.CloneRoot = strings.TrimSpace(cfg.CloneRoot)
	return s.saveSettingJSON(codelabLocalSettingsKey, cfg)
}

func (s *Store) GetCodelabAnalysisCache(key string) ([]byte, int64, error) {
	if s.cacheDB() == nil {
		return nil, 0, ErrNotFound
	}
	var data []byte
	var at int64
	err := s.cacheDB().QueryRow(`SELECT data_gz, analyzed_at FROM codelab_analysis WHERE cache_key=?`, key).Scan(&data, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, ErrNotFound
	}
	return data, at, err
}

// SaveCodelabAnalysisCache keeps one Go static analysis per repository: key starts with "<repoID>|v".
func (s *Store) SaveCodelabAnalysisCache(key string, dataGz []byte) error {
	repoID, _, _ := strings.Cut(key, "|")
	return s.SaveCodelabCacheEntry(repoID, "v", key, dataGz)
}

// SaveCodelabCacheEntry keeps one cache entry per (repoID, kindPrefix) in cache.db.
func (s *Store) SaveCodelabCacheEntry(repoID, kindPrefix, key string, dataGz []byte) error {
	if s.cacheDB() == nil {
		return nil
	}
	_, _ = s.cacheDB().Exec(`DELETE FROM codelab_analysis WHERE cache_key LIKE ? AND cache_key <> ?`, repoID+"|"+kindPrefix+"%", key)
	_, err := s.cacheDB().Exec(`
		INSERT INTO codelab_analysis (cache_key, data_gz, analyzed_at) VALUES (?, ?, ?)
		ON CONFLICT(cache_key) DO UPDATE SET data_gz=excluded.data_gz, analyzed_at=excluded.analyzed_at
	`, key, dataGz, time.Now().UTC().Unix())
	return err
}
